package ai

import (
	"strings"
	"testing"

	"carthedge/internal/customer"
	"carthedge/internal/product"
	"carthedge/internal/shop"
)

func no() *bool { b := false; return &b }
func qty(n int) *int {
	return &n
}

func testStore() Store {
	return Store{
		ID: "biz", Name: "Rangrez", Code: "rangrez", BaseURL: "https://x.test", City: "Jaipur",
		ShippingFee: 5000, FreeShippingAbove: 200000, CodEnabled: true, OnlinePay: true,
		Products: []product.Product{
			{ID: "kurti", Name: "Rose Chikankari Kurti", Price: 149900, InStock: true, StockQty: product.Untracked,
				Variants: []product.Variant{{ID: "vS", Name: "S"}, {ID: "vM", Name: "M"}, {ID: "vL", Name: "L", InStock: no(), StockQty: qty(0)}}},
			{ID: "jhumka", Name: "Oxidised Jhumkas", Price: 89900, InStock: true, StockQty: 2},
			{ID: "saree", Name: "Blue Silk Saree", Price: 499900, InStock: false, StockQty: 0},
		},
	}
}

func fullCart() Cart {
	return Cart{
		Items: []CartItem{{ProductID: "kurti", Variant: "M", Qty: 1}},
		Name:  "Priya", Phone: "+91 98765 43210",
		Address: customer.Address{Line: "45 Civil Lines", City: "Delhi", Pincode: "110054"},
		Payment: "cod",
	}
}

func TestCheckPricesFromCatalogAndFindsNothingMissing(t *testing.T) {
	c, q, problems, missing := testStore().check(fullCart())
	if len(problems) != 0 || len(missing) != 0 {
		t.Fatalf("problems=%v missing=%v", problems, missing)
	}
	if c.Phone != "9876543210" {
		t.Errorf("phone not normalised: %q", c.Phone)
	}
	if q.Subtotal != 149900 || q.Shipping != 5000 || q.Total != 154900 || q.Lines[0].VariantID != "vM" {
		t.Errorf("bad quote: %+v", q)
	}
}

func TestCheckFreeShippingAboveThreshold(t *testing.T) {
	c := fullCart()
	c.Items[0].Qty = 2 // ₹2,998 ≥ ₹2,000
	_, q, _, _ := testStore().check(c)
	if q.Shipping != 0 || q.Total != 299800 {
		t.Errorf("free delivery not applied: %+v", q)
	}
}

func TestCheckRejectsWhatTheShopCannotSell(t *testing.T) {
	c := fullCart()
	c.Items = []CartItem{
		{ProductID: "saree", Qty: 1},               // out of stock
		{Name: "Gold Necklace", Qty: 1},            // not in catalog
		{ProductID: "kurti", Variant: "L", Qty: 1}, // option out of stock
		{ProductID: "jhumka", Qty: 5},              // only 2 left
	}
	got, q, problems, missing := testStore().check(c)
	if len(problems) != 4 {
		t.Fatalf("want 4 problems, got %v", problems)
	}
	if len(got.Items) != 2 || got.Items[1].Qty != 2 {
		t.Errorf("unsellable items kept or qty not capped: %+v", got.Items)
	}
	if !strings.Contains(strings.Join(missing, "|"), "which option of Rose Chikankari Kurti (S, M)") {
		t.Errorf("must ask for an available option, missing=%v", missing)
	}
	if q.Subtotal != 2*89900 {
		t.Errorf("only priced lines count: %+v", q)
	}
}

func TestCheckNeedsEveryDeliveryDetail(t *testing.T) {
	c := fullCart()
	c.Name, c.Address.Pincode, c.Payment = "", "11005", "upi"
	c.Phone = "12345"
	_, _, problems, missing := testStore().check(c)
	joined := strings.Join(missing, "|")
	for _, want := range []string{"name", "phone number", "pincode", "payment:"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %v", want, missing)
		}
	}
	if len(problems) != 2 {
		t.Errorf("bad phone and pincode must be explained: %v", problems)
	}
}

func TestCheckOnlyOffersPaymentTheShopTakes(t *testing.T) {
	st := testStore()
	st.CodEnabled = false
	c, _, problems, _ := st.check(fullCart())
	if c.Payment != "" || len(problems) != 1 {
		t.Errorf("COD must be refused when disabled: payment=%q problems=%v", c.Payment, problems)
	}
}

