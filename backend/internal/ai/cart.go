package ai

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"carthedge/internal/customer"
	"carthedge/internal/enquiry"
	"carthedge/internal/httpx"
	"carthedge/internal/notify"
	"carthedge/internal/product"
	"carthedge/internal/shop"
)

// Cart is the order a buyer is building in a chat. It lives on the
// conversation between turns; the model proposes changes, Go checks them.
type Cart struct {
	Items   []CartItem       `json:"items"`
	Name    string           `json:"name"`
	Phone   string           `json:"phone"`
	Address customer.Address `json:"address"`
	Payment string           `json:"payment"` // cod | prepaid | ""
	// Answers are the details a service asks for, in the buyer's words. Sent
	// pins the enquiry already handed to the owner (enquiry.Lead.Hash), so it
	// is handed over once and again only when it changes. Both live on the
	// cart so every cart reset (a placed order, a new chat session) clears
	// them, and both are omitted when empty: a product chat's stored cart and
	// its summary hash are byte-for-byte what they were before services.
	Answers []enquiry.Answer `json:"answers,omitempty"`
	Sent    string           `json:"sent,omitempty"`
}

type CartItem struct {
	ProductID string `json:"productId"`
	Name      string `json:"name"`
	Variant   string `json:"variant"`
	Qty       int    `json:"qty"`
}

// Store is everything about the seller a chat turn may rely on.
type Store struct {
	ID                string
	Name              string
	Code              string
	Sells             string // products | services | both ("" = products): wording only
	City              string
	Notes             string
	BaseURL           string
	ShippingFee       int
	FreeShippingAbove int
	CodEnabled        bool
	CodTokenAmount    int
	OnlinePay         bool
	Products          []product.Product // active products, in stock or not
	// what the seller configured: policies and FAQs the assistant quotes,
	// how it talks and when it hands off, and the checkout charges
	Policies shop.Policies
	Profile  shop.AIProfile
	Pricing  shop.Pricing
	Offers   []string // public coupon codes in words, shared only when the seller allows it
}

// checkout is the store's pricing as order creation sees it.
func (st Store) checkout() shop.Checkout {
	return shop.Checkout{ShippingFee: st.ShippingFee, FreeShippingAbove: st.FreeShippingAbove, Pricing: st.Pricing}
}

func (st Store) storeLink() string { return st.BaseURL + "/s/" + st.Code }

func (st Store) productLink(id string) string { return st.BaseURL + "/s/" + st.Code + "/p/" + id }

// QuoteLine is one checked, priced cart line.
type QuoteLine struct {
	ProductID string
	VariantID string
	Name      string
	Variant   string
	Qty       int
	Price     int // paise, per unit
}

type Quote struct {
	Lines           []QuoteLine
	Subtotal        int
	Shipping        int
	CodFee          int
	PrepaidDiscount int
	Total           int
}

const maxQty = 20

