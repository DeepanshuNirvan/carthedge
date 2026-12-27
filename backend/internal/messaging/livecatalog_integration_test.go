//go:build integration

package messaging

// The seller edits the shop while a buyer is mid-chat, on the real webhook →
// turn → order path. A scripted model stands in for the real one, and can edit
// the shop while it "thinks": the seconds between reading a chat and placing
// its order. Throwaway instances only:
//
//	TEST_DATABASE_URL=postgres://… TEST_REDIS_URL=redis://… go test -tags integration -run TestLiveCatalog ./internal/messaging/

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

func TestLiveCatalog(t *testing.T) {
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

	var reading string       // what the model makes of the chat
	var whileThinking func() // run once, while it reads
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Format *struct{} `json:"response_format"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		content := "Ye dekh lijiye\n[SUMMARY]"
		if in.Format != nil {
			content = reading
			if f := whileThinking; f != nil {
				whileThinking = nil
				f()
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
	}))
	defer model.Close()

	cfg := &config.Config{OpenAIKey: "x", OpenAIModel: "m", OpenAIBase: model.URL, PublicBaseURL: "https://x.test"}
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
	svc := NewService(pool, client, aiSvc, bus, cipher, alerts, enquiry.NewService(pool),
		func(context.Context, string, string) bool { return true }, log)

	run := strings.ToLower(secure.Token(6))
	var biz string
	if err := pool.QueryRow(ctx, `insert into businesses (code, name, owner_name, email, email_normalized, phone, password_hash, cod_enabled, ai_auto_reply)
		values ($1,'Rangrez','Owner',$1||'@x.test',$1||'@x.test',$2,'x',true,true) returning id`, "lc-"+run, "9"+secure.Digits(9)).Scan(&biz); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `delete from businesses where id=$1`, biz)
	tok, _ := cipher.Encrypt("tok")
	ig := "IG" + run
	if _, err := pool.Exec(ctx, `insert into channel_connections (business_id, channel, external_id, access_token) values ($1,'instagram',$2,$3)`, biz, ig, tok); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if ct, err := pool.Exec(ctx, q, args...); err != nil || ct.RowsAffected() == 0 {
			t.Fatalf("%s: %v", q, err)
		}
	}

	n := 0
	say := func(buyer, text string) (string, string) {
		t.Helper()
		n++
		svc.Receive(ctx, []byte(fmt.Sprintf(`{"object":"instagram","entry":[{"id":"%s","messaging":[{"sender":{"id":"%s"},"recipient":{"id":"%s"},"message":{"mid":"l-%s-%d","text":%q}}]}]}`,
			ig, buyer, ig, run, n, text)))
		var conv string
		if err := pool.QueryRow(ctx, `update conversations set parse_pending=false where business_id=$1 and contact_id=$2 returning id`, biz, buyer).Scan(&conv); err != nil {
			t.Fatal(err)
		}
		meta.take()
		svc.handle(ctx, dueConv{id: conv, biz: biz, channel: "instagram"})
		return conv, strings.Join(meta.take(), "\n")
	}
	// summary starts a chat about a fresh kurti in M and brings it to the card
	summary := func(t *testing.T, auto bool) (buyer, conv, id string) {
		t.Helper()
		exec(`update businesses set ai_auto_order=$2 where id=$1`, biz, auto)
		// an earlier case's kurti has the same name: a rightful match, not this one
		pool.Exec(ctx, `update products set active=false where business_id=$1`, biz)
		if err := pool.QueryRow(ctx, `insert into products (business_id, name, price) values ($1,'Rose Kurti',149900) returning id`, biz).Scan(&id); err != nil {
			t.Fatal(err)
		}
		exec(`insert into product_variants (product_id, name) values ($1,'M'),($1,'S')`, id)
		reading = fmt.Sprintf(`{"intent":"order","language":"Hinglish","cart":{"items":[{"productId":%q,"name":"Rose Kurti","variant":"M","qty":1}],
			"name":"Priya","phone":"9876543210","address":{"line":"45 Civil Lines","city":"Delhi","pincode":"110054"},"payment":"cod"}}`, id)
		buyer = "b" + secure.Digits(9)
		conv, got := say(buyer, "rose kurti M chahiye, Priya 9876543210, 45 Civil Lines Delhi 110054, cod")
		if !strings.Contains(got, "Total: ₹1,499") {
			t.Fatalf("no summary to confirm: %q", got)
		}
		return buyer, conv, id
	}
	placed := func(conv string) (count, total int) {
		pool.QueryRow(ctx, `select count(*), coalesce(sum(total),0) from orders where conversation_id=$1`, conv).Scan(&count, &total)
		return
	}
	raise := func(id string) func() {
		return func() { exec(`update products set price=169900 where id=$1`, id) }
	}

	for name, racing := range map[string]bool{"price raised before the yes": false, "price raised while the yes is being placed": true} {
		t.Run(name, func(t *testing.T) {
			buyer, conv, id := summary(t, true)
			if racing {
				whileThinking = raise(id)
			} else {
				raise(id)()
			}
			_, got := say(buyer, "haan confirm")
			if c, _ := placed(conv); c != 0 || !strings.Contains(got, "Total: ₹1,699") {
				t.Fatalf("placed %d orders at a price never shown; buyer got %q", c, got)
			}
			say(buyer, "haan confirm")
			if c, total := placed(conv); c != 1 || total != 169900 {
				t.Errorf("after a yes to the new card: %d orders, total %d", c, total)
			}
		})
	}
	for name, change := range map[string]func(string){
		"deleted":      func(id string) { products.Delete(ctx, biz, id) },
		"out of stock": func(id string) { off := false; products.SetStock(ctx, biz, id, &off, nil, nil) },
		"option removed": func(id string) {
			exec(`delete from product_variants where product_id=$1 and name='M'`, id)
		},
	} {
		t.Run(name+" while the yes is being placed", func(t *testing.T) {
			buyer, conv, id := summary(t, true)
			whileThinking = func() { change(id) }
			_, got := say(buyer, "haan confirm")
			if c, _ := placed(conv); c != 0 {
				t.Fatalf("placed an order for an item that was gone")
			}
			if got == "" || strings.Contains(got, "Thank you") || strings.Contains(got, "🧾") {
				t.Errorf("the buyer was not told it is gone: %q", got)
			}
			var stage string
			pool.QueryRow(ctx, `select stage from conversations where id=$1`, conv).Scan(&stage)
			if stage != "open" {
				t.Errorf("chat left in stage %s", stage)
			}
		})
	}
	t.Run("a draft never bills more than the buyer's yes", func(t *testing.T) {
		buyer, conv, id := summary(t, false)
		say(buyer, "haan confirm")
		var draft string
		if err := pool.QueryRow(ctx, `select id from ai_drafts where conversation_id=$1 and status='pending'`, conv).Scan(&draft); err != nil {
			t.Fatal(err)
		}
		raise(id)()
		if _, err := aiSvc.ConfirmDraft(ctx, biz, draft, nil); err == nil || !strings.Contains(err.Error(), "₹1,699") {
			t.Fatalf("a raised price was billed on an old yes: %v", err)
		}
		exec(`update products set price=149900 where id=$1`, id)
		if _, err := aiSvc.ConfirmDraft(ctx, biz, draft, nil); err != nil {
			t.Fatalf("the agreed price should still go through: %v", err)
		}
	})
	t.Run("a draft for a removed option is refused", func(t *testing.T) {
		buyer, conv, id := summary(t, false)
		say(buyer, "haan confirm")
		var draft string
		pool.QueryRow(ctx, `select id from ai_drafts where conversation_id=$1 and status='pending'`, conv).Scan(&draft)
		exec(`delete from product_variants where product_id=$1 and name='M'`, id)
		if _, err := aiSvc.ConfirmDraft(ctx, biz, draft, nil); err == nil || !strings.Contains(err.Error(), "does not come in") {
			t.Errorf("ordered a kurti with no size on it: %v", err)
		}
	})
}