func TestDecide(t *testing.T) {
	cart := fullCart()
	h := cart.hash()
	cases := []struct {
		name     string
		u        Understanding
		stage    string
		hash     string
		complete bool
		want     Action
	}{
		{"handoff wins", Understanding{Intent: "order", Handoff: "refund", Confirmed: true}, "confirming", h, true, ActHandoff},
		{"yes to the summary shown", Understanding{Intent: "confirm", Confirmed: true}, "confirming", h, true, ActPlace},
		{"yes but cart changed since summary", Understanding{Intent: "confirm", Confirmed: true}, "confirming", "other", true, ActSummary},
		{"yes before any summary", Understanding{Intent: "confirm", Confirmed: true}, "open", "", true, ActSummary},
		{"yes to an incomplete order", Understanding{Intent: "confirm", Confirmed: true}, "confirming", h, false, ActReply},
		{"ok after details completes it", Understanding{Intent: "ack", ReplyNeeded: no()}, "open", "", true, ActSummary},
		{"ok with nothing pending", Understanding{Intent: "ack", ReplyNeeded: no()}, "open", "", false, ActSilent},
		{"question while summary shown", Understanding{Intent: "browse"}, "confirming", h, true, ActReply},
		{"later holds the summary back", Understanding{Intent: "later"}, "open", "", true, ActReply},
		{"missing replyNeeded still replies", Understanding{Intent: "browse"}, "open", "", false, ActReply},
		{"spam", Understanding{Intent: "spam", ReplyNeeded: no()}, "open", "", false, ActSilent},
	}
	for _, c := range cases {
		if got := decide(c.u, c.stage, c.hash == cart.hash(), c.complete, false); got != c.want {
			t.Errorf("%s: got %s want %s", c.name, got, c.want)
		}
	}
}

func TestMergeKeepsWhatTheBuyerAlreadySaid(t *testing.T) {
	prev := fullCart()
	next := merge(prev, Cart{Address: customer.Address{Pincode: "110001"}}, "order")
	if next.Name != "Priya" || len(next.Items) != 1 || next.Address.Line != "45 Civil Lines" || next.Address.Pincode != "110001" {
		t.Errorf("merge lost context: %+v", next)
	}
	if got := merge(prev, Cart{}, "decline"); len(got.Items) != 0 {
		t.Errorf("a decline may clear the items: %+v", got)
	}
	// "order kab aayega?" after an order: the model re-adds that order's items
	if got := merge(Cart{}, Cart{Items: []CartItem{{ProductID: "kurti", Qty: 1}}}, "status"); len(got.Items) != 0 {
		t.Errorf("a status question must not start a cart: %+v", got)
	}
}

func TestGroundedRefusesInventedAmountsAndLinks(t *testing.T) {
	facts := `{"price":"₹1,499","delivery":"₹50","link":"https://x.test/s/rangrez"}`
	ok, _ := grounded("Ji, kurti ₹1,499 ki hai, delivery ₹50. Dekhiye: https://x.test/s/rangrez", facts)
	if !ok {
		t.Error("grounded reply was refused")
	}
	if ok, _ := grounded("Aapke liye special ₹999 me de denge", facts); ok {
		t.Error("an invented price got through")
	}
	if ok, _ := grounded("Rs. 1,299 only", facts); ok {
		t.Error("an invented Rs amount got through")
	}
	if ok, _ := grounded("Order here https://bit.ly/abc", facts); ok {
		t.Error("an invented link got through")
	}
}

// A price or a discount is invented however it is written, not only behind a ₹.
func TestRefusesInventedNumbersInAnyForm(t *testing.T) {
	facts := `{"price":"₹1,499","mrp":"₹1,999","notesFromSeller":"gift box 150/- extra","about":"90% cotton","activeOffers":["FEST: 10% off on orders above ₹1,000"]}`
	chat := "buyer: 700 me de do, flat 402 Shanti Nagar"
	for reply, want := range map[string]bool{
		"Kurti 1499 rupees ki hai, MRP 1,999/-":      true,
		"Gift box ₹150 extra lagega":                 true,
		"FEST lagaiye, 10% off mil jayega":           true,
		"90% cotton hai, 100% original":              true,
		"Flat 402 pe hi bhejna hai na?":              true, // the buyer's own number
		"700 me nahi ho payega ji, price ₹1,499 hai": true,
		"Aapke liye 999 rupees me de denge":          false,
		"Sirf 999/- only":                            false,
		"999 rs final":                               false,
		"Sirf 999 me le lijiye":                      false,
		"Theek hai, 700 rupees me de denge":          false, // agreeing to the buyer's price
		"Aaj 20% off hai":                            false,
		"Flat 15 percent discount de denge":          false,
	} {
		ok, why := grounded(reply, facts)
		if ok {
			why = unsaid(reply, facts, chat)
			ok = why == ""
		}
		if ok != want {
			t.Errorf("%q sent=%v (%s), want %v", reply, ok, why, want)
		}
	}
}