// check validates a proposed cart against the live catalog. Items the shop
// cannot sell are dropped and explained in problems; what an order still needs
// is listed in missing. Prices come from the catalog only.
func (st Store) check(c Cart) (Cart, Quote, []string, []string) {
	var problems, missing []string
	var q Quote
	var kept []CartItem
	services := 0
	for _, it := range c.Items {
		p, ok, close := st.find(it)
		if !ok {
			switch {
			case it.ProductID != "":
				// they picked it and the seller has since removed it
				gone := cmp.Or(it.Name, "the item they picked") + " is no longer available"
				if len(close) > 0 {
					gone += " (closest the shop has now: " + strings.Join(close, ", ") + ")"
				}
				problems = append(problems, gone)
			case len(close) > 0:
				problems = append(problems, fmt.Sprintf("not sure which product %q means — closest: %s. Ask which one they want",
					it.Name, strings.Join(close, ", ")))
			case it.Name != "" && onlyPoints(it.Name):
				// "ye wala", "this one": we cannot tell, which is not "we don't have it"
				problems = append(problems, fmt.Sprintf("we cannot tell which product they mean by %q; ask for its name or colour, and do not say it is unavailable", it.Name))
			case it.Name != "":
				problems = append(problems, it.Name+" is not available at this shop now")
			}
			continue
		}
		if !p.InStock {
			if p.IsService() {
				problems = append(problems, p.Name+" is not being offered right now")
			} else {
				problems = append(problems, p.Name+" is out of stock")
			}
			continue
		}
		if it.ProductID == "" && !describes(p, it.Name) {
			// a guess is said out loud: the buyer may mean something the shop
			// no longer has, not its nearest neighbour
			problems = append(problems, fmt.Sprintf("the closest match to %q is %s; name it, in case it is not the one they mean", it.Name, p.Name))
		}
		it.ProductID, it.Name = p.ID, p.Name
		if it.Qty < 1 {
			it.Qty = 1
		}
		if it.Qty > maxQty {
			problems = append(problems, fmt.Sprintf("%d × %s is more than we take in a chat order", it.Qty, p.Name))
			it.Qty = maxQty
		}
		line := QuoteLine{ProductID: p.ID, Name: p.Name, Qty: it.Qty, Price: p.Price}
		if len(p.Variants) > 0 {
			ch := p.Choose(it.Variant)
			v := ch.Variant
			ask := fmt.Sprintf("which option of %s (%s)", p.Name, p.ChoiceText(nil))
			switch {
			case it.Variant == "":
				missing = append(missing, ask)
			case len(ch.Open) > 0 && len(ch.Open) < len(p.Options):
				// part of it is settled ("pink"): ask only for what is still open
				// and keep their words, so the next message completes the choice
				missing = append(missing, fmt.Sprintf("which option of %s (%s)", p.Name, p.ChoiceText(ch.Open)))
			case !ch.Found:
				problems = append(problems, fmt.Sprintf("%s has no option %q (available: %s)", p.Name, it.Variant, p.ChoiceText(nil)))
				it.Variant = ""
				missing = append(missing, ask)
			case !v.Stocked():
				problems = append(problems, fmt.Sprintf("%s in %s is out of stock (available: %s)", p.Name, v.Name, p.ChoiceText(nil)))
				it.Variant = ""
				missing = append(missing, ask)
			default:
				it.Variant, line.VariantID, line.Variant = v.Name, v.ID, v.Name
				if v.Price > 0 {
					line.Price = v.Price
				}
				if n := v.Qty(); n >= 0 && it.Qty > n {
					problems = append(problems, fmt.Sprintf("only %d of %s (%s) left", n, p.Name, v.Name))
					it.Qty = n
				}
			}
		} else if !p.IsService() && p.StockQty >= 0 && it.Qty > p.StockQty {
			problems = append(problems, fmt.Sprintf("only %d of %s left", p.StockQty, p.Name))
			it.Qty = p.StockQty
		}
		if it.Qty < 1 {
			continue
		}
		line.Qty = it.Qty
		kept = append(kept, it)
		if p.IsService() {
			// an enquiry, not a bill: a service is never priced into the quote,
			// so it can never reach an order summary or an order (see enquire)
			services++
			continue
		}
		if line.VariantID != "" || len(p.Variants) == 0 {
			q.Lines = append(q.Lines, line)
			q.Subtotal += line.Price * line.Qty
		}
	}
	c.Items = kept
	c.Answers = st.answersFor(c)
	if len(c.Items) == 0 {
		missing = append([]string{"what they would like to order"}, missing...)
	}
	// a chat about services alone ends in an enquiry: nothing is delivered, so
	// there is no address, pincode or payment to ask for (enquire asks for
	// what the business wants instead)
	ships := services == 0 || services < len(kept)
	// the seller's COD ceiling is checked on the COD total, charge included
	codAllowed := st.Policies.CodMaxOrder == 0 || q.Subtotal == 0 ||
		st.checkout().Totals(q.Subtotal, 0, "cod").Total <= st.Policies.CodMaxOrder

	if c.Phone != "" {
		if p, ok := httpx.NormalizePhone(c.Phone); ok {
			c.Phone = p
		} else {
			problems = append(problems, "the phone number "+c.Phone+" looks incomplete")
			c.Phone = ""
		}
	}
	if c.Address.Pincode != "" && !httpx.ValidPincode(c.Address.Pincode) {
		problems = append(problems, "the pincode "+c.Address.Pincode+" looks wrong")
		c.Address.Pincode = ""
	}
	switch {
	case !ships:
		c.Payment = ""
	case c.Payment == "cod" && !st.CodEnabled:
		problems = append(problems, "cash on delivery is not available at this shop")
		c.Payment = ""
	case c.Payment == "cod" && !codAllowed:
		problems = append(problems, "cash on delivery is available on orders up to "+inr(st.Policies.CodMaxOrder)+"; this order needs online payment")
		c.Payment = ""
	case c.Payment == "prepaid" && !st.OnlinePay:
		problems = append(problems, "online payment is not available at this shop")
		c.Payment = ""
	case c.Payment != "cod" && c.Payment != "prepaid":
		c.Payment = ""
	}

	// plain words on purpose: the writer echoes these, and form language
	// ("10-digit mobile number") is exactly what makes a chat feel automated
	// nothing in the cart, nothing to deliver: "it is gone, and what is your
	// address?" is what listing these beside an empty cart produced
	if ships && len(kept) > 0 {
		if c.Name == "" {
			missing = append(missing, "name")
		}
		if c.Phone == "" {
			missing = append(missing, "phone number")
		}
		if c.Address.Line == "" {
			missing = append(missing, "address")
		}
		if c.Address.Pincode == "" {
			missing = append(missing, "pincode")
		}
		if c.Payment == "" {
			missing = append(missing, "payment: "+st.payOptions(codAllowed))
		}
	}

	if q.Subtotal > 0 {
		// the same maths order creation runs, so the card matches the bill
		t := st.checkout().Totals(q.Subtotal, 0, c.Payment)
		q.Shipping, q.CodFee, q.PrepaidDiscount, q.Total = t.Shipping, t.CodFee, t.PrepaidDiscount, t.Total
	}
	return c, q, problems, missing
}

