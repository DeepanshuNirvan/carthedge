//go:build integration

package messaging

// Offers from the seller's own WhatsApp number through a YCloud stub: the
// template is submitted once and waited for, each message spends one credit,
// a refused message gives it back, parallel sends never overspend, and a
// plan without the number sends nothing. Throwaway instances only, like
// connect_integration_test.go.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"carthedge/internal/credits"
	"carthedge/internal/database"
	"carthedge/internal/notify"
	"carthedge/internal/secure"
)

func TestOffers(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool, err := database.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := database.Migrate(ctx, pool, log); err != nil {
		t.Fatal(err)
	}

	var (
		mu        sync.Mutex
		status    = "" // "" = no template yet
		created   atomic.Int32
		sent      atomic.Int32
		failSends atomic.Bool
		lastBody  map[string]any
	)
	yc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/whatsapp/templates/WABA1/"+offerTemplate+"/"+offerLang):
			if status == "" {
				http.Error(w, `{"error":{"status":404}}`, http.StatusNotFound)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"status": status})
		case r.Method == http.MethodPost && r.URL.Path == "/whatsapp/templates":
			created.Add(1)
			if body["category"] != "MARKETING" || body["wabaId"] != "WABA1" || body["name"] != offerTemplate {
				http.Error(w, "bad template", http.StatusBadRequest)
				return
			}
			status = "PENDING"
			json.NewEncoder(w).Encode(map[string]string{"status": status})
		case r.Method == http.MethodPost && r.URL.Path == "/whatsapp/messages/sendDirectly":
			lastBody = body
			if failSends.Load() {
				json.NewEncoder(w).Encode(map[string]string{"status": "failed", "errorCode": "131026"})
				return
			}
			sent.Add(1)
			json.NewEncoder(w).Encode(map[string]string{"status": "accepted", "wamid": "wamid.x"})
		default:
			http.Error(w, "unexpected "+r.URL.Path, http.StatusBadRequest)
		}
	}))
	defer yc.Close()
	prev := ycloudAPI
	ycloudAPI = yc.URL
	defer func() { ycloudAPI = prev }()

	client := NewClient("v25.0")
	client.YCloudKey = "k"
	cipher, _ := secure.NewCipher(strings.Repeat("ab", 32))
	var planHasNumber atomic.Bool
	planHasNumber.Store(true)
	can := func(_ context.Context, _, feature string) bool { return feature != "waManaged" || planHasNumber.Load() }
	svc := &Service{pool: pool, client: client, cipher: cipher, log: log, can: can}

	run := strings.ToLower(secure.Token(6))
	var biz string
	if err := pool.QueryRow(ctx, `insert into businesses (code, name, owner_name, email, email_normalized, phone, password_hash)
		values ($1,'Ritu Kurtis','Owner',$1||'@x.test',$1||'@x.test',$2,'x') returning id`, "of-"+run, "9"+secure.Digits(9)).Scan(&biz); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `delete from businesses where id=$1`, biz)
	pool.Exec(ctx, `insert into subscriptions (business_id, plan_id, status, ends_at) values ($1, (select id from plans where code='growth'), 'active', now() + interval '30 days')`, biz)
	credits := func() int { n, _ := credits.Left(ctx, pool, biz, credits.Offers); return n }
	// two packs, so a send that empties the first moves on to the second
	setCredits := func(n int) {
		pool.Exec(ctx, `delete from credit_lots where business_id=$1`, biz)
		pool.Exec(ctx, `insert into credit_lots (business_id, kind, qty, left_qty, expires_at)
			values ($1,'offers',2,2,now() + interval '1 day'), ($1,'offers',$2::int - 2,$2::int - 2,now() + interval '90 days')`, biz, n)
	}

	if err := svc.OfferReady(ctx, biz); !errors.Is(err, notify.ErrNoOwnWhatsApp) {
		t.Fatalf("no number: %v", err)
	}
	tok, _ := cipher.Encrypt("tok")
	phone := "+9198" + secure.Digits(8)
	if _, err := pool.Exec(ctx, `insert into channel_connections (business_id, channel, external_id, access_token, billing, phone)
		values ($1,'whatsapp',$2,$3,'partner',$4)`, biz, "PH"+run, tok, phone); err != nil {
		t.Fatal(err)
	}
	// a connection from before the account id was stored cannot send offers
	if err := svc.OfferReady(ctx, biz); !errors.Is(err, notify.ErrNoOwnWhatsApp) {
		t.Fatalf("no account id: %v", err)
	}
	svc.SetOfferAccount(biz, "WABA1")
	waitFor(t, func() bool { return created.Load() == 1 }) // submitted at connect, in the background

	if err := svc.OfferReady(ctx, biz); !errors.Is(err, notify.ErrOfferTemplateWait) {
		t.Fatalf("in review: %v", err)
	}
	setCredits(10)
	if err := svc.Offer(ctx, notify.Offer{BusinessID: biz, Phone: "919876543210", Text: "hi"}); !errors.Is(err, notify.ErrOfferTemplateWait) || credits() != 10 {
		t.Fatalf("send during review: %v, credits %d", err, credits())
	}
	mu.Lock()
	status = "APPROVED"
	mu.Unlock()
	svc.templateChecked.Delete(biz) // as if the recheck interval passed
	if err := svc.OfferReady(ctx, biz); err != nil {
		t.Fatalf("approved: %v", err)
	}
	if created.Load() != 1 {
		t.Fatal("template submitted twice")
	}

	if err := svc.Offer(ctx, notify.Offer{BusinessID: biz, Phone: "9876543210", Text: "New drop!\nFlat 20% off"}); err != nil || credits() != 9 || sent.Load() != 1 {
		t.Fatalf("send: %v credits %d sent %d", err, credits(), sent.Load())
	}
	tpl := lastBody["template"].(map[string]any)
	params := tpl["components"].([]any)[0].(map[string]any)["parameters"].([]any)
	if tpl["name"] != offerTemplate || params[0].(map[string]any)["text"] != "Ritu Kurtis" ||
		params[1].(map[string]any)["text"] != "New drop! Flat 20% off" || lastBody["from"] != phone || lastBody["to"] != "+919876543210" {
		t.Fatalf("payload: %+v", lastBody)
	}

	// WhatsApp takes it, then turns it down: the credit comes back once
	for range 3 {
		svc.offerReport(ctx, partnerReport{Wamid: "wamid.x", Status: "failed", Code: "131049"})
	}
	if credits() != 10 {
		t.Fatalf("late failure: %d credits, want 10", credits())
	}
	setCredits(9)

	failSends.Store(true)
	if err := svc.Offer(ctx, notify.Offer{BusinessID: biz, Phone: "919876543210", Text: "x"}); err == nil || credits() != 9 {
		t.Fatalf("refused send: %v, credits %d (must be given back)", err, credits())
	}
	failSends.Store(false)

	// 20 buyers at once, 9 credits: exactly 9 go
	var wg sync.WaitGroup
	var ok, out atomic.Int32
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch err := svc.Offer(ctx, notify.Offer{BusinessID: biz, Phone: "919876543210", Text: "x"}); {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, notify.ErrNoOfferCredits):
				out.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 9 || out.Load() != 11 || credits() != 0 {
		t.Fatalf("parallel: %d sent, %d out of credits, %d left", ok.Load(), out.Load(), credits())
	}
	if err := svc.OfferReady(ctx, biz); !errors.Is(err, notify.ErrNoOfferCredits) {
		t.Fatalf("no credits: %v", err)
	}

	// the plan lost the number: nothing goes, nothing is spent
	setCredits(5)
	planHasNumber.Store(false)
	before := sent.Load()
	if err := svc.Offer(ctx, notify.Offer{BusinessID: biz, Phone: "919876543210", Text: "x"}); !errors.Is(err, notify.ErrNoOwnWhatsApp) || credits() != 5 || sent.Load() != before {
		t.Fatalf("add-on off: %v credits %d", err, credits())
	}
	// and neither do ordinary replies on that number
	planHasNumber.Store(false)
	var conv string
	pool.QueryRow(ctx, `insert into conversations (business_id, channel, contact_id) values ($1,'whatsapp','919876543210') returning id`, biz).Scan(&conv)
	if err := svc.send(ctx, conv, "seller", "hello"); !errors.Is(err, errAddonOff) {
		t.Fatalf("reply with add-on off: %v", err)
	}
	if !svc.addonOff(ctx, biz) {
		t.Fatal("addonOff")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if cond() {
			return
		}
		sleepMs(20)
	}
	t.Fatal("condition never held")
}

func sleepMs(ms int) { time.Sleep(time.Duration(ms) * time.Millisecond) }