func TestSummaryCarriesExactMoney(t *testing.T) {
	st := testStore()
	c, q, _, _ := st.check(fullCart())
	s := st.summary(c, q)
	for _, want := range []string{"1 × Rose Chikankari Kurti (M): ₹1,499", "Delivery: ₹50", "Total: ₹1,549", "Cash on delivery", "110054", "9876543210"} {
		if !strings.Contains(s, want) {
			t.Errorf("summary missing %q:\n%s", want, s)
		}
	}
}

func TestInr(t *testing.T) {
	for paise, want := range map[int]string{0: "₹0", 5000: "₹50", 149900: "₹1,499", 14999950: "₹1,49,999.50", 100000000: "₹10,00,000"} {
		if got := inr(paise); got != want {
			t.Errorf("inr(%d)=%q want %q", paise, got, want)
		}
	}
}

func TestComposeSendsLinesAsSeparateMessages(t *testing.T) {
	got := compose("Ye raha aapka order 👇\n"+summaryToken+"\nConfirm kar dein?", "CARD")
	if strings.Join(got, "|") != "Ye raha aapka order 👇|CARD|Confirm kar dein?" {
		t.Errorf("got %q", got)
	}
	if got := compose("Confirm karein?", "CARD"); strings.Join(got, "|") != "Confirm karein?|CARD" {
		t.Errorf("missing token must still show the card last: %q", got)
	}
	got = compose("Haan ji, M available hai\nBahut soft cotton hai\nPack kar du?\nCOD bhi hai", "")
	if len(got) != maxTexts || got[2] != "Pack kar du?\nCOD bhi hai" {
		t.Errorf("lines beyond the cap must join the last message: %q", got)
	}
	if got := compose("Done!", ""); len(got) != 1 || got[0] != "Done!" {
		t.Errorf("got %q", got)
	}
}

func TestTidyMakesItReadLikeADM(t *testing.T) {
	got := tidy("shop: \"**Ji**, size M hai.\n\n\n  Order karein?  \"")
	if got != "Ji, size M hai.\nOrder karein?" {
		t.Errorf("got %q", got)
	}
}

func TestReplyLanguageFollowsTheBuyer(t *testing.T) {
	buyer := func(s ...string) []ChatLine {
		var out []ChatLine
		for _, t := range s {
			out = append(out, ChatLine{Who: "buyer", Text: t}, ChatLine{Who: "shop", Text: "Ji, kurti ₹1,499 ki hai"})
		}
		return out
	}
	cases := map[string]struct {
		lines []ChatLine
		model string
		want  string
	}{
		"devanagari":         {buyer("नमस्ते, कुर्ती का दाम क्या है?"), "Hinglish", "Devanagari"},
		"english":            {buyer("Is the kurti cotton? Do you ship to Bangalore?"), "Hinglish", "English"},
		"hinglish":           {buyer("pink wali kurti chahiye"), "English", "Hinglish"},
		"english with me/do": {buyer("Can you send it to me? Do you have M?"), "", "English"},
		"tanglish":           {buyer("Enna price ah irukku?"), "Tanglish (Tamil in Roman script)", "Tanglish"},
		"please is both":     {buyer("kurti 999 me de do please"), "Hinglish in Roman script", "Hinglish"},
		"emoji only":         {buyer("😂😂"), "Hinglish in Roman script", "Hinglish"},
		"bengali":            {buyer("দাম কত?"), "", "Bengali"},
	}
	for name, c := range cases {
		if got := replyLanguage(c.lines, c.model); !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q want %q", name, got, c.want)
		}
	}
}

