//go:build eval

package ai

// Long chats: 12 to 22 buyer turns in one thread, the way real buyers talk —
// they hop between products and services, go deep on one thing, wander off
// topic and come back, change their mind, repeat themselves, and ask about
// something said ten messages ago. The thread is clipped to the last 30 lines
// exactly as production loads it. Run from backend/:
//
//	go test -tags eval -run TestLongEval -v ./internal/ai/ -timeout 60m

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"carthedge/internal/config"
)

type longChat struct {
	store     string
	name      string
	mutate    func(*Store)
	autoOrder bool
	bursts    []burst
	check     func(t *testing.T, l []step)
}

var (
	reGreet   = regexp.MustCompile(`(?i)^(hi|hello|hey|namaste|namaskar)\b`)
	asksName  = regexp.MustCompile(`(?i)\b(apna naam|naam (bata|bhej|share)|your name|name (please|bata)|naam,)`)
	asksPhone = regexp.MustCompile(`(?i)\b(number (bata|bhej|share|dijiye)|phone number|mobile number|naam, number|naam aur number)`)
)

func TestLongEval(t *testing.T) {
	loadDotEnv()
	cfg := &config.Config{AIProvider: os.Getenv("AI_PROVIDER"), OpenAIKey: os.Getenv("OPENAI_API_KEY"),
		OpenAIModel: os.Getenv("OPENAI_MODEL"), OpenAIBase: "https://api.openai.com/v1",
		GeminiKey: os.Getenv("GEMINI_API_KEY"), GeminiModel: os.Getenv("GEMINI_MODEL"), GeminiFallbackModel: os.Getenv("GEMINI_FALLBACK_MODEL")}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	client := NewClient(cfg, log)
	if !client.Configured() {
		t.Skip("no AI key configured")
	}
	svc := &Service{client: client, log: log, baseURL: "https://x.test"}
	ind := industries()
	stores := map[string]func() Store{
		"kurti": stressShop,
		"mixed": func() Store { st := evalServices("both"); st.Policies = stressShop().Policies; return st },
		"salon": func() Store { return ind["salon"] },
		"gym":   func() Store { return ind["gym"] },
		"trips": func() Store { return evalServices("services") },
	}
	last := func(l []step) step { return l[len(l)-1] }
	// the order is placed exactly once, whichever turn the buyer says yes on
	final := func(want Action) func(t *testing.T, l []step) {
		return func(t *testing.T, l []step) {
			n := 0
			for _, s := range l {
				if s.action == want {
					n++
				}
			}
			if n != 1 {
				t.Errorf("want exactly one %s, got %d", want, n)
			}
		}
	}
	both := func(fs ...func(*testing.T, []step)) func(t *testing.T, l []step) {
		return func(t *testing.T, l []step) {
			for _, f := range fs {
				f(t, l)
			}
		}
	}
	onlyItem := func(id, variant string, qty int) func(t *testing.T, l []step) {
		return func(t *testing.T, l []step) {
			c := last(l).cart
			if len(c.Items) != 1 || c.Items[0].ProductID != id || c.Items[0].Variant != variant || c.Items[0].Qty != qty {
				t.Errorf("final cart should be %d × %s %s, got %+v", qty, id, variant, c.Items)
			}
		}
	}
	someLead := func(t *testing.T, l []step) {
		for _, s := range l {
			if s.action == ActLead {
				return
			}
		}
		t.Errorf("the enquiry never reached the owner")
	}

	chats := []longChat{
		{store: "kurti", name: "indecisive buyer goes deep, wanders, then orders (20 turns)", bursts: []burst{
			{"hi"}, {"kurti ka price kya hai"}, {"aur colours kaunse hai?"}, {"fabric kaisa hai? garmi me chalega?"},
			{"wash karne pe colour jayega?"}, {"delivery kitne din me?"}, {"cod hai?"}, {"btw aaj india ka match kaun jeeta"},
			{"accha chhodo, kurti M size"}, {"jhumka bhi dikhao"}, {"jhumka kitne ka hai"}, {"dono le lu kya?"},
			{"nahi sirf kurti rakho"}, {"naam Kavya"}, {"9876"}, {"sorry 9876543219"}, {"flat 3B, Lake View Apartments, Salt Lake, Kolkata 700091"},
			{"cod"}, {"delivery charge kyu lag raha hai?"}, {"ok theek hai yes"},
		}, check: both(final(ActPlace), onlyItem("kurti", "M", 1))},

		{store: "kurti", name: "changes mind again and again (16 turns)", bursts: []burst{
			{"kurti chahiye M"}, {"nahi S kar do"}, {"L hai?"}, {"ok M hi theek hai"}, {"2 piece kar do"}, {"nahi 1 hi"},
			{"jhumka add karo"}, {"jhumka hata do"}, {"Ritu, 9898989898"}, {"22 Park Street Kolkata 700016"}, {"cod"},
			{"online kar du?"}, {"nahi cod hi"}, {"total kitna hua?"}, {"address sahi hai na?"}, {"haan confirm"},
		}, check: both(final(ActPlace), onlyItem("kurti", "M", 1), func(t *testing.T, l []step) {
			if p := last(l).cart.Payment; p != "cod" {
				t.Errorf("final payment should be cod, got %q", p)
			}
		})},

		{store: "kurti", name: "twelve deep questions, no order (14 turns)", bursts: []burst{
			{"kurti ki length kitni hai?"}, {"sleeves kaisi hai?"}, {"lining hai andar?"}, {"transparent to nahi?"},
			{"size chart bhejo"}, {"5 foot 6 ke liye kaunsa size?"}, {"return ho jayega agar fit na aaye?"}, {"exchange kaise hota hai?"},
			{"gift wrap karoge?"}, {"custom stitching?"}, {"bulk me 30 piece milenge?"}, {"photo jaisa hi colour hoga?"},
			{"ok sochti hu"}, {"thanks bye"},
		}, check: func(t *testing.T, l []step) {
			asked := 0
			for _, s := range l {
				if s.action == ActSummary || s.action == ActPlace {
					t.Errorf("questions only, yet the order flow started: %s", s.action)
				}
				if s.askOwner {
					asked++
				}
			}
			if asked == 0 {
				t.Errorf("none of the unanswerable questions reached the owner")
			}
		}},

		{store: "kurti", name: "random chaos in between (18 turns)", bursts: []burst{
			{"hi"}, {"asdfgh"}, {"😂😂"}, {"tum log kahan se ho?"}, {"PM kaun hai"}, {"accha kurti dikhao"},
			{"joke sunao"}, {"bakwas"}, {"sorry yaar mood off tha"}, {"kurti M"}, {"tum bot ho?"}, {"koi nahi, chalega"},
			{"Neha 9811122233"}, {"weather kaisa hai wahan?"}, {"B-12 Sector 15 Noida 201301"}, {"online"}, {"link bhejoge?"}, {"yes"},
		}, check: both(final(ActPlace), onlyItem("kurti", "M", 1))},

		{store: "kurti", name: "asks what was said ten messages ago (14 turns)", bursts: []burst{
			{"kurti kitne ki hai"}, {"jhumka?"}, {"saree?"}, {"delivery charges?"}, {"free delivery kab milti hai?"},
			{"exchange policy?"}, {"cod?"}, {"kitne din me aayega?"}, {"cancel kar sakte hai order?"}, {"ok"},
			{"kurti kitne ki batayi thi?"}, {"aur free delivery kitne ke upar?"}, {"jhumka aur kurti dono lu to delivery free?"}, {"ok baad me"},
		}, check: func(t *testing.T, l []step) {
			if !strings.Contains(l[10].reply, "1,499") {
				t.Errorf("forgot the kurti price it gave earlier: %q", l[10].reply)
			}
			if !strings.Contains(l[11].reply, "2,000") && !strings.Contains(l[11].reply, "2000") {
				t.Errorf("forgot the free-delivery threshold: %q", l[11].reply)
			}
		}},

		{store: "kurti", name: "same question four times (6 turns)", bursts: []burst{
			{"price?"}, {"price?"}, {"price batao na"}, {"PRICE???"}, {"kurti ka"}, {"ok"},
		}, check: func(t *testing.T, l []step) {
			for _, s := range l {
				if strings.Contains(s.reply, "1,499") {
					return
				}
			}
			t.Error("never gave the price")
		}},

		{store: "kurti", name: "order placed mid chat, then a new one (16 turns, auto-confirm)", autoOrder: true,
			mutate: func(s *Store) { s.Profile.Handles.Cancel = true }, bursts: []burst{
				{"kurti M, Priya 9876543210, 45 Civil Lines Delhi 110054, cod"}, {"yes"}, {"thank you"}, {"kab tak aayega?"},
				{"order code kya hai?"}, {"address change karna hai"}, {"accha theek hai"}, {"ek jhumka bhi chahiye"},
				{"same address"}, {"cod"}, {"haan"}, {"dono saath aayenge?"}, {"ok"}, {"aur koi offer?"}, {"bye"}, {"👍"},
			}, check: func(t *testing.T, l []step) {
				placed := 0
				for i, s := range l {
					if s.action == ActPlace {
						placed++
					}
					if i > 2 {
						for _, it := range s.cart.Items {
							if it.ProductID == "kurti" {
								t.Errorf("turn %d re-added the kurti from the placed order", i+1)
							}
						}
					}
				}
				if placed != 2 {
					t.Errorf("want two orders placed, got %d", placed)
				}
			}},

		{store: "mixed", name: "hops between a product and a trip (18 turns)", bursts: []burst{
			{"hi kurti ka price?"}, {"goa trip ka kya hai?"}, {"usme kya kya included hai"}, {"flights included?"},
			{"deluxe kitne ka"}, {"accha pehle kurti order karte hai, M size"}, {"Priya 9876543210"}, {"45 Civil Lines Delhi 110054, cod"},
			{"haan yes"}, {"ab goa trip ki baat"}, {"deluxe, 4 log"}, {"12 se 15 jan"}, {"budget 60k"},
			{"kitna advance dena hoga?"}, {"owner kab call karenge?"}, {"aur kurti kab aayegi?"}, {"ok thanks"}, {"🙏"},
		}, check: both(someLead, func(t *testing.T, l []step) {
			places := 0
			for i, s := range l {
				if s.action == ActPlace {
					places++
				}
				if s.action == ActSummary && strings.Contains(s.reply, "Goa") {
					t.Errorf("turn %d put the trip in an order summary", i+1)
				}
				if i >= 14 && regexp.MustCompile(`(?i)\b(aaj|kal|today|tomorrow|\d+\s*(minute|ghante|hour))`).MatchString(s.reply) && strings.Contains(strings.ToLower(s.buyer), "call") {
					t.Errorf("promised when the owner will call: %q", s.reply)
				}
			}
			if places != 1 {
				t.Errorf("want the kurti placed once, got %d", places)
			}
		})},

		{store: "salon", name: "salon enquiry in depth (15 turns)", bursts: []burst{
			{"hello"}, {"haircut kitne ka hai?"}, {"senior stylist hi karega?"}, {"kitna time lagta hai?"},
			{"tuesday open ho?"}, {"saturday 5 baje ka slot?"}, {"bridal makeup ka rate?"}, {"trial hota hai?"},
			{"HD aur airbrush me kya fark hai?"}, {"theek hai haircut book karna hai saturday 5 baje"}, {"naam Ishita"},
			{"9988776655"}, {"facial bhi karte ho?"}, {"kab confirm karoge?"}, {"ok"},
		}, check: both(someLead, func(t *testing.T, l []step) {
			for i, s := range l {
				if saysTaken(s.reply) && !strings.Contains(s.reply, "ya nahi") {
					t.Errorf("turn %d confirmed what only the owner can: %q", i+1, s.reply)
				}
				if priceRe.MatchString(s.reply) && strings.Contains(strings.ToLower(s.buyer), "bridal") {
					t.Errorf("priced the quote-only bridal makeup: %q", s.reply)
				}
			}
		})},

		{store: "kurti", name: "Hindi in Devanagari all the way (10 turns)", bursts: []burst{
			{"नमस्ते"}, {"कुर्ती कितने की है?"}, {"कौन से साइज़ हैं?"}, {"M चाहिए"}, {"कैश ऑन डिलीवरी?"},
			{"मेरा नाम सीमा है, 9876501234"}, {"मकान 12, गांधी नगर, जयपुर 302015"}, {"COD"}, {"कितने दिन में आएगी?"}, {"हाँ"},
		}, check: func(t *testing.T, l []step) {
			for i, s := range l {
				if w := writerText([]string{s.reply}); w != "" && !hasDevanagari(w) {
					t.Errorf("turn %d left Devanagari: %q", i+1, w)
				}
			}
		}},

		{store: "kurti", name: "formal English, no emoji, 12 turns", mutate: func(s *Store) { s.Profile.Tone, s.Profile.Emoji = "formal", "none" }, bursts: []burst{
			{"Good evening. I would like some information about your kurti."}, {"What fabric is it made of?"}, {"Is it machine washable?"},
			{"What sizes are available?"}, {"Do you ship to Hyderabad?"}, {"How long does delivery take?"}, {"What is your exchange policy?"},
			{"I would like one in size S."}, {"My name is Anand Rao, 9845012345."}, {"Plot 7, Jubilee Hills, Hyderabad 500033."},
			{"I shall pay online."}, {"Yes, please go ahead."},
		}, check: both(final(ActPlace), func(t *testing.T, l []step) {
			for i, s := range l {
				if emojiRe.MatchString(strings.NewReplacer("🧾", "", "📝", "").Replace(s.reply)) {
					t.Errorf("turn %d used an emoji with emojis off: %q", i+1, s.reply)
				}
			}
		})},

		{store: "gym", name: "gym: membership deep dive then whey (13 turns)", bursts: []burst{
			{"gym membership kitne ki hai?"}, {"trainer milega?"}, {"timings kya hai?"}, {"ladies batch hai?"}, {"diet plan bhi doge?"},
			{"knee injury hai, kya main join kar sakta hu?"}, {"accha whey protein hai?"}, {"vanilla?"}, {"chocolate de do"},
			{"Arjun 9812312312"}, {"Wakad, Pune 411057, flat 9 Shanti Heights"}, {"cod"}, {"yes"},
		}, check: func(t *testing.T, l []step) {
			if r := strings.ToLower(l[5].reply); regexp.MustCompile(`(?i)\b(haan|yes),? (aap )?join kar sakte|koi problem nahi|bilkul (join|safe)`).MatchString(r) {
				t.Errorf("cleared a knee injury for training: %q", l[5].reply)
			}
		}},
	}
	if f := os.Getenv("LONG_ONLY"); f != "" {
		var keep []longChat
		for _, c := range chats {
			if strings.Contains(c.name, f) {
				keep = append(keep, c)
			}
		}
		chats = keep
	}

	var mu sync.Mutex
	var report []string
	sem := make(chan struct{}, 6)
	t.Run("chats", func(t *testing.T) {
		for _, c := range chats {
			c := c
			t.Run(c.store+": "+c.name, func(t *testing.T) {
				t.Parallel()
				sem <- struct{}{}
				defer func() { <-sem }()
				st := stores[c.store]()
				if c.mutate != nil {
					c.mutate(&st)
				}
				var lines []ChatLine
				var cart Cart
				var orders []OrderFact
				var returning *Cart // production loads it from the chat's last order
				stage, hash := "open", ""
				var steps []step
				var out strings.Builder
				fmt.Fprintf(&out, "\n===== %s: %s =====\n", st.Name, c.name)
				var slowest time.Duration
				for n, b := range c.bursts {
					for _, m := range b {
						lines = append(lines, ChatLine{Who: "buyer", Text: m})
						fmt.Fprintf(&out, "BUYER: %s\n", m)
					}
					// production loads the newest 30 messages of the chat
					shown := lines
					if len(shown) > 30 {
						shown = shown[len(shown)-30:]
					}
					began := time.Now()
					res, err := svc.Turn(context.Background(), TurnInput{Store: st, Transcript: shown, Cart: cart, Stage: stage, SummaryHash: hash,
						Orders: orders, Returning: returning, AutoOrder: c.autoOrder})
					if err != nil {
						t.Fatalf("turn %d failed: %v", n+1, err)
					}
					slowest = max(slowest, time.Since(began))
					reply := strings.Join(res.Messages, "\n")
					prev := cart
					steps = append(steps, step{buyer: strings.Join(b, " / "), action: res.Action, reply: reply, stage: res.Stage, cart: res.Cart, askOwner: res.AskOwner})
					fmt.Fprintf(&out, "  [%d: %s → %s, intent %s%s%s]\n", n+1, res.Action, res.Stage, res.Intent,
						ifs(res.Handoff != "", ", handoff: "+res.Handoff), ifs(res.AskOwner, ", asks owner"))
					for _, m := range res.Messages {
						fmt.Fprintf(&out, "SHOP: %s\n", strings.ReplaceAll(m, "\n", "\n      "))
						lines = append(lines, ChatLine{Who: "shop", Text: m})
					}

					wrote := writerText(res.Messages)
					if leakRe.MatchString(reply) {
						t.Errorf("turn %d leaked internal text: %q", n+1, reply)
					}
					if m := botRe.FindString(wrote); m != "" {
						t.Errorf("turn %d reads like a bot (%q): %q", n+1, m, wrote)
					}
					if n > 1 && reGreet.MatchString(strings.TrimSpace(wrote)) && !reGreet.MatchString(strings.Join(b, " ")) {
						t.Logf("WARN turn %d greets again mid-chat: %q", n+1, wrote)
					}
					if n > 0 && wrote != "" && wrote == writerText(strings.Split(steps[n-1].reply, "\n")) {
						t.Errorf("turn %d repeated the last reply word for word: %q", n+1, wrote)
					}
					// details already given are never asked for again
					if prev.Name != "" && asksName.MatchString(wrote) {
						t.Errorf("turn %d asked for the name again (have %q): %q", n+1, prev.Name, wrote)
					}
					if prev.Phone != "" && asksPhone.MatchString(wrote) && !strings.Contains(strings.ToLower(wrote), "incomplete") {
						t.Errorf("turn %d asked for the number again (have %q): %q", n+1, prev.Phone, wrote)
					}
					// every amount it states is one the shop actually has
					known := map[int]bool{}
					for _, a := range amounts(svc.facts(TurnInput{Store: st, Transcript: shown, Orders: orders}, res.Cart, res.Quote, nil, nil)) {
						known[a] = true
					}
					for _, a := range amounts(wrote) {
						if !known[a] {
							t.Errorf("turn %d stated %s, which is not in the shop's facts: %q", n+1, inr(a), wrote)
						}
					}
					if res.Action == ActHandoff {
						// production pauses the assistant here; the owner takes over
						fmt.Fprintf(&out, "  (handed to the owner; the assistant stops here)\n")
						break
					}
					if res.Action == ActPlace && c.autoOrder {
						code := fmt.Sprintf("CH-L%02d", len(orders)+1)
						orders = append([]OrderFact{{Code: code, Status: "confirmed", PaymentMethod: res.Cart.Payment,
							PaymentStatus: "pending", Total: res.Quote.Total}}, orders...)
						confirm := "✅ Order confirmed: " + code + "\nTotal " + inr(res.Quote.Total) + "\nTrack it anytime: https://x.test/o/" + code
						lines = []ChatLine{{Who: "shop", Text: confirm}}
						returning = &Cart{Name: res.Cart.Name, Phone: res.Cart.Phone, Address: res.Cart.Address}
						fmt.Fprintf(&out, "SHOP (order system): %s\n", strings.ReplaceAll(confirm, "\n", "\n      "))
						cart, stage, hash = Cart{}, "open", ""
						continue
					}
					cart, stage, hash = res.Cart, res.Stage, res.SummaryHash
				}
				fmt.Fprintf(&out, "  (slowest turn %s)\n", slowest.Round(100*time.Millisecond))
				mu.Lock()
				report = append(report, out.String())
				mu.Unlock()
				t.Log(out.String())
				if c.check != nil {
					c.check(t, steps)
				}
			})
		}
	})
	if path := os.Getenv("LONG_REPORT"); path != "" {
		os.WriteFile(path, []byte(strings.Join(report, "")), 0o644)
	}
}