// wouldCost prices what a buyer asks about before picking it ("dono lu to
// delivery free?"). Adding up is never left to the writer: its right total was
// refused as an amount nobody gave it, and the rewrite said the opposite. nil
// when there is no one exact answer: a service, something sold out, or an
// option with its own price still to choose.
func (st Store) wouldCost(items []CartItem, payment string) map[string]any {
	items = slices.Clone(items)
	for i, it := range items {
		p, ok, _ := st.find(it)
		if !ok || p.IsService() {
			return nil
		}
		if it.Variant == "" {
			items[i].Variant = onePrice(p)
		}
	}
	_, q, problems, _ := st.check(Cart{Items: items, Payment: payment})
	if len(items) == 0 || len(problems) > 0 || len(q.Lines) != len(items) {
		return nil
	}
	var names []string
	for _, l := range q.Lines {
		names = append(names, fmt.Sprintf("%d × %s", l.Qty, l.Name))
	}
	delivery := "free"
	if q.Shipping > 0 {
		delivery = inr(q.Shipping)
	}
	return map[string]any{"items": strings.Join(names, " + "), "subtotal": inr(q.Subtotal), "delivery": delivery, "total": inr(q.Total)}
}

// onePrice is an option in stock that stands for all of them because they cost
// the same, or "".
func onePrice(p product.Product) string {
	name, price := "", -1
	for _, v := range p.Variants {
		if !v.Stocked() {
			continue
		}
		if name == "" {
			name, price = v.Name, v.Price
		} else if v.Price != price {
			return ""
		}
	}
	return name
}