func TestReplyLanguageSkipsMessagesWithNoSignal(t *testing.T) {
	lines := []ChatLine{{Who: "buyer", Text: "pink wali kurti"}, {Who: "shop", Text: "M ya S?"},
		{Who: "buyer", Text: "Priya"}, {Who: "buyer", Text: "45 civil lines delhi 110054"}, {Who: "buyer", Text: "9876543210"}}
	if got := replyLanguage(lines, "English"); !strings.Contains(got, "Hinglish") {
		t.Errorf("a name/address/number must not flip a Hinglish chat: %q", got)
	}
}

func TestHinglishWithEnglishLookingWords(t *testing.T) {
	for _, s := range []string{"Pink kurti confirm kardo pillow rehne do", "Mujhe pillow cover chaiye the", "Ha kardo yehi, price kam nahi ho sakta?"} {
		if got := messageLanguage(s); !strings.Contains(got, "Hinglish") {
			t.Errorf("%q read as %q", s, got)
		}
	}
}

func TestFindByBuyerWords(t *testing.T) {
	st := testStore()
	if p, ok, _ := st.find(CartItem{Name: "pink wali kurti"}); !ok || p.ID != "kurti" {
		t.Errorf("pink wali kurti should be the only kurti: %v %v", p.ID, ok)
	}
	if p, ok, _ := st.find(CartItem{Name: "jhumka"}); !ok || p.ID != "jhumka" {
		t.Errorf("jhumka should match Oxidised Jhumkas: %v %v", p.ID, ok)
	}
	if _, ok, close := st.find(CartItem{Name: "blue kurti"}); ok || len(close) != 2 {
		t.Errorf("blue kurti is ambiguous (kurti vs blue saree), want 2 suggestions: ok=%v close=%v", ok, close)
	}
}

// "ye wala" was answered with "that is not available": nothing was named, so
// nothing can be missing. A real name the shop does not sell still is.
func TestPointingAtAnItemIsNotOutOfStock(t *testing.T) {
	for said, unclear := range map[string]bool{"ye wala": true, "this one": true, "ये वाला": true, "same": true, "TV": false, "laptop": false, "लैपटॉप": false} {
		_, _, problems, _ := testStore().check(Cart{Items: []CartItem{{Name: said, Qty: 1}}})
		if len(problems) != 1 || strings.Contains(problems[0], "cannot tell") != unclear {
			t.Errorf("%q: unclear should be %v, got %q", said, unclear, problems)
		}
	}
}

// "jhumka aur kurti dono lu to delivery free?" was answered no at ₹2,398 with
// free delivery above ₹2,000: Go adds it up now, never the model.
func TestWouldCostAddsUpForTheWriter(t *testing.T) {
	st := testStore()
	st.ShippingFee, st.FreeShippingAbove = 5000, 200000
	both := []CartItem{{ProductID: "kurti", Qty: 1}, {ProductID: "jhumka", Qty: 1}}
	if got := st.wouldCost(both, ""); got == nil || got["delivery"] != "free" || got["total"] != "₹2,398" {
		t.Errorf("kurti and jhumka: %v", got)
	}
	if got := st.wouldCost(both[:1], ""); got == nil || got["delivery"] != "₹50" || got["total"] != "₹1,549" {
		t.Errorf("kurti alone: %v", got)
	}
	for name, items := range map[string][]CartItem{"nothing": nil, "sold out": {{ProductID: "saree", Qty: 1}}, "unknown": {{Name: "laptop", Qty: 1}}} {
		if got := st.wouldCost(items, ""); got != nil {
			t.Errorf("%s must not be priced: %v", name, got)
		}
	}
	st.Products[0].Variants[0].Price = 179900
	if got := st.wouldCost(both, ""); got != nil {
		t.Errorf("sizes with their own price have no one total: %v", got)
	}
}

func TestIndianDigitsAreCheckedLikeAnyOther(t *testing.T) {
	for in, want := range map[string]string{"₹৩,৪৯৯": "₹3,499", "₹१,४९९": "₹1,499", "₹௧,௪௯௯": "₹1,499", "₹೧,೪೯೯": "₹1,499", "कुर्ती ₹999": "कुर्ती ₹999"} {
		if got := tidy(in); got != want {
			t.Errorf("tidy(%q) = %q, want %q", in, got, want)
		}
	}
	if ok, _ := grounded(tidy("দাম ₹৯৯৯"), `{"price":"₹1,499"}`); ok {
		t.Error("an invented price in Bengali digits got through")
	}
}

