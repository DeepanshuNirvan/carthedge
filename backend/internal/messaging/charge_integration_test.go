//go:build integration

package messaging

// What a buyer chat costs the seller's AI allowance, through the real
// webhook → turn → send path with a scripted model: an answer that reaches
// the buyer books a whole reply, a turn whose answer could not be sent books
// half, a failed model call books nothing, and a spent allowance stops the
// model being called at all. Throwaway instances only.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"carthedge/internal/ai"
	"carthedge/internal/alert"
	"carthedge/internal/cache"
	"carthedge/internal/config"
	"carthedge/internal/customer"
	"carthedge/internal/database"
	"carthedge/internal/enquiry"
	"carthedge/internal/events"
	"carthedge/internal/notify"
	"carthedge/internal/order"
	"carthedge/internal/product"
	"carthedge/internal/secure"
)

func TestTurnCharges(t *testing.T) {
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

	// a scripted model: understanding in JSON mode, a short answer otherwise
	var calls atomic.Int32
	var modelDown atomic.Bool
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if modelDown.Load() {
			http.Error(w, `{"error":"quota"}`, http.StatusBadRequest)
			return
		}
		var in struct {
			Format *struct{} `json:"response_format"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		content := "Hello! The kurti is available. Which size would you like?"
		if in.Format != nil {
			content = `{"intent":"browse","language":"English","cart":{},"confirmed":false,"handoff":"","replyNeeded":true}`
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}},
			"usage": map[string]int{"prompt_tokens": 100, "completion_tokens": 10}})
	}))
	defer model.Close()

	cfg := &config.Config{OpenAIKey: "x", OpenAIModel: "gpt-4.1", OpenAIBase: model.URL, PublicBaseURL: "https://x.test"}
	notifier := notify.New(cfg, log)
	alerts := alert.New(pool, notifier, nil, log, cfg.PublicBaseURL)
	bus := events.New(rdb, log)
	products := product.NewService(pool, notifier, alerts, log)
	orders := order.NewService(pool, rdb, customer.NewService(pool, strings.Repeat("j", 32)), products, notifier, alerts, nil, bus, log, cfg.PublicBaseURL)
	aiSvc := ai.NewService(pool, ai.NewClient(cfg, log), orders, products, log, cfg.PublicBaseURL)
	meta := &fakeMeta{}
	client := NewClient("v25.0")
	client.hc = &http.Client{Transport: meta}
	cipher, _ := secure.NewCipher(strings.Repeat("ab", 32))
	can := func(context.Context, string, string) bool { return true }
	svc := NewService(pool, client, aiSvc, bus, cipher, alerts, enquiry.NewService(pool), can, log)
	var left atomic.Bool
	left.Store(true)
	meter := &fakeMeter{left: left.Load}
	svc.SetMeter(meter)

	run := strings.ToLower(secure.Token(6))
	var biz string
	if err := pool.QueryRow(ctx, `insert into businesses (code, name, owner_name, email, email_normalized, phone, password_hash, cod_enabled, ai_auto_reply)
		values ($1,'Rangrez','Owner',$1||'@x.test',$1||'@x.test',$2,'x',true,true) returning id`, "ch-"+run, "9"+secure.Digits(9)).Scan(&biz); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `delete from businesses where id=$1`, biz)
	pool.Exec(ctx, `insert into products (business_id, name, description, price) values ($1,'Rose Kurti','Cotton.',149900)`, biz)
	tok, _ := cipher.Encrypt("tok")
	ig := "IG" + run
	pool.Exec(ctx, `insert into channel_connections (business_id, channel, external_id, access_token) values ($1,'instagram',$2,$3)`, biz, ig, tok)

	n := 0
	say := func(buyer, text string) []string {
		n++
		body := fmt.Sprintf(`{"object":"instagram","entry":[{"id":"%s","messaging":[{"sender":{"id":"%s"},"recipient":{"id":"%s"},"message":{"mid":"c-%s-%d","text":%q}}]}]}`,
			ig, buyer, ig, run, n, text)
		svc.Receive(ctx, []byte(body))
		var conv string
		pool.QueryRow(ctx, `select id from conversations where business_id=$1 and contact_id=$2`, biz, buyer).Scan(&conv)
		pool.Exec(ctx, `update conversations set parse_pending=false where id=$1`, conv)
		meta.take()
		svc.handle(ctx, dueConv{id: conv, biz: biz, channel: "instagram"})
		return meta.take()
	}
	charged := func() int {
		meter.mu.Lock()
		defer meter.mu.Unlock()
		c := meter.charged
		meter.charged = 0
		return c
	}

	if got := say("b1"+run, "is the kurti available?"); len(got) == 0 {
		t.Fatalf("no answer sent (model calls %d)", calls.Load())
	}
	if c := charged(); c != 2 {
		t.Fatalf("an answer sent should book one reply (2 halves), booked %d", c)
	}

	modelDown.Store(true)
	say("b2"+run, "hello?")
	if c := charged(); c != 0 {
		t.Fatalf("a failed model call booked %d", c)
	}
	modelDown.Store(false)

	// allowance spent: no model call at all, the chat becomes a draft (half a reply)
	left.Store(false)
	before := calls.Load()
	if got := say("b3"+run, "price?"); len(got) != 0 {
		t.Fatalf("spent allowance still answered %q", got)
	}
	if calls.Load() != before+1 { // one parse call for the draft, no turn
		t.Fatalf("model calls after the allowance ran out: %d", calls.Load()-before)
	}
	if c := charged(); c > 1 {
		t.Fatalf("a draft booked %d halves", c)
	}
}