func (st Store) payOptions(codAllowed bool) string {
	var opts []string
	if st.CodEnabled && codAllowed {
		opts = append(opts, "cash on delivery")
	}
	if st.OnlinePay {
		opts = append(opts, "online (UPI or card)")
	}
	if len(opts) == 0 {
		return "the shop will confirm payment"
	}
	return strings.Join(opts, " or ")
}

// describes reports whether every meaningful word the buyer used is in the
// product: "chikankari kurti" is, "pink kurti" may be another one.
func describes(p product.Product, said string) bool {
	text := strings.ToLower(p.Name + " " + p.Category + " " + p.Description)
	for _, w := range keywords(said) {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}

// find resolves an item: by catalog id, by exact name, then by the buyer's own
// words ("pink wali kurti") when one product fits clearly. An item that had an
// id and lost it was removed by the seller: its lookalikes are only offered,
// never put in its place. When it cannot
// decide, close names the nearest products so the reply can offer them —
// "which one do you mean?" sells; "we don't have that" loses the buyer.
func (st Store) find(it CartItem) (p product.Product, ok bool, close []string) {
	for _, p := range st.Products {
		if it.ProductID != "" && p.ID == it.ProductID {
			return p, true, nil
		}
	}
	for _, p := range st.Products {
		if it.Name != "" && strings.EqualFold(strings.TrimSpace(p.Name), strings.TrimSpace(it.Name)) {
			return p, true, nil
		}
	}
	words := keywords(it.Name)
	if len(words) == 0 {
		return product.Product{}, false, nil
	}
	best, hits := 0, []product.Product{}
	for _, p := range st.Products {
		text := strings.ToLower(p.Name + " " + p.Category + " " + p.Description)
		score := 0
		for _, w := range words {
			if strings.Contains(text, w) {
				score++
			}
		}
		switch {
		case score > best:
			best, hits = score, []product.Product{p}
		case score == best && score > 0:
			hits = append(hits, p)
		}
	}
	if best == 0 {
		return product.Product{}, false, nil
	}
	if len(hits) == 1 && it.ProductID == "" {
		return hits[0], true, nil
	}
	seen := map[string]bool{}
	for _, h := range hits {
		if !seen[h.Name] && len(close) < 3 {
			seen[h.Name] = true
			close = append(close, h.Name)
		}
	}
	return product.Product{}, false, close
}

// fillers carry no product meaning in how buyers describe what they want.
var fillers = map[string]bool{"wali": true, "wala": true, "wale": true, "chahiye": true, "chaiye": true, "the": true,
	"and": true, "for": true, "size": true, "want": true, "need": true, "please": true, "plz": true, "mujhe": true,
	"yeh": true, "woh": true, "vali": true, "vala": true, "one": true, "this": true, "that": true, "same": true, "wahi": true, "yahi": true,
	"वाला": true, "वाली": true, "वाले": true, "चाहिए": true, "मुझे": true, "यही": true, "वही": true}

// pointers are the words too short for keywords to see that name no product.
var pointers = map[string]bool{"ye": true, "wo": true, "it": true, "a": true, "ek": true, "ये": true, "यह": true, "वो": true, "वह": true, "एक": true}

// onlyPoints reports a description that names nothing ("ye wala", "this one"),
// unlike a short product name the shop may simply not have ("TV").
func onlyPoints(s string) bool {
	for _, w := range strings.Fields(strings.ToLower(s)) {
		if w = strings.Trim(w, ".,!?"); w != "" && !fillers[w] && !pointers[w] {
			return false
		}
	}
	return true
}

// keywords are the meaningful words of a product description, lowercased.
func keywords(s string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		// vowel signs are marks, not letters: without them "कुर्ती" is no word at all
		return !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsDigit(r)
	}) {
		if len([]rune(w)) >= 3 && !fillers[w] {
			out = append(out, w)
		}
	}
	return out
}