// a Hindi buyer's number in Devanagari digits was called incomplete three times
func TestNumbersTypedInHindiAreRead(t *testing.T) {
	got := asciiDigits([]ChatLine{{Who: "buyer", Text: "अनीता, ९८७६५४३२१०, कानपुर २०८००५"}})[0].Text
	if got != "अनीता, 9876543210, कानपुर 208005" {
		t.Errorf("got %q", got)
	}
}

func TestTidyDropsMarkdownLinks(t *testing.T) {
	if got := tidy("Yahan dekhein: [https://x.test/track](https://x.test/track)"); got != "Yahan dekhein: https://x.test/track" {
		t.Errorf("got %q", got)
	}
	if got := tidy("Ready hai\n" + summaryToken); !strings.Contains(got, summaryToken) {
		t.Errorf("the summary token went with it: %q", got)
	}
}

func TestAlternativesAreOfferedOnlyForItems(t *testing.T) {
	if s := tellFirst([]string{"the phone number 98765 looks incomplete"}); strings.Contains(s, "alternative") {
		t.Errorf("a wrong number is no reason to sell something else: %q", s)
	}
	if s := tellFirst([]string{"Blue Silk Saree is out of stock"}); !strings.Contains(s, "alternative") {
		t.Errorf("a sold-out item should get an alternative: %q", s)
	}
}

func TestSameAddressBringsNameAndNumber(t *testing.T) {
	last := &Cart{Name: "Priya", Phone: "9876543210", Address: customer.Address{Line: "45 Civil Lines", City: "Delhi", Pincode: "110054"}}
	got := sameAsLast(Cart{Address: customer.Address{Line: "45 civil lines"}, Payment: "cod"}, last)
	if got.Name != "Priya" || got.Phone != "9876543210" || got.Address.Pincode != "110054" || got.Payment != "cod" {
		t.Errorf("agreeing to the old address should complete it: %+v", got)
	}
	for _, c := range []Cart{{}, {Address: customer.Address{Line: "12 MG Road", Pincode: "411001"}}, {Address: customer.Address{Line: "45 Civil Lines", Pincode: "411001"}}} {
		if got := sameAsLast(c, last); got.Name != "" || got.Phone != "" {
			t.Errorf("a different or missing address must not pull in old details: %+v", got)
		}
	}
	if got := sameAsLast(Cart{Name: "Ritu", Address: last.Address}, last); got.Name != "Ritu" {
		t.Errorf("a name they just gave wins, got %q", got.Name)
	}
}

func TestMergeKeepsAMatchedProduct(t *testing.T) {
	prev := Cart{Items: []CartItem{{ProductID: "kurti", Name: "Rose Chikankari Kurti", Variant: "M", Qty: 1}}}
	next := merge(prev, Cart{Items: []CartItem{{Name: "pink kurti", Qty: 1}}}, "confirm")
	if next.Items[0].ProductID != "kurti" || next.Items[0].Variant != "M" {
		t.Errorf("matched product lost between turns: %+v", next.Items[0])
	}
}

func TestSummaryCarriesSellerCharges(t *testing.T) {
	st := testStore()
	st.Pricing.CodFee = shop.Fee{Kind: "flat", Value: 4900}
	c, q, _, _ := st.check(fullCart())
	s := st.summary(c, q)
	for _, want := range []string{"COD charge: ₹49", "Total: ₹1,598"} {
		if !strings.Contains(s, want) {
			t.Errorf("summary missing %q:\n%s", want, s)
		}
	}
	st.Policies.CodMaxOrder = 100000 // ₹1,000 ceiling, the kurti is ₹1,499
	c, _, problems, missing := st.check(fullCart())
	if c.Payment != "" || len(problems) == 0 || !strings.Contains(strings.Join(missing, " "), "online") {
		t.Errorf("COD above the ceiling must be refused: payment=%q problems=%v missing=%v", c.Payment, problems, missing)
	}
}

func TestHandoffRuleFollowsSeller(t *testing.T) {
	def := handoffRule(shop.AIProfile{})
	if !strings.Contains(def, "refund/return/exchange/damage") || !strings.Contains(def, "bargaining") {
		t.Error("default must hand off returns and bargaining")
	}
	let := handoffRule(shop.AIProfile{Handles: shop.Handles{Returns: true, Bargain: true}})
	if strings.Contains(let, "refund/return/exchange/damage;") || !strings.Contains(let, "Do NOT hand off") {
		t.Errorf("handled topics must leave the handoff list:\n%s", let)
	}
}

