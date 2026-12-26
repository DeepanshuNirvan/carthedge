package ai

// The seller edits the shop while a buyer is mid-chat. A scripted model stands
// in for the real one, so these pin what Go decides and what it tells the
// writer, for any kind of change, on every run and without an AI key.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"carthedge/internal/config"
	"carthedge/internal/product"
	"carthedge/internal/shop"
)

// script is a fake model: it reads the buyer as told and keeps the prompts.
type script struct {
	read                    Understanding
	understood, facts, task string
	wrote                   bool
	says                    []string // drafts to write in turn; the last one repeats
}

func (s *script) service(t *testing.T) *Service {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Format   *struct{} `json:"response_format"`
			Messages []struct{ Content string }
		}
		json.NewDecoder(r.Body).Decode(&in)
		out := "Ye dekh lijiye\n" + summaryToken
		if in.Format != nil {
			b, _ := json.Marshal(s.read)
			out, s.understood = string(b), in.Messages[0].Content
		} else {
			s.facts, s.task, _ = strings.Cut(in.Messages[0].Content, "What this message must do:")
			s.wrote = true
			if len(s.says) > 0 {
				out = s.says[0]
				s.says = s.says[min(1, len(s.says)-1):]
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": out}}}})
	}))
	t.Cleanup(srv.Close)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return &Service{client: NewClient(&config.Config{OpenAIKey: "x", OpenAIModel: "m", OpenAIBase: srv.URL}, log), log: log}
}

// shownSummary is a chat whose buyer has just been sent the order card.
func shownSummary(st Store) TurnInput {
	c, q, _, _ := st.check(fullCart())
	return TurnInput{Store: st, Cart: c, Stage: "confirming", SummaryHash: st.pin(c, q),
		Transcript: []ChatLine{{Who: "shop", Text: st.summary(c, q)}, {Who: "buyer", Text: "haan confirm"}}}
}

