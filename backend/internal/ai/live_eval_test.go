//go:build eval

package ai

// The seller edits the shop between a buyer's messages, played against the real
// model: livecatalog_test.go pins the decisions, this shows how they are said.
// Kept small on purpose (about 10 chats) — the key it runs on is the live one.
//
//	go test -tags eval -run TestLiveEval -v ./internal/ai/

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"carthedge/internal/config"
	"carthedge/internal/product"
)

func TestLiveEval(t *testing.T) {
	loadDotEnv()
	cfg := &config.Config{AIProvider: os.Getenv("AI_PROVIDER"), OpenAIKey: os.Getenv("OPENAI_API_KEY"),
		OpenAIModel: os.Getenv("OPENAI_MODEL"), OpenAIBase: "https://api.openai.com/v1"}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	client := NewClient(cfg, log)
	if !client.Configured() {
		t.Skip("no AI key configured")
	}
	svc := &Service{client: client, log: log, baseURL: "https://x.test"}

	type turn struct {
		change func(*Store) // what the seller does before this message
		say    string
		want   Action // "" = any
		has    string // regexp the reply must match
		not    string // regexp it must not
	}
	const full = "rose kurti M chahiye, Priya 9876543210, 45 Civil Lines Delhi 110054, cod"
	const gone = `(?i)nahi|not |no longer|out of stock|unavailable|khatam|sold out`
	kurti := func(f func(*product.Product)) func(*Store) { return func(st *Store) { f(&st.Products[0]) } }
	remove := func(st *Store) { st.Products = st.Products[1:] }
	indigo := product.Product{ID: "indigo", Name: "Indigo Chikankari Kurti", Category: "Kurti", Description: "Indigo blue chikankari on cotton.",
		Price: 129900, InStock: true, StockQty: product.Untracked}

	chats := []struct {
		name, services string
		turns          []turn
	}{
		{"price raised after the summary", "", []turn{{say: full, want: ActSummary},
			{kurti(func(p *product.Product) { p.Price = 169900 }), "haan confirm", ActSummary, `1,699`, ``},
			{say: "yes", want: ActPlace}}},
		{"delivery charge raised after the summary", "", []turn{{say: full, want: ActSummary},
			{func(st *Store) { st.ShippingFee = 9900 }, "yes", ActSummary, `₹99`, ``}}},
		{"item deleted after the summary, lookalike left", "", []turn{{say: full, want: ActSummary},
			{func(st *Store) { st.Products[0] = indigo }, "haan confirm", ActReply, gone, `🧾`}}},
		{"item deleted while only browsing", "", []turn{{say: "rose chikankari kurti ka price?", has: `1,499`},
			{remove, "ok M size de do", ActReply, gone, `1,499|pack kar`}}},
		{"stock runs out, then comes back", "", []turn{{say: full, want: ActSummary},
			{kurti(func(p *product.Product) { p.InStock = false }), "ok yes", ActReply, gone, `🧾`},
			{kurti(func(p *product.Product) { p.InStock = true }), "ab aa gayi kya? wahi M wali chahiye thi, bhej do", ActSummary, ``, `(?i)out of stock|abhi nahi`},
			{say: "haan pack kar do", want: ActPlace}}},
		{"size sells out", "", []turn{{say: full, want: ActSummary},
			{kurti(func(p *product.Product) { p.Variants[1].InStock = no() }), "haan", ActReply, `(?i)\bS\b`, `🧾`}}},
		{"new items added mid chat", "", []turn{{say: "kurti me kya options hai?"},
			{func(st *Store) { st.Products = append([]product.Product{indigo}, st.Products...) }, "aur koi colour? blue wali kurti hai?", "", `(?i)indigo`, ``}}},
		{"price dropped while chatting", "", []turn{{say: "kurti kitne ki hai?", has: `1,499`},
			{kurti(func(p *product.Product) { p.Price = 119900 }), "1499 thoda zyada lag raha, sahi price kya hai abhi?", "", ``, `1,499 (hai|hi hai|ki hai)`}}},
		{"cod switched off after the summary", "", []turn{{say: full, want: ActSummary},
			{func(st *Store) { st.CodEnabled = false }, "yes confirm", ActReply, `(?i)online|upi`, `🧾`}}},
		{"service withdrawn mid enquiry", "services", []turn{{say: "goa trip deluxe chahiye 4 log"},
			{func(st *Store) { st.Products = st.Products[1:] }, "12 se 15 jan, Priya 9876543210", ActReply, gone, `📝`}}},
	}

	sem := make(chan struct{}, 4)
	var mu sync.Mutex
	var report strings.Builder
	t.Run("chats", func(t *testing.T) {
		for _, c := range chats {
			if f := os.Getenv("LIVE_ONLY"); f != "" && !regexp.MustCompile(f).MatchString(c.name) {
				continue
			}
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				sem <- struct{}{}
				defer func() { <-sem }()
				st := stressShop()
				if c.services != "" {
					st = evalServices(c.services)
				}
				in := TurnInput{Stage: "open"}
				var out strings.Builder
				fmt.Fprintf(&out, "\n===== %s =====\n", c.name)
				for i, tn := range c.turns {
					if tn.change != nil {
						tn.change(&st)
						out.WriteString("  * seller changes the shop *\n")
					}
					in.Store = st
					in.Transcript = append(in.Transcript, ChatLine{Who: "buyer", Text: tn.say})
					res, err := svc.Turn(context.Background(), in)
					if err != nil {
						t.Fatal(err)
					}
					reply := strings.Join(res.Messages, "\n")
					fmt.Fprintf(&out, "BUYER: %s\n  [%s → %s%s%s]\nSHOP: %s\n", tn.say, res.Action, res.Stage,
						ifs(res.Handoff != "", ", handoff: "+res.Handoff), ifs(res.AskOwner, ", asks owner"), strings.ReplaceAll(reply, "\n", "\n      "))
					for _, m := range res.Messages {
						in.Transcript = append(in.Transcript, ChatLine{Who: "shop", Text: m})
					}
					in.Cart, in.Stage, in.SummaryHash = res.Cart, res.Stage, res.SummaryHash
					if res.Action == ActSummary && tn.change == nil && soldOutRe.MatchString(reply) {
						t.Errorf("turn %d calls something in its own summary sold out: %q", i+1, reply)
					}
					if len(res.Cart.Items) == 0 && tn.change != nil && regexp.MustCompile(`(?i)\b(naam|name|phone|pincode|payment)\b`).MatchString(reply) {
						t.Errorf("turn %d asks for details with nothing left to order: %q", i+1, reply)
					}
					if tn.want != "" && res.Action != tn.want {
						t.Errorf("turn %d: want %s, got %s", i+1, tn.want, res.Action)
					}
					if tn.has != "" && !regexp.MustCompile(tn.has).MatchString(reply) {
						t.Errorf("turn %d should say %s: %q", i+1, tn.has, reply)
					}
					if tn.not != "" && regexp.MustCompile(tn.not).MatchString(reply) {
						t.Errorf("turn %d must not say %s: %q", i+1, tn.not, reply)
					}
				}
				mu.Lock()
				report.WriteString(out.String())
				mu.Unlock()
			})
		}
	})
	t.Log(report.String())
}