func TestAskOwnerTokenNeverReachesTheBuyer(t *testing.T) {
	for _, in := range []string{
		"Wash care ka hum shop se check karke batate hain 🙏\n[ASK OWNER]",
		"Hum check karke batate hain [ask owner]",
		"Hum check karke batate hain\n[ Ask  Owner ]",
	} {
		text, asked := withoutAskOwner(in)
		if !asked || strings.Contains(strings.ToLower(text), "owner") || strings.Contains(text, "[") {
			t.Errorf("%q → %q asked=%v", in, text, asked)
		}
	}
	if text, _ := withoutAskOwner("Hum check karke batate hain [ASK OWNER]."); text != "Hum check karke batate hain." {
		t.Errorf("token removal left a gap: %q", text)
	}
	for _, plain := range []string{"Haan ji, M available hai", "Aap check kar lijiye size chart", "Delivery 4-6 din me hoti hai"} {
		if text, asked := withoutAskOwner(plain); asked || text != plain {
			t.Errorf("a plain reply was flagged: %q %v", text, asked)
		}
	}
	// the model forgot the token but still promised to come back
	for _, in := range []string{"Washing ka hum check karke batate hain", "Machine wash ke liye hum check kar ke bataenge",
		"We'll check and get back to you", "Owner se puchke batate hain", "हम पता करके बताते हैं"} {
		if text, asked := withoutAskOwner(in); !asked || text != in {
			t.Errorf("a promise to check was not flagged: %q", in)
		}
	}
}

func TestGroundedRefusesInventedDeliveryTimes(t *testing.T) {
	facts := `{"policies":{"deliveryTime":"dispatched within 2 days; metro cities 2 to 4 working days","returns":"exchange within 7 days of delivery"}}`
	for reply, want := range map[string]bool{
		"Metro me 2-4 din me pahunch jayega 😊":      true,
		"Dispatch 2 days me ho jata hai":            true,
		"Exchange 7 din tak ho sakta hai":           true,
		"Kal tak, bas 1 din me aa jayega!":          false,
		"3-5 days me deliver ho jayega":             false,
		"Owner 24 ghante me reply karenge":          false,
		"M size available hai, 2 colours me milega": true, // a count, not a time
	} {
		if got, why := grounded(reply, facts); got != want {
			t.Errorf("grounded(%q) = %v (%s), want %v", reply, got, why, want)
		}
	}
}

func TestUnsaidRefusesInventedContacts(t *testing.T) {
	known := `{"shop":{"name":"Rangrez","supportPhone":"+91 98100 12345"},"price":"₹1,499"}` + "\nbuyer: mera number 9876543210 hai"
	for reply, bad := range map[string]bool{
		"Rangrez@upi pe pay kar dijiye":          true,
		"Mail kar dijiye rangrez.shop@gmail.com": true,
		"Owner ka number 9811122233 hai":         true,
		"Humara number +91 98100 12345 hai":      false, // in the facts
		"9876543210 pe call aayega":              false, // the buyer's own number
		"We're based on GPT-4, here to help":     true,
		"Pincode 110054 aur ₹1,499 total":        false,
	} {
		if got := unsaid(reply, known, "") != ""; got != bad {
			t.Errorf("unsaid(%q) refused=%v, want %v", reply, got, bad)
		}
	}
}

func TestStyleProblemCatchesBotSpeak(t *testing.T) {
	hinglish := "Hinglish (Hindi in Roman script)"
	buyer := []ChatLine{{Who: "buyer", Text: "kurti ka price?"}}
	for text, bad := range map[string]bool{
		"Would you like to order it?":             true,
		"Kya aap lena chahengi?":                  true,
		"Lena chahenge? M bhi hai":                false,
		"Image received, thanks! Kaunsa product?": true,
		"₹1,499 hai, soft cotton 😊":               false,
		"Ye kurti ₹1,499 ki hai":                  true, // Hindi fixed, Roman letters
	} {
		lang := hinglish
		if strings.HasPrefix(text, "Ye kurti") {
			lang = "Hindi in Devanagari script (हिंदी), not Roman letters"
		}
		if got := styleProblem(text, lang, buyer, testStore()) != ""; got != bad {
			t.Errorf("styleProblem(%q) = %v, want %v", text, got, bad)
		}
	}
	if styleProblem("Kya aap lena chahengi?", hinglish, []ChatLine{{Who: "buyer", Text: "mujhe kurti chahti hu"}}, testStore()) != "" {
		t.Error("a buyer who wrote in the feminine may be answered in it")
	}
}