func TestAnyLiveChangeReopensAShownSummary(t *testing.T) {
	kurti := func(st *Store) *product.Product { return &st.Products[0] }
	for name, c := range map[string]struct {
		change func(*Store)
		want   Action
		tells  string // what the writer is told to say
	}{
		"nothing changed": {func(*Store) {}, ActPlace, ""},
		"other items added": {func(st *Store) {
			st.Products = append([]product.Product{{ID: "new", Name: "New Kurti", Price: 99900, InStock: true}}, st.Products...)
		}, ActPlace, ""},
		"other items deleted":     {func(st *Store) { st.Products = st.Products[:1] }, ActPlace, ""},
		"price raised":            {func(st *Store) { kurti(st).Price = 169900 }, ActSummary, "₹1,699"},
		"price cut":               {func(st *Store) { kurti(st).Price = 99900 }, ActSummary, "₹999"},
		"option given own price":  {func(st *Store) { kurti(st).Variants[1].Price = 179900 }, ActSummary, "₹1,799"},
		"renamed":                 {func(st *Store) { kurti(st).Name = "Rose Kurti 2.0" }, ActSummary, "Rose Kurti 2.0"},
		"delivery charge changed": {func(st *Store) { st.ShippingFee = 9900 }, ActSummary, "₹99"},
		"cod charge added":        {func(st *Store) { st.Pricing.CodFee = shop.Fee{Kind: "flat", Value: 4900} }, ActSummary, "₹49"},
		"item deleted":            {func(st *Store) { st.Products = st.Products[1:] }, ActReply, "Rose Chikankari Kurti is no longer available"},
		"item out of stock":       {func(st *Store) { kurti(st).InStock = false }, ActReply, "out of stock"},
		"option out of stock":     {func(st *Store) { kurti(st).Variants[1].InStock = no() }, ActReply, "in M is out of stock"},
		"option deleted":          {func(st *Store) { kurti(st).Variants = kurti(st).Variants[:1] }, ActReply, `no option "M"`},
		"cod switched off":        {func(st *Store) { st.CodEnabled = false }, ActReply, "cash on delivery is not available"},
		"cod ceiling lowered":     {func(st *Store) { st.Policies.CodMaxOrder = 100000 }, ActReply, "needs online payment"},
		"everything deleted":      {func(st *Store) { st.Products = nil }, ActReply, "no longer available"},
	} {
		t.Run(name, func(t *testing.T) {
			in := shownSummary(testStore())
			in.Store = testStore()
			in.Store.Products[0].Variants = append([]product.Variant(nil), in.Store.Products[0].Variants...)
			c.change(&in.Store)
			m := &script{read: Understanding{Intent: "confirm", Confirmed: true, Cart: in.Cart}}
			res, err := m.service(t).Turn(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			if res.Action != c.want {
				t.Fatalf("action %s, want %s; task: %s", res.Action, c.want, m.task)
			}
			if !strings.Contains(m.task, c.tells) {
				t.Errorf("the buyer is not told %q; task: %s", c.tells, m.task)
			}
			if c.want == ActReply && res.Stage != "open" {
				t.Errorf("a dead summary can still be confirmed: stage %s", res.Stage)
			}
		})
	}
}

// What a yes to the summary does, whatever the model makes of it.
func TestOnlyACleanYesPlacesTheOrder(t *testing.T) {
	for said, want := range map[string]Action{"yep": ActPlace, "haan ji 👍": ActPlace, "ok done": ActPlace,
		"haan but agar kal tak aa jaye to hi": ActReply, "yes if delivery is free": ActReply, "हाँ लेकिन कल तक चाहिए": ActReply, "cod": ActReply} {
		in := shownSummary(testStore())
		in.Transcript[1].Text = said
		read := in.Cart
		if want == ActPlace {
			read.Address.Line = "45 Civil Lines, Delhi" // the model "tidies" the address while it reads a yes
		}
		res, err := (&script{read: Understanding{Intent: "confirm", Confirmed: true, Cart: read}}).service(t).Turn(context.Background(), in)
		if err != nil || res.Action != want {
			t.Errorf("%q: got %s, want %s (%v)", said, res.Action, want, err)
		}
	}
}

// Gone, then back: the news is told once, and a restocked item sells again.
func TestStockGoesAndComesBack(t *testing.T) {
	st := testStore()
	in := shownSummary(st)
	in.Store.Products[0].InStock = false
	in.Transcript[1].Text = "ok"
	m := &script{read: Understanding{Intent: "ack", ReplyNeeded: no(), Cart: in.Cart}}
	svc := m.service(t)
	res, _ := svc.Turn(context.Background(), in)
	if res.Action != ActReply || !strings.Contains(m.task, "out of stock") || len(res.Cart.Items) != 0 {
		t.Fatalf("an ok about an item that has gone: %s, cart %+v, task %s", res.Action, res.Cart.Items, m.task)
	}
	in.Store.Products[0].InStock = true
	in.Cart, in.Stage, in.SummaryHash = res.Cart, res.Stage, res.SummaryHash
	in.Transcript = append(in.Transcript, ChatLine{Who: "buyer", Text: "ab hai kya? M de do"})
	m.read = Understanding{Intent: "order", Cart: Cart{Items: []CartItem{{ProductID: "kurti", Name: "Rose Chikankari Kurti", Variant: "M", Qty: 1}}}}
	if res, _ = svc.Turn(context.Background(), in); res.Action != ActSummary || res.Cart.Phone == "" {
		t.Errorf("restocked item: %s, cart %+v, task %s", res.Action, res.Cart, m.task)
	}
}

func TestDeletedItemIsNeverSwappedForALookalike(t *testing.T) {
	st := testStore()
	st.Products[0] = product.Product{ID: "indigo", Name: "Indigo Chikankari Kurti", Price: 129900, InStock: true, StockQty: product.Untracked}
	cart, q, problems, _ := st.check(fullCart()) // had the Rose one, by id
	cart2, _, problems2, _ := st.check(Cart{Items: []CartItem{{ProductID: "kurti", Name: "Rose Chikankari Kurti", Qty: 1}}})
	if len(cart.Items)+len(cart2.Items)+len(q.Lines) != 0 {
		t.Fatalf("a deleted kurti became another one: %+v %+v", cart.Items, cart2.Items)
	}
	if !strings.Contains(strings.Join(problems2, ""), "no longer available") || !strings.Contains(strings.Join(problems2, ""), "Indigo Chikankari Kurti") {
		t.Errorf("problems: %v / %v", problems, problems2)
	}
	// talked about but never picked: matched by words, and said out loud
	if _, _, p, _ := st.check(Cart{Items: []CartItem{{Name: "Rose Chikankari Kurti"}}}); !strings.Contains(strings.Join(p, ""), "Indigo Chikankari Kurti; name it") {
		t.Errorf("a guess was not said out loud: %v", p)
	}
	// an id the model made up is not a product the shop removed
	got := st.realIDs(Cart{}, Cart{Items: []CartItem{{ProductID: "junk", Name: "jhumkas"}}})
	if got.Items[0].ProductID != "" {
		t.Error("a made-up id was kept")
	}
}

// Fifty new arrivals must not hide the item being discussed from the model.
func TestNewArrivalsDoNotHideTheItemInTheChat(t *testing.T) {
	st := testStore()
	old := st.Products
	st.Products = nil
	for i := range 300 {
		st.Products = append(st.Products, product.Product{ID: fmt.Sprint("n", i), Name: fmt.Sprint("Steel Bottle ", i), Price: 10000 + i, InStock: true, StockQty: product.Untracked})
	}
	st.Products = append(st.Products, old...)
	m := &script{read: Understanding{Intent: "browse", Cart: Cart{Items: []CartItem{{ProductID: "kurti", Name: "Rose Chikankari Kurti", Qty: 1}}}}}
	svc := m.service(t)
	in := TurnInput{Store: st, Transcript: []ChatLine{{Who: "buyer", Text: "jhumkas aur kurti dikhao"}}}
	if _, err := svc.Turn(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	facts := svc.facts(in, Cart{}, Quote{}, nil, nil)
	for _, want := range []string{"Rose Chikankari Kurti", "Oxidised Jhumkas"} {
		if !strings.Contains(m.understood, want) || !strings.Contains(facts, want) {
			t.Errorf("%s fell out of the prompts behind the new arrivals", want)
		}
	}
	if !strings.Contains(facts, "more are not listed here") {
		t.Error("the writer thinks the 60 products it sees are all there is")
	}
	if st.Products[0].ID != "n0" {
		t.Error("ranking reordered the caller's catalog")
	}
}

// Seen live: asked "कुर्ती का दाम क्या है" in a shop of 93 products, the model saw
// 60 bottles-and-dupattas and answered that the shop has no kurti.
func TestABigShopKnowsWhatItSells(t *testing.T) {
	st := testStore()
	old := st.Products
	st.Products = nil
	for i := range 300 {
		st.Products = append(st.Products, product.Product{ID: fmt.Sprint("n", i), Name: fmt.Sprint("Steel Bottle ", i), Price: 10000 + i*100, InStock: true, StockQty: product.Untracked})
	}
	st.Products = append(st.Products, old...)
	ask := func(said string, questions ...string) *script {
		m := &script{read: Understanding{Intent: "browse", Questions: questions}}
		if _, err := m.service(t).Turn(context.Background(), TurnInput{Store: st, Transcript: []ChatLine{{Who: "buyer", Text: said}}}); err != nil {
			t.Fatal(err)
		}
		return m
	}
	if m := ask("कुर्ती का दाम क्या है?", "price of the kurti"); !strings.Contains(m.facts, st.productLink("kurti")) {
		t.Error("asked in Hindi, the kurti did not reach the writer")
	}
	if m := ask("jhumke dikhao"); !strings.Contains(m.understood, "Oxidised Jhumkas |") || !strings.Contains(m.facts, `"Oxidised Jhumkas"`) {
		t.Error(`"jhumke" did not bring up the jhumkas`)
	}
	m := ask("kuch accha dikhao")
	for _, prompt := range []string{m.understood, m.facts} {
		if !strings.Contains(prompt, "Rose Chikankari Kurti ₹") || !strings.Contains(prompt, "Steel Bottle 250 ₹350") {
			t.Error("a product past the listed ones is not even named")
		}
	}
}

func TestNoFollowUpAboutAnItemThatIsGone(t *testing.T) {
	in := shownSummary(testStore())
	in.Nudge, in.Store.Products = true, in.Store.Products[1:]
	m := &script{}
	res, err := m.service(t).Turn(context.Background(), in)
	if err != nil || res.Action != ActSilent || m.wrote || len(res.Cart.Items) != 1 {
		t.Errorf("nudged about a deleted item: %+v %v", res, err)
	}
}

// replays the first real-model run (23 Dec 2026)
func TestGoneItemAsksForNothingElse(t *testing.T) {
	in := shownSummary(testStore())
	in.Store.Products = in.Store.Products[1:]
	_, _, problems, missing := in.Store.check(in.Cart)
	if len(problems) != 1 || len(missing) != 1 {
		t.Errorf("with nothing left to order, still asking for %v", missing)
	}
	if got := tidy(`"rose kurti" ab available nahi hai`); got != `"rose kurti" ab available nahi hai` {
		t.Errorf("half a quote left: %s", got)
	}
	if got := tidy(`"Haan ji, hai"`); got != "Haan ji, hai" {
		t.Errorf("wrapped reply kept its quotes: %s", got)
	}
}

func TestSummaryNeverCallsItsOwnItemSoldOut(t *testing.T) {
	in := shownSummary(testStore())
	in.Stage, in.SummaryHash = "open", ""
	m := &script{read: Understanding{Intent: "order", Cart: in.Cart},
		says: []string{"M size abhi out of stock hai\n" + summaryToken, "Order ready hai\n" + summaryToken}}
	res, err := m.service(t).Turn(context.Background(), in)
	if err != nil || res.Action != ActSummary || strings.Contains(res.Messages[0], "out of stock") {
		t.Errorf("sent %q %v", res.Messages, err)
	}
}

func TestMarkersNeverReachTheBuyer(t *testing.T) {
	for _, mark := range []string{"[SUMMARY]", "[S U M M A R Y]", "[ summary ]", "[Summary]"} {
		if got := strings.Join(compose(tidy("Order ready hai\n"+mark+"\nHaan bol dijiye"), "CARD"), "|"); got != "Order ready hai|CARD|Haan bol dijiye" {
			t.Errorf("%s: %s", mark, got)
		}
	}
	for _, mark := range []string{"[ASK OWNER]", "[A S K O W N E R]", "[ask_owner]"} {
		if got, asked := withoutAskOwner("Check karke batate hain " + mark); !asked || strings.Contains(got, "[") {
			t.Errorf("%s: %q %v", mark, got, asked)
		}
	}
}