// sameThing reports whether two descriptions share a meaningful word.
func sameThing(a, b string) bool {
	for _, x := range keywords(a) {
		for _, y := range keywords(b) {
			if x == y || strings.HasPrefix(x, y) || strings.HasPrefix(y, x) {
				return true
			}
		}
	}
	return false
}

// goods is the cart without its services: what an order summary is about. A
// trip asked about after the kurti was confirmed must not re-open the kurti.
func (st Store) goods(c Cart) Cart {
	if !st.HasServices() {
		return c
	}
	var keep []CartItem
	for _, it := range c.Items {
		if p, ok := st.product(it.ProductID); !ok || !p.IsService() {
			keep = append(keep, it)
		}
	}
	c.Items = keep
	return c
}

// pin is what a "yes" agrees to: the cart and the card the buyer read, word
// for word. Whatever the seller changes meanwhile (a price, stock, a name, the
// delivery charge) changes the card, so a stale yes gets the new one instead
// of an order they never saw.
func (st Store) pin(c Cart, q Quote) string {
	c = st.goods(c)
	sum := sha256.Sum256([]byte(c.hash() + st.summary(c, q)))
	return hex.EncodeToString(sum[:8])
}

// cardChanges is the priced lines of a new summary that the last one in the
// chat did not have, "" when there is no earlier one to compare.
func cardChanges(lines []ChatLine, card string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i].Who == "buyer" || !strings.Contains(lines[i].Text, summaryTitle) {
			continue
		}
		var diff []string
		for _, l := range strings.Split(card, "\n") {
			if (amountRe.MatchString(l) || l == "Delivery: free") && !strings.Contains(lines[i].Text, l) {
				diff = append(diff, l)
			}
		}
		return strings.Join(diff, "; ")
	}
	return ""
}

const summaryTitle = "🧾 Order summary"