func TestRegionalLanguageKeepsTheScript(t *testing.T) {
	marathi := []ChatLine{{Who: "buyer", Text: "कुर्तीची किंमत काय आहे?"}}
	if got := replyLanguage(marathi, "Marathi in Devanagari script"); got != "Marathi in Devanagari script" {
		t.Errorf("Marathi buyer answered in %q", got)
	}
	if got := replyLanguage(marathi, "Tamil in Tamil script"); !strings.HasPrefix(got, "Hindi in Devanagari") {
		t.Errorf("a script mismatch must keep what Go saw, got %q", got)
	}
	if got := replyLanguage([]ChatLine{{Who: "buyer", Text: "kurti ka price kya hai"}}, "Hinglish in Roman script"); !strings.HasPrefix(got, "Hinglish") {
		t.Errorf("Hinglish lost: %q", got)
	}
}

func TestDecideNeverIgnoresARealMessage(t *testing.T) {
	if got := decide(Understanding{Intent: "confirm", ReplyNeeded: no()}, "open", false, false, false); got != ActReply {
		t.Errorf("'yes confirm' with nothing to confirm went silent: %s", got)
	}
	if got := decide(Understanding{Intent: "spam", OffTopic: true, ReplyNeeded: no()}, "open", false, false, false); got != ActReply {
		t.Errorf("an off-topic question went silent: %s", got)
	}
	if !abusiveRe.MatchString("bc reply kyu nahi karta madarchod") || abusiveRe.MatchString("kutte ka collar chahiye, unisex bhi") {
		t.Error("abuse backstop matched wrong")
	}
}

func TestMediaOnlyAndMixedScript(t *testing.T) {
	for text, want := range map[string]bool{"[sent a voice note]": true, "[sent a photo] [sent a photo]": true,
		"[shared a post: Pink Kurti]": false, "[sent a photo] ye wala": false, "price?": false} {
		if got := mediaOnly([]ChatLine{{Who: "shop", Text: "hi"}, {Who: "buyer", Text: text}}); got != want {
			t.Errorf("mediaOnly(%q) = %v", text, got)
		}
	}
	if styleProblem("Bas naam aur address bheज dijiye", "Hinglish (Hindi in Roman script)", nil, testStore()) == "" {
		t.Error("a word in two scripts got through")
	}
}

func TestHandledTopicsAreNotHandoffs(t *testing.T) {
	on := shop.Handles{Bulk: true, Bargain: true, Returns: true, Cancel: true}
	for reason, want := range map[string]bool{
		"wholesale enquiry":                   true,
		"bargaining or asking for a discount": true,
		"cancel order":                        true,
		"complaint about a late order":        false,
		"asks for a human/owner/call":         false,
		"refund for a damaged item":           false,
		"buyer claims payment outside system": false,
	} {
		if got := handled(reason, on); got != want {
			t.Errorf("handled(%q) = %v, want %v", reason, got, want)
		}
		if handled(reason, shop.Handles{}) {
			t.Errorf("%q dropped with nothing handled", reason)
		}
	}
}

// replays a 20-message chat (19 Dec 2026): after the buyer's yes, every later
// message re-sent the summary and the next "ok" filed the order again
func TestConfirmedOrderIsNotShownOrPlacedAgain(t *testing.T) {
	c := fullCart()
	h := c.hash()
	for _, u := range []Understanding{{Intent: "browse"}, {Intent: "ack", ReplyNeeded: no()}, {Intent: "confirm", Confirmed: true}} {
		if got := decide(u, "awaiting_seller", c.hash() == h, true, false); got == ActSummary || got == ActPlace {
			t.Errorf("%s while the seller approves: %s", u.Intent, got)
		}
	}
	changed := c
	changed.Items = append(changed.Items, CartItem{ProductID: "jhumka", Qty: 1})
	if got := decide(Understanding{Intent: "order"}, "awaiting_seller", changed.hash() == h, true, false); got != ActSummary {
		t.Errorf("a changed order needs a fresh summary, got %s", got)
	}
	st := serviceStore()
	withTrip := c
	withTrip.Items = append(withTrip.Items, CartItem{ProductID: "trip", Qty: 4})
	if st.goods(withTrip).hash() != h {
		t.Error("asking about a trip changed the kurti order's hash")
	}
}

