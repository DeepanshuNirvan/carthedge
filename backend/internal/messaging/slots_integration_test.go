//go:build integration

package messaging

// YCloud's partner plan holds a fixed number of WhatsApp numbers. At the
// limit new sellers are refused before Meta or YCloud is called, sellers who
// hold a slot can still reconnect, and every number that stops being used is
// reported to the owner (YCloud has no API to remove one). Runs against
// throwaway instances only, like connect_integration_test.go.

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"carthedge/internal/cache"
	"carthedge/internal/database"
	"carthedge/internal/middleware"
	"carthedge/internal/secure"
)

func TestPartnerSlots(t *testing.T) {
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
	rdb.Del(ctx, ycloudCountKey, "alert:waSlotsFull")

	// YCloud stub: the list endpoint answers with whatever total the test sets
	var total atomic.Int64
	yc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/whatsapp/phoneNumbers" ||
			r.URL.Query().Get("includeTotal") != "true" || r.Header.Get("X-API-Key") != "k" {
			http.Error(w, "unexpected", http.StatusBadRequest)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"total": total.Load(), "items": []any{}})
	}))
	defer yc.Close()
	prev := ycloudAPI
	ycloudAPI = yc.URL
	defer func() { ycloudAPI = prev }()

	client := NewClient("v25.0")
	client.YCloudKey = "k"
	cipher, _ := secure.NewCipher(strings.Repeat("ab", 32))
	svc := &Service{pool: pool, client: client, cipher: cipher, log: log}
	var mu sync.Mutex
	var alerts []string
	svc.SetOwnerAlert(func(subject, _ string) { mu.Lock(); alerts = append(alerts, subject); mu.Unlock() })
	took := func() []string { mu.Lock(); defer mu.Unlock(); out := alerts; alerts = nil; return out }

	h := NewHandler(HandlerDeps{Service: svc, Client: client, Rdb: rdb, WhatsAppSellers: true, WhatsAppMaxSellers: 5,
		OAuth: OAuthConfig{AppID: "app", WAConfigID: "cfg", WASolutionID: "sol"}})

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
	a, c := store("slot-a"), store("slot-c")
	defer pool.Exec(ctx, `delete from businesses where id in ($1,$2)`, a, c)
	phone := "+9197" + secure.Digits(8)
	if err := svc.ConnectChannel(ctx, a, "whatsapp", "PN"+run, "tok", "Shop A", "partner", phone); err != nil {
		t.Fatal(err)
	}

	// YCloud holds 5 of 5: a new seller is full, the seller holding a slot is not
	total.Store(5)
	if !h.slotsFull(ctx, c) {
		t.Fatal("5 of 5 used, a new seller should see full")
	}
	if h.slotsFull(ctx, a) {
		t.Fatal("a seller holding a slot must be able to reconnect")
	}

	// the connect is refused before any code exchange, and the owner hears once
	connect := func() int {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/channels/whatsapp/embedded", strings.NewReader(`{"code":"x"}`))
		r = r.WithContext(middleware.WithFeatures(r.Context(), []string{"waManaged"}))
		w := httptest.NewRecorder()
		h.EmbeddedConnect(w, r)
		if w.Code == http.StatusConflict && !strings.Contains(w.Body.String(), "full right now") {
			t.Errorf("full refusal reads: %s", w.Body.String())
		}
		return w.Code
	}
	if code := connect(); code != http.StatusConflict {
		t.Fatalf("connect at the limit: %d", code)
	}
	if code := connect(); code != http.StatusConflict {
		t.Fatalf("second connect at the limit: %d", code)
	}
	if got := took(); len(got) != 1 || !strings.Contains(got[0], "slots are full") {
		t.Fatalf("owner alerts at the limit: %v (want one)", got)
	}

	// YCloud's answer is cached a minute; once it moves on, slots open again
	total.Store(2)
	if !h.slotsFull(ctx, c) {
		t.Fatal("cached count should still read full")
	}
	rdb.Del(ctx, ycloudCountKey)
	if h.slotsFull(ctx, c) {
		t.Fatal("2 of 5 used, a new seller should be able to connect")
	}

	// YCloud down: the stores connected here still count, nothing breaks
	ycloudAPI = "http://127.0.0.1:1"
	rdb.Del(ctx, ycloudCountKey)
	if used := h.slotsUsed(ctx); used < 1 {
		t.Fatalf("with YCloud down, used = %d (want the connected stores)", used)
	}
	ycloudAPI = yc.URL

	// a replaced number and a disconnected one are reported for removal
	h.afterPartnerConnect(ctx, phone, phone+"1")
	if got := took(); len(got) != 1 || !strings.Contains(got[0], phone) {
		t.Fatalf("switched number alert: %v", got)
	}
	if err := svc.Disconnect(ctx, a, "whatsapp"); err != nil {
		t.Fatal(err)
	}
	if got := took(); len(got) != 1 || !strings.Contains(got[0], "Free a YCloud WhatsApp slot: "+phone) {
		t.Fatalf("disconnect alert: %v", got)
	}
	// disconnecting again, or a seller on Meta billing, alerts nobody
	if err := svc.Disconnect(ctx, a, "whatsapp"); err != nil {
		t.Fatal(err)
	}
	if err := svc.ConnectChannel(ctx, c, "whatsapp", "PNc"+run, "tok", "Shop C", "", "+9196"+secure.Digits(8)); err != nil {
		t.Fatal(err)
	}
	svc.Disconnect(ctx, c, "whatsapp")
	if got := took(); len(got) != 0 {
		t.Fatalf("no partner number, no alert: %v", got)
	}

	// a deleted store's number is reported too
	if err := svc.ConnectChannel(ctx, a, "whatsapp", "PN"+run, "tok", "Shop A", "partner", phone); err != nil {
		t.Fatal(err)
	}
	svc.StoreClosed(ctx, a)
	if got := took(); len(got) != 1 || !strings.Contains(got[0], phone) {
		t.Fatalf("closed store alert: %v", got)
	}
}
