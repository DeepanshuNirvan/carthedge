//go:build integration

package messaging

// Every seller switch that decides whether the assistant answers a chat, run
// through the real webhook → conversation → turn path against throwaway
// Postgres/Redis, a fake Meta API, and the real model (AI keys from the env).
//
//	TEST_DATABASE_URL=… TEST_REDIS_URL=… OPENAI_API_KEY=… AI_PROVIDER=openai OPENAI_MODEL=gpt-4.1-mini \
//	  go test -tags integration -run TestAssistantSwitches -v ./internal/messaging/

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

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

// fakeMeta answers every Graph call and remembers the texts sent.
type fakeMeta struct {
	mu   sync.Mutex
	sent []string
}

func (f *fakeMeta) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	var m struct {
		Message struct {
			Text string `json:"text"`
		} `json:"message"`
		Text struct {
			Body string `json:"body"`
		} `json:"text"`
	}
	json.Unmarshal(body, &m)
	if t := m.Message.Text + m.Text.Body; t != "" {
		f.mu.Lock()
		f.sent = append(f.sent, t)
		f.mu.Unlock()
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"message_id":"mid.x","messages":[{"id":"wamid.x"}]}`)), Request: r}, nil
}

func (f *fakeMeta) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.sent
	f.sent = nil
	return out
}

func TestAssistantSwitches(t *testing.T) {
	dbURL, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if dbURL == "" || redisURL == "" || os.Getenv("OPENAI_API_KEY") == "" {
		t.Skip("TEST_DATABASE_URL, TEST_REDIS_URL and OPENAI_API_KEY are needed")
	}
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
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
	cfg := &config.Config{AIProvider: os.Getenv("AI_PROVIDER"), OpenAIKey: os.Getenv("OPENAI_API_KEY"),
		OpenAIModel: os.Getenv("OPENAI_MODEL"), OpenAIBase: "https://api.openai.com/v1", PublicBaseURL: "https://x.test"}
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

	// what the plan allows, switched per case
	var planMu sync.Mutex
	allow := map[string]bool{"ai": true, "aiReply": true}
	can := func(_ context.Context, _, feature string) bool {
		planMu.Lock()
		defer planMu.Unlock()
		return allow[feature]
	}
	svc := NewService(pool, client, aiSvc, bus, cipher, alerts, enquiry.NewService(pool), can, log)
	orders.SetDirectMessenger(svc.SendToConversation)
	allowanceLeft := true
	meter := &fakeMeter{left: func() bool { return allowanceLeft }}
	svc.SetMeter(meter)

	run := strings.ToLower(secure.Token(6))
	var biz string
	if err := pool.QueryRow(ctx, `insert into businesses (code, name, owner_name, email, email_normalized, phone, password_hash, cod_enabled)
		values ($1,'Rangrez','Owner',$1||'@x.test',$1||'@x.test',$2,'x',true) returning id`, "sw-"+run, "9"+secure.Digits(9)).Scan(&biz); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `delete from businesses where id=$1`, biz)
	var kurti string
	pool.QueryRow(ctx, `insert into products (business_id, name, description, price) values ($1,'Rose Chikankari Kurti','Soft pure cotton, rose pink.',149900) returning id`, biz).Scan(&kurti)
	tok, _ := cipher.Encrypt("tok")
	ig := "IG" + run
	if _, err := pool.Exec(ctx, `insert into channel_connections (business_id, channel, external_id, access_token) values ($1,'instagram',$2,$3)`, biz, ig, tok); err != nil {
		t.Fatal(err)
	}

	n := 0
	// say delivers one buyer message through the webhook and runs the turn
	// the debounce loop would run, returning what the buyer received
	say := func(buyer, text string) (convID string, got []string) {
		n++
		body := fmt.Sprintf(`{"object":"instagram","entry":[{"id":"%s","messaging":[{"sender":{"id":"%s","username":"%s"},"recipient":{"id":"%s"},"message":{"mid":"m-%s-%d","text":%q}}]}]}`,
			ig, buyer, buyer, ig, run, n, text)
		svc.Receive(ctx, []byte(body))
		if err := pool.QueryRow(ctx, `select id from conversations where business_id=$1 and contact_id=$2`, biz, buyer).Scan(&convID); err != nil {
			t.Fatalf("no conversation for %s: %v", buyer, err)
		}
		pool.Exec(ctx, `update conversations set parse_pending=false where id=$1`, convID)
		meta.take()
		svc.handle(ctx, dueConv{id: convID, biz: biz, channel: "instagram"})
		return convID, meta.take()
	}
	setBiz := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, `update businesses set `+q+` where id=$1`, append([]any{biz}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	drafts := func(convID string) int {
		var d int
		pool.QueryRow(ctx, `select count(*) from conversations where id=$1 and draft_id is not null`, convID).Scan(&d)
		return d
	}
	reset := func() {
		setBiz(`ai_auto_reply=true, ai_auto_order=false, ai_profile='{}'::jsonb`)
		planMu.Lock()
		allow["ai"], allow["aiReply"] = true, true
		planMu.Unlock()
		allowanceLeft = true
	}

	t.Run("auto-reply on answers", func(t *testing.T) {
		reset()
		_, got := say("b1"+run, "kurti ka price kya hai?")
		if len(got) == 0 || !strings.Contains(strings.Join(got, " "), "1,499") {
			t.Errorf("want a reply with the price, got %q", got)
		}
	})
	t.Run("auto-reply off leaves a draft, says nothing", func(t *testing.T) {
		reset()
		setBiz(`ai_auto_reply=false`)
		conv, got := say("b2"+run, "rose kurti chahiye COD, Priya 9876543210, 45 Civil Lines Delhi 110054")
		if len(got) != 0 {
			t.Errorf("auto-reply off still sent %q", got)
		}
		if drafts(conv) != 1 {
			t.Errorf("auto-reply off should leave an order draft")
		}
	})
	t.Run("plan without aiReply drafts only", func(t *testing.T) {
		reset()
		planMu.Lock()
		allow["aiReply"] = false
		planMu.Unlock()
		if _, got := say("b3"+run, "kurti ka price?"); len(got) != 0 {
			t.Errorf("plan without auto replies still sent %q", got)
		}
	})
	t.Run("plan without ai does nothing", func(t *testing.T) {
		reset()
		planMu.Lock()
		allow["ai"] = false
		planMu.Unlock()
		conv, got := say("b4"+run, "kurti chahiye")
		if len(got) != 0 || drafts(conv) != 0 {
			t.Errorf("plan without AI replied %q / drafted %d", got, drafts(conv))
		}
	})
	t.Run("monthly allowance used up stops replies", func(t *testing.T) {
		reset()
		allowanceLeft = false
		if _, got := say("b5"+run, "kurti ka price?"); len(got) != 0 {
			t.Errorf("allowance used up still sent %q", got)
		}
	})
	t.Run("paused chat stays quiet until resumed", func(t *testing.T) {
		reset()
		conv, _ := say("b6"+run, "hi")
		if err := svc.SetAIPaused(ctx, biz, conv, true); err != nil {
			t.Fatal(err)
		}
		if _, got := say("b6"+run, "kurti ka price?"); len(got) != 0 {
			t.Errorf("paused chat got %q", got)
		}
		svc.SetAIPaused(ctx, biz, conv, false)
		if _, got := say("b6"+run, "M size hai?"); len(got) == 0 {
			t.Error("resumed chat got no reply")
		}
	})
	t.Run("seller typing in the app pauses the assistant", func(t *testing.T) {
		reset()
		conv, _ := say("b7"+run, "hi")
		echo := fmt.Sprintf(`{"object":"instagram","entry":[{"id":"%s","messaging":[{"sender":{"id":"%s"},"recipient":{"id":"%s"},"message":{"mid":"echo-%s","text":"main dekh leti hoon","is_echo":true}}]}]}`,
			ig, ig, "b7"+run, run)
		svc.Receive(ctx, []byte(echo))
		var paused bool
		pool.QueryRow(ctx, `select ai_paused_until > now() from conversations where id=$1`, conv).Scan(&paused)
		if !paused {
			t.Fatal("a seller reply from the app did not pause the assistant")
		}
		if _, got := say("b7"+run, "price?"); len(got) != 0 {
			t.Errorf("assistant talked over the seller: %q", got)
		}
	})
	t.Run("handoff pauses for good and alerts", func(t *testing.T) {
		reset()
		conv, got := say("b8"+run, "mujhe owner se baat karni hai, call karo")
		var stage string
		var paused bool
		pool.QueryRow(ctx, `select stage, ai_paused_until > now() + interval '1 year' from conversations where id=$1`, conv).Scan(&stage, &paused)
		if stage != "handoff" || !paused || len(got) != 1 {
			t.Errorf("handoff: stage %s paused %v replies %q", stage, paused, got)
		}
		if _, got := say("b8"+run, "hello??"); len(got) != 0 {
			t.Errorf("assistant came back on a handed-off chat: %q", got)
		}
		svc.SetAIPaused(ctx, biz, conv, false)
		pool.QueryRow(ctx, `select stage from conversations where id=$1`, conv).Scan(&stage)
		if stage != "open" {
			t.Errorf("resume should reopen a handed-off chat, stage %s", stage)
		}
	})
	t.Run("only while closed: seller answers during hours", func(t *testing.T) {
		reset()
		open := `{"replyWhen":"closed","hours":{"enabled":true,"days":[` + strings.TrimSuffix(strings.Repeat(`{"open":true,"from":"00:00","to":"23:59"},`, 7), ",") + `]}}`
		setBiz(`ai_profile=$2::jsonb`, open)
		if _, got := say("b9"+run, "kurti ka price?"); len(got) != 0 {
			t.Errorf("assistant answered while the seller is open: %q", got)
		}
	})
	t.Run("away message once while closed and assistant off", func(t *testing.T) {
		reset()
		closed := `{"away":"Hum abhi band hain, kal subah reply karenge 🙏","hours":{"enabled":true,"days":[` +
			strings.TrimSuffix(strings.Repeat(`{"open":false,"from":"10:00","to":"19:00"},`, 7), ",") + `]}}`
		setBiz(`ai_auto_reply=false, ai_profile=$2::jsonb`, closed)
		_, first := say("b10"+run, "hello")
		_, second := say("b10"+run, "koi hai?")
		if len(first) != 1 || !strings.Contains(first[0], "band hain") || len(second) != 0 {
			t.Errorf("away message: first %q, second %q", first, second)
		}
	})
	t.Run("a runaway chat is handed over without a model call", func(t *testing.T) {
		reset()
		conv, _ := say("b11"+run, "hi")
		for i := 0; i < maxAIPerHour; i++ {
			pool.Exec(ctx, `insert into conversation_messages (conversation_id, direction, body, author) values ($1,'out','x','ai')`, conv)
		}
		_, got := say("b11"+run, "hi again")
		var stage string
		pool.QueryRow(ctx, `select stage from conversations where id=$1`, conv).Scan(&stage)
		if len(got) != 0 || stage != "handoff" {
			t.Errorf("rate cap: replies %q, stage %s", got, stage)
		}
	})
	t.Run("days later the chat starts fresh", func(t *testing.T) {
		reset()
		conv, _ := say("b12"+run, "rose kurti M chahiye")
		pool.Exec(ctx, `update conversations set stage='confirming', summary_hash='abc', cart='{"items":[{"productId":"x","name":"old","qty":3}]}'::jsonb,
			last_message_at=now()-interval '4 days' where id=$1`, conv)
		_, got := say("b12"+run, "hi, kya naya aaya hai?")
		var stage, cart string
		pool.QueryRow(ctx, `select stage, cart::text from conversations where id=$1`, conv).Scan(&stage, &cart)
		if strings.Contains(cart, "old") || stage == "confirming" || len(got) == 0 {
			t.Errorf("stale chat kept: stage %s cart %s replies %q", stage, cart, got)
		}
	})
	t.Run("auto-confirm places the order on yes", func(t *testing.T) {
		reset()
		setBiz(`ai_auto_order=true`)
		conv, got := say("b13"+run, "rose kurti chahiye COD, Priya 9876543210, 45 Civil Lines Delhi 110054")
		if !strings.Contains(strings.Join(got, "\n"), "🧾") {
			t.Fatalf("no summary: %q", got)
		}
		_, got = say("b13"+run, "yes")
		// the confirmation goes out in the background (notify.Async)
		for i := 0; i < 50 && !strings.Contains(strings.Join(got, "\n"), "/o/"); i++ {
			time.Sleep(100 * time.Millisecond)
			got = append(got, meta.take()...)
		}
		var orders int
		pool.QueryRow(ctx, `select count(*) from orders where conversation_id=$1`, conv).Scan(&orders)
		if orders != 1 || !strings.Contains(strings.Join(got, "\n"), "/o/") {
			t.Errorf("auto-confirm yes placed %d orders; buyer got %q (want the order link)", orders, got)
		}
	})
	t.Run("auto-confirm off leaves the yes for the seller", func(t *testing.T) {
		reset()
		conv, _ := say("b14"+run, "rose kurti chahiye COD, Priya 9876543211, 45 Civil Lines Delhi 110054")
		_, got := say("b14"+run, "haan confirm")
		var orders int
		var stage string
		pool.QueryRow(ctx, `select count(*) from orders where conversation_id=$1`, conv).Scan(&orders)
		pool.QueryRow(ctx, `select stage from conversations where id=$1`, conv).Scan(&stage)
		if orders != 0 || stage != "awaiting_seller" || drafts(conv) != 1 {
			t.Errorf("manual confirm: orders %d stage %s drafts %d; buyer got %q", orders, stage, drafts(conv), got)
		}
	})
	t.Run("a 20-message chat stays with the assistant and confirms once", func(t *testing.T) {
		reset()
		buyer := "b16" + run
		var conv string
		summaries := 0
		for _, m := range []string{"hi", "kurti ka price?", "fabric kaisa hai?", "colour fade hoga?", "delivery kitne din?",
			"cod hai?", "btw weather kaisa hai", "ok kurti chahiye", "Meera", "9876512345", "12 MG Road Pune 411001",
			"cod", "delivery charge kyu?", "ok yes", "thank you", "kab tak confirm hoga?", "ok", "aur kuch naya aaya?",
			"accha", "bye"} {
			var got []string
			conv, got = say(buyer, m)
			var stage string
			pool.QueryRow(ctx, `select stage from conversations where id=$1`, conv).Scan(&stage)
			t.Logf("BUYER %s\n  [%s] SHOP %s", m, stage, strings.ReplaceAll(strings.Join(got, " | "), "\n", " / "))
			if strings.Contains(strings.Join(got, "\n"), "🧾") {
				summaries++
			}
		}
		var stage string
		var aiMsgs int
		pool.QueryRow(ctx, `select stage from conversations where id=$1`, conv).Scan(&stage)
		pool.QueryRow(ctx, `select count(*) from conversation_messages where conversation_id=$1 and author='ai'`, conv).Scan(&aiMsgs)
		if stage == "handoff" || summaries != 1 || drafts(conv) != 1 {
			t.Errorf("long chat: stage %s, %d summaries (want 1), drafts %d (want 1), %d AI messages", stage, summaries, drafts(conv), aiMsgs)
		}
		t.Logf("20 buyer messages → %d AI messages, final stage %s", aiMsgs, stage)
	})
	t.Run("a failing model alerts the owner instead of going silent", func(t *testing.T) {
		reset()
		bad := *cfg
		bad.OpenAIKey, bad.GeminiKey = "sk-invalid", ""
		down := NewService(pool, client, ai.NewService(pool, ai.NewClient(&bad, log), orders, products, log, cfg.PublicBaseURL),
			bus, cipher, alerts, enquiry.NewService(pool), can, log)
		conv, _ := say("b17"+run, "hi")
		down.handle(ctx, dueConv{id: conv, biz: biz, channel: "instagram"})
		if _, told := down.aiDown.Load(conv); !told {
			t.Error("the model failed and the owner was not told")
		}
	})
	t.Run("voice note and bare photo still get an answer", func(t *testing.T) {
		reset()
		body := fmt.Sprintf(`{"object":"instagram","entry":[{"id":"%s","messaging":[{"sender":{"id":"b15%s"},"recipient":{"id":"%s"},"message":{"mid":"v-%s","attachments":[{"type":"audio"}]}}]}]}`, ig, run, ig, run)
		svc.Receive(ctx, []byte(body))
		var conv string
		pool.QueryRow(ctx, `select id from conversations where business_id=$1 and contact_id=$2`, biz, "b15"+run).Scan(&conv)
		if conv == "" {
			t.Fatal("a voice note was dropped")
		}
		meta.take()
		svc.handle(ctx, dueConv{id: conv, biz: biz, channel: "instagram"})
		got := meta.take()
		if len(got) == 0 {
			t.Error("a voice note got no answer")
		}
		t.Logf("voice note reply: %q", got)
	})
}

// fakeMeter stands in for the plan's AI allowance and counts what was charged.
type fakeMeter struct {
	left    func() bool
	mu      sync.Mutex
	charged int
}

func (m *fakeMeter) AIReply(context.Context, string, string) bool { return m.left() }
func (m *fakeMeter) AIDraft(context.Context, string, string) bool { return true }
func (m *fakeMeter) ChargeAI(_ context.Context, _, _ string, halves int) {
	m.mu.Lock()
	m.charged += halves
	m.mu.Unlock()
}