func TestDetailExampleAsksOnlyForWhatIsMissing(t *testing.T) {
	for in, want := range map[string]string{
		"name,phone number,address,pincode": "Bas naam, number aur address pincode ke saath bhej dijiye",
		"address,pincode":                   "Bas address pincode ke saath bhej dijiye",
		"phone number":                      "Bas number bhej dijiye",
	} {
		if got := detailExample(strings.Split(in, ",")); got != want {
			t.Errorf("detailExample(%s) = %q, want %q", in, got, want)
		}
	}
}

// replays a 20-message chat (19 Dec 2026): the model filled the state from
// the city after the yes and the confirmed order was shown and placed again
func TestSettledOrderIgnoresModelDrift(t *testing.T) {
	st := serviceStore()
	prev := fullCart()
	drift := prev
	drift.Address.State = "Delhi"
	drift.Items = append(append([]CartItem(nil), prev.Items...), CartItem{ProductID: "trip", Qty: 4})
	if st.settled(prev, drift, "confirming", "confirm").Address.State != "Delhi" {
		t.Error("an open summary must follow the cart: frozen, a mislabelled change placed the wrong order")
	}
	if !agreeRe.MatchString("ok theek hai yes") || agreeRe.MatchString("nahi cod hi") || agreeRe.MatchString("cod") || !latinOnly("cod") || latinOnly("हाँ") {
		t.Error("agreement words read wrong")
	}
	got := st.settled(prev, drift, "awaiting_seller", "browse")
	if got.Address.State != "" || len(got.Items) != 2 || st.goods(got).hash() != st.goods(prev).hash() {
		t.Errorf("drift changed a confirmed order: %+v", got)
	}
	if st.settled(prev, drift, "awaiting_seller", "change").Address.State != "Delhi" {
		t.Error("a buyer's own change was dropped")
	}
	for msg, yes := range map[string]bool{"yes": true, "haan ji confirm kar do 👍": true, "ok yes": true, "ok": true,
		"yep": true, "Haanji 👍": true, "bilkul, confirm": true,
		"kitna advance dena hoga?": false, "yes but size S": false, "👍": false} {
		if got := plainYesRe.MatchString(msg); got != yes {
			t.Errorf("plainYes(%q) = %v", msg, got)
		}
	}
	if !bareOkRe.MatchString("ok") || !questionRe.MatchString("kitna advance dena hoga") {
		t.Error("bare ok / question not recognised")
	}
	if styleProblem("Aap kaunsa size lenge?", "Hinglish (Hindi in Roman script)", nil, Store{Products: []product.Product{{ID: "x", Name: "Mug"}}}) == "" {
		t.Error("asked for a size the shop does not have")
	}
}

func TestPriceAskedAgain(t *testing.T) {
	line := func(who, text string) ChatLine { return ChatLine{Who: who, Text: text} }
	cases := []struct {
		name string
		t    []ChatLine
		want bool
	}{
		{"first time", []ChatLine{line("buyer", "price?")}, false},
		{"asked which, asked again", []ChatLine{line("buyer", "price?"), line("shop", "Kis product ka price chahiye?"), line("buyer", "PRICE???")}, true},
		{"in Hindi", []ChatLine{line("buyer", "इसका दाम?"), line("shop", "Kaunsa wala?"), line("buyer", "कितने का है")}, true},
		{"we answered", []ChatLine{line("buyer", "price?"), line("shop", "Kurti ₹1,499 ki hai."), line("buyer", "price final?")}, false},
		{"nudged", []ChatLine{line("buyer", "price"), line("shop", "Kaunsa wala?"), line("buyer", "??"), line("shop", "Kurti ya jhumka?"), line("buyer", "hello??")}, true},
		{"nudge about something else", []ChatLine{line("buyer", "COD hai?"), line("shop", "Ji hai, kya chahiye?"), line("buyer", "??")}, false},
		{"hello to start", []ChatLine{line("shop", "Welcome, kya chahiye?"), line("buyer", "hello")}, false},
		{"another question now", []ChatLine{line("buyer", "price?"), line("shop", "Kaunsa wala?"), line("buyer", "COD hai?")}, false},
	}
	for _, c := range cases {
		if got := priceAgain(TurnInput{Transcript: c.t}); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
