//go:build integration

package messaging

// One Instagram account or WhatsApp number belongs to one store, and YCloud's
// copy of a buyer message lands in the same thread as Meta's, once. Runs
// against throwaway instances only:
//
//	TEST_DATABASE_URL=postgres://… TEST_REDIS_URL=redis://… go test -tags integration ./internal/messaging/

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"carthedge/internal/cache"
	"carthedge/internal/database"
	"carthedge/internal/events"
	"carthedge/internal/secure"
)

func TestOneAccountOneStoreAndPartnerInbound(t *testing.T) {
	dbURL, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if dbURL == "" || redisURL == "" {
		t.Skip("TEST_DATABASE_URL and TEST_REDIS_URL are not set")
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
	rdb, err := cache.Connect(ctx, redisURL)
	if err != nil {
		t.Fatal(err)
	}
	cipher, _ := secure.NewCipher(strings.Repeat("ab", 32))
	svc := &Service{pool: pool, client: NewClient("v25.0"), cipher: cipher, bus: events.New(rdb, log), log: log}

	run := strings.ToLower(secure.Token(6))
	store := func(name string) string {
		t.Helper()
		var id string
		code := name + "-" + run
		if err := pool.QueryRow(ctx, `insert into businesses (code, name, owner_name, email, email_normalized, phone, password_hash)
			values ($1,$1,'Owner',$1||'@x.test',$1||'@x.test',$2,'x') returning id`, code, "9"+secure.Digits(9)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b := store("wa-a"), store("wa-b")
	phone := "+9198" + secure.Digits(8)
	pn := "PN" + run

	// A connects; reconnecting A with the same number is fine
	if err := svc.ConnectChannel(ctx, a, "whatsapp", pn, "tok", "Shop A", "partner", phone); err != nil {
		t.Fatalf("A connect: %v", err)
	}
	if err := svc.ConnectChannel(ctx, a, "whatsapp", pn, "tok2", "Shop A", "partner", phone); err != nil {
		t.Fatalf("A reconnect: %v", err)
	}
	// B: same phone_number_id, or the same number under a new id, is refused
	for name, id := range map[string]string{"same id": pn, "same number, new id": pn + "x"} {
		err := svc.ConnectChannel(ctx, b, "whatsapp", id, "tok", "Shop B", "partner", phone)
		if err == nil || !strings.Contains(err.Error(), "another CartHedge store") {
			t.Errorf("%s: B took A's number: %v", name, err)
		}
	}
	// the database holds the line even past the early check (a race)
	if _, err := pool.Exec(ctx, `insert into channel_connections (business_id, channel, external_id, access_token, phone)
		values ($1,'whatsapp',$2,'x',$3)`, b, pn+"y", phone); err == nil {
		t.Error("unique index let a second store hold the number")
	}
	// Instagram: same account id refused for B (checked before Meta is called)
	ig := "IG" + run
	if _, err := pool.Exec(ctx, `insert into channel_connections (business_id, channel, external_id, access_token) values ($1,'instagram',$2,'x')`, a, ig); err != nil {
		t.Fatal(err)
	}
	if err := svc.ConnectChannel(ctx, b, "instagram", ig, "tok", "@shop", "", ""); err == nil || !strings.Contains(err.Error(), "Instagram account is already connected") {
		t.Errorf("B took A's Instagram: %v", err)
	}

	// YCloud inbound for A's number lands in A's thread; Meta's copy of the
	// same message is a duplicate
	buyer := "9198" + secure.Digits(8)
	wamid := "wamid." + run
	body := []byte(`{"id":"evt_` + run + `","type":"whatsapp.inbound_message.received","whatsappInboundMessage":{"wamid":"` + wamid +
		`","from":"+` + buyer + `","to":"` + phone + `","customerProfile":{"name":"Priya"},"type":"text","text":{"body":"pink kurti hai?"}}}`)
	h := NewHandler(HandlerDeps{Service: svc, YCloudWebhookSecret: "whsec_t"})
	post := func(b []byte, sig string) int {
		r := httptest.NewRequest(http.MethodPost, "/webhooks/ycloud", strings.NewReader(string(b)))
		r.Header.Set("YCloud-Signature", sig)
		w := httptest.NewRecorder()
		h.YCloudWebhook(w, r)
		return w.Code
	}
	if code := post(body, ycloudSign(body, "whsec_t", time.Now())); code != http.StatusNoContent {
		t.Fatalf("signed event: %d", code)
	}
	if code := post(body, ycloudSign(body, "whsec_wrong", time.Now())); code != http.StatusUnauthorized {
		t.Fatalf("forged event: %d", code)
	}
	meta := []byte(`{"object":"whatsapp_business_account","entry":[{"id":"W","changes":[{"field":"messages","value":{
		"metadata":{"phone_number_id":"` + pn + `"},"contacts":[{"profile":{"name":"Priya"},"wa_id":"` + buyer + `"}],
		"messages":[{"from":"` + buyer + `","id":"` + wamid + `","type":"text","text":{"body":"pink kurti hai?"}}]}}]}]}`)
	svc.Receive(ctx, meta)

	var owner string
	var msgs int
	if err := pool.QueryRow(ctx, `select c.business_id, count(m.id) from conversations c join conversation_messages m on m.conversation_id=c.id
		where c.channel='whatsapp' and c.contact_id=$1 group by c.business_id`, buyer).Scan(&owner, &msgs); err != nil {
		t.Fatalf("no thread for the buyer: %v", err)
	}
	if owner != a || msgs != 1 {
		t.Fatalf("thread owner %s (want A %s), messages %d (want 1)", owner, a, msgs)
	}

	// a YCloud event for a number on the seller's own Meta billing is ignored
	if _, err := pool.Exec(ctx, `update channel_connections set billing='' where business_id=$1 and channel='whatsapp'`, a); err != nil {
		t.Fatal(err)
	}
	other := []byte(strings.ReplaceAll(string(body), wamid, wamid+"2"))
	post(other, ycloudSign(other, "whsec_t", time.Now()))
	var n int
	pool.QueryRow(ctx, `select count(*) from conversation_messages where external_id=$1`, wamid+"2").Scan(&n)
	if n != 0 {
		t.Fatal("partner feed reached a seller who is not on the partner")
	}

	pool.Exec(ctx, `delete from businesses where id in ($1,$2)`, a, b)
}