// hash is the cart's own part of the pin. It
// is about the order: the enquiry kept beside it has its own pin (Sent).
func (c Cart) hash() string {
	c.Answers, c.Sent = nil, ""
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// summary is the order card the buyer confirms. Rendered in Go, never by the
// model: it carries the money.
func (st Store) summary(c Cart, q Quote) string {
	var b strings.Builder
	b.WriteString(summaryTitle + "\n")
	for _, l := range q.Lines {
		name := l.Name
		if l.Variant != "" {
			name += " (" + l.Variant + ")"
		}
		fmt.Fprintf(&b, "%d × %s: %s\n", l.Qty, name, inr(l.Price*l.Qty))
	}
	if q.Shipping > 0 {
		fmt.Fprintf(&b, "Delivery: %s\n", inr(q.Shipping))
	} else {
		b.WriteString("Delivery: free\n")
	}
	if q.CodFee > 0 {
		fmt.Fprintf(&b, "COD charge: %s\n", inr(q.CodFee))
	}
	if q.PrepaidDiscount > 0 {
		fmt.Fprintf(&b, "Online payment discount: -%s\n", inr(q.PrepaidDiscount))
	}
	fmt.Fprintf(&b, "Total: %s\n", inr(q.Total))
	pay := "Cash on delivery"
	if c.Payment == "prepaid" {
		pay = "Online (payment link after confirming)"
	}
	fmt.Fprintf(&b, "Payment: %s\n", pay)
	addr := strings.TrimSpace(strings.Join(nonEmpty(c.Address.Line, c.Address.City, c.Address.State), ", ") + " " + c.Address.Pincode)
	fmt.Fprintf(&b, "Deliver to: %s, %s · %s", c.Name, addr, c.Phone)
	return b.String()
}

func nonEmpty(parts ...string) []string {
	var out []string
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// inr is the one money format buyers see.
var inr = notify.Rupees

// amountRe reads a price the ways sellers and models write one: "₹999",
// "Rs. 999", "999 rupees", "999/-".
var amountRe = regexp.MustCompile(`(?i)(?:₹|rs\.?|inr)\s?([0-9][0-9,]*(?:\.[0-9]{1,2})?)|([0-9][0-9,]*(?:\.[0-9]{1,2})?)\s?(?:/-|rs\b|rup[a-z]+|रुप)`)

// amounts finds every rupee amount written in a text, as paise.
func amounts(text string) []int {
	var out []int
	for _, m := range amountRe.FindAllStringSubmatch(text, -1) {
		f, err := strconv.ParseFloat(strings.ReplaceAll(m[1]+m[2], ",", ""), 64)
		if err == nil {
			out = append(out, int(f*100+0.5))
		}
	}
	return out
}

var urlRe = regexp.MustCompile(`https?://[^\s)\]>"']+`)

// percentRe is a discount or a share: "10% off", "15 percent".
var percentRe = regexp.MustCompile(`(?i)(\d{1,3})\s?(?:%|percent|प्रतिशत)`)

// grounded reports whether every amount, percentage, time and link in reply
// appears in facts.
// It is the backstop behind the prompt: a model that invents a price or a
// link does not get to send it.
func grounded(reply, facts string) (bool, string) {
	allowed := map[int]bool{}
	for _, a := range amounts(facts) {
		allowed[a] = true
	}
	for _, a := range amounts(reply) {
		if !allowed[a] {
			return false, "the amount " + inr(a) + " is not in the facts"
		}
	}
	shares := map[string]bool{"100": true} // "100% original" is only a way of speaking
	for _, m := range percentRe.FindAllStringSubmatch(facts, -1) {
		shares[m[1]] = true
	}
	for _, m := range percentRe.FindAllStringSubmatch(reply, -1) {
		if !shares[m[1]] {
			return false, "\"" + m[0] + "\" is not in the facts"
		}
	}
	for _, u := range urlRe.FindAllString(reply, -1) {
		u = strings.TrimRight(u, ".,!?;:")
		if !strings.Contains(facts, u) {
			return false, "the link " + u + " is not in the facts"
		}
	}
	// "2-3 din me aa jayega" is a promise like a price is: the facts must make it
	known := map[string]bool{}
	for _, m := range factTimeRe.FindAllStringSubmatch(facts, -1) {
		known[m[1]], known[m[2]] = true, m[2] != ""
	}
	for _, m := range timeRe.FindAllStringSubmatch(reply, -1) {
		if !known[m[1]] || (m[2] != "" && !known[m[2]]) {
			return false, "the time \"" + strings.TrimSpace(m[0]) + "\" is not in the facts"
		}
	}
	return true, ""
}

// unsaid names a number, UPI id, email or AI vendor in reply that is in
// neither the facts nor the chat, or "". A made-up UPI id is how a buyer pays
// a stranger; a model naming itself breaks the shop's voice.
func unsaid(reply, facts, chat string) string {
	known := facts + "\n" + chat
	for _, m := range handleRe.FindAllString(reply, -1) {
		if !strings.Contains(strings.ToLower(known), strings.ToLower(m)) {
			return "the UPI id or email " + m + " is not in the facts"
		}
	}
	seen := map[string]bool{}
	for _, m := range numberRe.FindAllString(known, -1) {
		if d := lastDigits(m); d != "" {
			seen[d] = true
		}
	}
	for _, m := range numberRe.FindAllString(reply, -1) {
		if d := lastDigits(m); d != "" && !seen[d] {
			return "the number " + m + " is not in the facts"
		}
	}
	// "sirf 999 me" is a price without its ₹
	for _, n := range digitsRe.FindAllString(strings.ReplaceAll(known, ",", ""), -1) {
		seen[n] = true
	}
	for _, m := range plainRe.FindAllString(strings.ReplaceAll(reply, ",", ""), -1) {
		if m != "100" && !seen[m] {
			return "the number " + m + " is not in the facts"
		}
	}
	// a buyer asking "are you chatgpt?" does not make the answer "not ChatGPT"
	for _, m := range vendorRe.FindAllString(reply, -1) {
		if !strings.Contains(strings.ToLower(facts), strings.ToLower(m)) {
			return "it names " + m + "; never say what software you run on"
		}
	}
	return ""
}

var (
	handleRe = regexp.MustCompile(`[\w.\-]{2,}@[A-Za-z][\w.\-]+`)
	numberRe = regexp.MustCompile(`\+?\d[\d \-]{8,}\d`)
	digitsRe = regexp.MustCompile(`\d+`)
	plainRe  = regexp.MustCompile(`\b\d{3,5}\b`)
	vendorRe = regexp.MustCompile(`(?i)\b(chat\s?gpt|gpt[\w.\-]*|openai|gemini|anthropic|claude|llama|mistral|large language model|llm)\b`)
)

// lastDigits is a phone-length number's last ten digits, or "".
func lastDigits(s string) string {
	var d []rune
	for _, r := range s {
		if r >= '0' && r <= '9' {
			d = append(d, r)
		}
	}
	if len(d) < 10 {
		return ""
	}
	return string(d[len(d)-10:])
}

// timeRe is a number of days or hours in a reply ("2-3 din", "5 days",
// "24 ghante"); factTimeRe is the looser form a seller types in a policy
// ("2 to 4 working days").
var (
	timeUnit   = `(?:din|days?|hours?|hrs?|ghante|minutes?|mins?|मिनट|दिन|घंटे)`
	timeRe     = regexp.MustCompile(`(?i)\b(\d{1,3})(?:\s*(?:-|–|to|se)\s*(\d{1,3}))?\s*` + timeUnit)
	factTimeRe = regexp.MustCompile(`(?i)\b(\d{1,3})(?:\s*(?:-|–|to|se)\s*(\d{1,3}))?[^\d\n"]{0,24}?` + timeUnit)
)

// Action is what a turn does with the buyer's message.
type Action string

const (
	ActSilent  Action = "silent"  // nothing worth answering ("ok", 👍, spam)
	ActReply   Action = "reply"   // answer, ask for what is missing
	ActSummary Action = "summary" // cart complete: show the summary, ask to confirm
	ActPlace   Action = "place"   // buyer said yes to the summary they were shown
	ActHandoff Action = "handoff" // a person from the shop must take over
	ActLead    Action = "lead"    // an enquiry has what the business asked for: hand it to the owner
)

// decide is the whole conversation policy, kept pure so it can be tested
// exhaustively. The model reports what the buyer meant; this decides what
// happens, and nothing reaches an order without passing through here.
//
// lead reports an enquiry that has everything the business asked for and has
// not been handed to the owner in this form yet.
//
// same reports that the order is still exactly the one on the last summary.
func decide(u Understanding, stage string, same, complete, lead bool) Action {
	if u.Handoff != "" {
		return ActHandoff
	}
	if u.Confirmed && stage == "confirming" && complete && same {
		return ActPlace
	}
	// only a no, a later or spam holds the next step back
	quiet := u.Intent == "decline" || u.Intent == "later" || u.Intent == "spam"
	if lead && !quiet {
		return ActLead
	}
	// a complete cart the buyer has not been shown yet gets its summary even if
	// the last message was "ok" or a side question — otherwise the chat stalls
	// one step from an order.
	// the order they already said yes to is with the seller: showing it again
	// on every later message, and "placing" it again on the next ok, is a loop
	shown := (stage == "confirming" || stage == "awaiting_seller") && same
	if complete && !shown && !quiet {
		return ActSummary
	}
	// silence is for an ok or junk: a buyer who said anything else ("yes
	// confirm" with nothing to confirm, "who made you?") is owed an answer
	if !u.needsReply() && !u.OffTopic && (u.Intent == "ack" || u.Intent == "spam") {
		return ActSilent
	}
	return ActReply
}
