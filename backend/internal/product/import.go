package product

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"carthedge/internal/audit"
	"carthedge/internal/httpx"
	"carthedge/internal/notify"
	"carthedge/internal/secure"
	"carthedge/internal/sheet"
)

// A sheet import runs in two steps over the same code: PreviewImport shows
// what would happen, ImportSheet reads the same file again and does it. The
// rules, in both:
//   - one row per product, or one row per size/colour of it;
//   - a product already in the store is found by its item code, else its name,
//     so the same sheet uploaded twice adds nothing twice;
//   - a blank cell keeps what is saved, and nothing is ever deleted;
//   - a product with anything unclear in any of its rows is left out whole,
//     with the row and the reason, and the rest goes in.

// Change is one value a product gets. From is empty on a new product.
type Change struct {
	Field string `json:"field"`
	From  string `json:"from,omitempty"`
	To    string `json:"to"`
	// Stock marks a count the sheet would overwrite: orders may have moved it
	// since the sheet was made, so the seller can leave these out
	Stock bool `json:"stock,omitempty"`
}

// PhotoLink is a photo link written in the sheet. The app copies the photo in
// before the import: a link to someone else's site stops working one day.
type PhotoLink struct {
	URL    string `json:"url"`
	Choice string `json:"choice,omitempty"` // the colour it shows, when the sheet says so
	Ours   bool   `json:"ours,omitempty"`   // already in this store's folder: nothing to copy
}

const (
	ActionNew     = "new"
	ActionUpdate  = "update"
	ActionSame    = "same"
	ActionProblem = "problem"
)

// ImportItem is one product of the sheet, as the seller checks it.
type ImportItem struct {
	Key     string      `json:"key"` // stable for a corrected sheet: photos picked by hand stay with their product
	Row     int         `json:"row"`
	Name    string      `json:"name"`
	Code    string      `json:"code"`
	Kind    string      `json:"kind"`
	Action  string      `json:"action"`
	Price   string      `json:"price"`
	Cover   string      `json:"cover"`
	Photos  int         `json:"photos"`  // already saved
	Choices []string    `json:"choices"` // choices photos can belong to: Pink, Blue
	Changes []Change    `json:"changes"`
	Notes   []string    `json:"notes"`
	Links   []PhotoLink `json:"links"`
	Issues  []Issue     `json:"issues"`

	id     string // of the stored product
	input  Input
	stored *Product
}

// ImportPreview is the whole sheet, read.
type ImportPreview struct {
	Kind    string       `json:"kind"`
	Items   []ImportItem `json:"items"`
	Tab     string       `json:"tab"`
	Others  []string     `json:"others"`  // tabs with products that were not read
	Ignored []string     `json:"ignored"` // columns nothing was read from
	Pasted  bool         `json:"pasted"`  // photos are pasted in the sheet itself: they are not read
}

// ImportPhoto is an uploaded photo for a product of the sheet.
type ImportPhoto struct {
	URL    string `json:"url"`
	Choice string `json:"choice"`
}

type ImportFailure struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// ImportOptions is what the seller decided on top of the sheet.
type ImportOptions struct {
	Photos    map[string][]ImportPhoto // by ImportItem.Key
	KeepStock bool                     // leave the stock of saved products alone
	From, To  int                      // only these products of the sheet; To 0 is the end
}

type ImportResult struct {
	Created int             `json:"created"`
	Updated int             `json:"updated"`
	Same    int             `json:"same"`
	Skipped int             `json:"skipped"`
	Failed  []ImportFailure `json:"failed"`
	Next    int             `json:"next"` // where to carry on; Total when it is all done
	Total   int             `json:"total"`
}

// maxPhotos is how many photos the product form shows for one product.
const maxPhotos = 12

var ErrImportRunning = errors.New("a sheet is already being added. Wait a minute, then check your products")

// PreviewImport reads a sheet and says what importing it would do. Nothing is written.
func (s *Service) PreviewImport(ctx context.Context, bizID string, data []byte) (*ImportPreview, error) {
	return s.planImport(ctx, bizID, data, false)
}

func (s *Service) planImport(ctx context.Context, bizID string, data []byte, keepStock bool) (*ImportPreview, error) {
	var c catalog
	var code string
	if err := s.pool.QueryRow(ctx, `select sells, code from businesses where id=$1`, bizID).Scan(&c.sells, &code); err != nil {
		return nil, err
	}
	if s.fileURL != nil {
		c.ownFiles = s.fileURL(code + "/")
	}
	var err error
	if c.saved, err = s.List(ctx, bizID, Filter{}); err != nil {
		return nil, err
	}
	select { // a big sheet takes the memory of a hundred page views, so they wait their turn
	case readingSheets <- struct{}{}:
		defer func() { <-readingSheets }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return planSheet(data, c, keepStock)
}

var readingSheets = make(chan struct{}, 2)

// catalog is the store a sheet is read against.
type catalog struct {
	sells    string
	ownFiles string // where this store's own uploads are served from
	saved    []Product
}

// planSheet works out what a sheet would do to a store.
func planSheet(data []byte, c catalog, keepStock bool) (*ImportPreview, error) {
	tabs, err := sheet.Read(data)
	if err != nil {
		return nil, err
	}
	tab, head, others, err := pickTab(tabs)
	if err != nil {
		return nil, err
	}
	groups := groupRows(tab, head)
	if len(groups) > maxImport {
		return nil, fmt.Errorf("this sheet has %d products. Add up to %d at a time: split it into two sheets", len(groups), maxImport)
	}
	if len(groups) == 0 {
		return nil, errors.New("this sheet has headings but no products under them")
	}
	kind := head.kind
	if kind == "" {
		if kind = KindProduct; c.sells == "services" {
			kind = KindService
		}
	}
	p := importPlan{head: head, kind: kind, keepStock: keepStock, ownFiles: c.ownFiles, store: indexStore(c.saved), taken: map[string]*importGroup{}}
	p.flagSplitCodes(groups)
	out := &ImportPreview{Kind: kind, Tab: tab.Name, Others: orEmpty(others), Ignored: orEmpty(head.ignored), Pasted: tab.Pictures, Items: make([]ImportItem, len(groups))}
	otherKind := []string{colPriceType, colUnit, colAsk}
	if kind == KindService {
		otherKind = []string{colOldPrice, colReseller, colMRP, colStock, colOrigin, colMaker}
	}
	for _, c := range otherKind {
		if title, ok := head.titles[c]; ok {
			out.Ignored = append(out.Ignored, title)
		}
	}
	for i, g := range groups {
		out.Items[i] = p.item(g)
	}
	return out, nil
}

// storeIndex finds a saved product by its code or name.
type storeIndex struct {
	products   []Product
	code       map[string][]int
	name       map[string][]int
	variant    map[string]int    // a size's own code → its product
	categories map[string]string // as the store spells them
}

func indexStore(products []Product) storeIndex {
	x := storeIndex{products: products, code: map[string][]int{}, name: map[string][]int{}, variant: map[string]int{}, categories: map[string]string{}}
	for i, p := range products {
		if p.Category != "" {
			x.categories[sameText(p.Category)] = p.Category
		}
		if c := sameText(p.Sku); c != "" {
			x.code[c] = append(x.code[c], i)
		}
		x.name[sameText(p.Name)] = append(x.name[sameText(p.Name)], i)
		for _, v := range p.Variants {
			if c := sameText(v.Sku); c != "" {
				x.variant[c] = i
			}
		}
	}
	return x
}

// find is the saved product a row means, nil for a new one. When it could be
// more than one, problem says what to write.
func (x storeIndex) find(code, name string) (p *Product, problem string) {
	if c := sameText(code); c != "" {
		switch at := x.code[c]; {
		case len(at) == 1:
			return &x.products[at[0]], ""
		case len(at) > 1:
			return nil, fmt.Sprintf("%d products in your store have the item code %s. Give each its own code in the app first", len(at), code)
		}
		if i, ok := x.variant[c]; ok {
			return nil, fmt.Sprintf("%s is the code of one size or colour of %q. Write the product's own item code, or leave it empty", code, x.products[i].Name)
		}
		// a product saved without a code gets this one
		var bare []int
		for _, i := range x.name[sameText(name)] {
			if x.products[i].Sku == "" {
				bare = append(bare, i)
			}
		}
		if len(bare) == 1 {
			return &x.products[bare[0]], ""
		}
		if len(bare) > 1 {
			return nil, fmt.Sprintf("%d products in your store are called %q. Give each an item code in the app first", len(bare), name)
		}
		return nil, ""
	}
	switch at := x.name[sameText(name)]; {
	case len(at) == 1:
		return &x.products[at[0]], ""
	case len(at) > 1:
		return nil, fmt.Sprintf("%d products in your store are called %q. Add the item code, so the right one changes", len(at), name)
	}
	return nil, ""
}

type importPlan struct {
	head      *importHead
	kind      string
	keepStock bool
	ownFiles  string
	store     storeIndex
	taken     map[string]*importGroup // stored product id → the group that has it
}

// title is a column's heading as the seller wrote it.
func (p *importPlan) title(col, ours string) string {
	if t := p.head.titles[col]; t != "" {
		return t
	}
	return ours
}

// flagSplitCodes catches one product whose sizes were each given a code of
// their own: read as written, it would become a product per size.
func (p *importPlan) flagSplitCodes(groups []*importGroup) {
	byName := map[string][]*importGroup{}
	for _, g := range groups {
		if g.code != "" && len(g.rows) == 1 && g.rows[0].hasOption() && len(p.store.code[sameText(g.code)]) != 1 {
			byName[sameText(g.name)] = append(byName[sameText(g.name)], g)
		}
	}
	for name, same := range byName {
		choices := map[string]bool{}
		for _, g := range same {
			said := make([]string, len(g.rows[0].options))
			for i, c := range g.rows[0].options {
				said[i] = sameText(c.Text)
			}
			choices[strings.Join(said, "/")] = true
		}
		// two designs that come in the same sizes really are two products
		if len(same) < 2 || name == "" || len(choices) < len(same) {
			continue
		}
		for _, g := range same {
			g.add(g.rows[0].n, p.title(colCode, "Item code"), "%q is written %d times with a different item code each time. If these are its sizes or colours, use one item code for all of them. If they are different products, give each its own name", g.name, len(same))
		}
	}
}

// tidy is text without differences nobody sees, for telling whether it changed.
func tidy(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i := range lines {
		lines[i] = strings.Join(strings.Fields(lines[i]), " ")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func equalAmount(a, b string) bool {
	x, err1 := amount(a)
	y, err2 := amount(b)
	return err1 == nil && err2 == nil && x == y
}

func equalText(a, b string) bool { return sameText(a) == sameText(b) }

// text reads a one-per-product text column; nil when it is empty.
func (p *importPlan) text(g *importGroup, col, ours string, limit int, line bool) *string {
	title := p.title(col, ours)
	c, row := g.single(col, title, equalText)
	if c.Text == "" {
		return nil
	}
	if f := flaw(c, true); f != "" {
		g.add(row, title, "%s", f)
		return nil
	}
	v := c.Text
	if line {
		v = oneLine(v)
	}
	if n := len([]rune(v)); n > limit {
		g.add(row, title, "this is %d characters long. Keep it under %d", n, limit)
		return nil
	}
	return &v
}

// money reads a one-per-product amount; nil when it is empty.
func (p *importPlan) money(g *importGroup, col, ours string) *int {
	title := p.title(col, ours)
	c, row := g.single(col, title, equalAmount)
	if c.Text == "" {
		return nil
	}
	return cellAmount(g, c, row, title)
}

func cellAmount(g *importGroup, c sheet.Cell, row int, title string) *int {
	if f := flaw(c, false); f != "" {
		g.add(row, title, "%s", f)
		return nil
	}
	n, err := amount(c.Text)
	if err != nil {
		g.add(row, title, "%s", err)
		return nil
	}
	return &n
}

// stock is what one row says about being on sale.
type stock struct {
	qty *int
	in  *bool
}

func (s stock) said() bool { return s.qty != nil || s.in != nil }

func (p *importPlan) stock(g *importGroup, r importRow) stock {
	var out stock
	for _, col := range []string{colStock, colAvailable} {
		c, title := r.cells[col], p.title(col, "Stock")
		if c.Text == "" || col == colStock && p.kind == KindService {
			continue
		}
		if f := flaw(c, false); f != "" {
			g.add(r.n, title, "%s", f)
			continue
		}
		if c.Joined && col == colStock {
			g.add(r.n, title, "this cell is merged across rows. Un-merge it and write the pieces of each row")
			continue
		}
		qty, in, err := stockOf(c.Text)
		if err != nil {
			g.add(r.n, title, "%s", err)
			continue
		}
		if qty != nil && out.qty == nil {
			out.qty = qty
		}
		if in != nil {
			if out.in != nil && *out.in != *in || *in && out.qty != nil && *out.qty == 0 {
				g.add(r.n, title, "%s and %s say different things", p.title(colStock, "Stock"), title)
			}
			out.in = in
		}
	}
	return out
}

// set writes what a row says onto a stored count and switch. changed is false
// when that is already how it stands.
func (s stock) set(qty int, in bool) (newQty *int, newIn *bool, changed bool) {
	yes, no, none := true, false, Untracked
	switch {
	case s.in != nil && !*s.in:
		if !in && (s.qty == nil || *s.qty == qty) {
			return nil, nil, false
		}
		return s.qty, &no, true
	case s.qty != nil:
		if *s.qty == qty && in == (qty > 0) {
			return nil, nil, false
		}
		on := *s.qty > 0
		return s.qty, &on, true
	case s.in != nil:
		if in {
			return nil, nil, false
		}
		if qty == 0 { // back on sale without a count: a count of 0 would refuse every order
			return &none, &yes, true
		}
		return nil, &yes, true
	}
	return nil, nil, false
}

// after is how the stock reads once newQty and newIn are written.
func (p *importPlan) after(qty int, in bool, newQty *int, newIn *bool) string {
	if newQty != nil {
		qty = *newQty
	}
	if newIn != nil {
		in = *newIn
	}
	return p.stockText(qty, in)
}

func (p *importPlan) stockText(qty int, in bool) string {
	if p.kind == KindService {
		if in {
			return "Taking bookings"
		}
		return "Not taking bookings"
	}
	return stockText(qty, in)
}

// combo is one version of a product in the sheet: "S / Pink".
type combo struct {
	row    int
	values []string // in the sheet's group order
	price  *int
	stock  stock
}

func (p *importPlan) item(g *importGroup) ImportItem {
	it := ImportItem{Key: g.key, Row: g.rows[0].n, Name: g.name, Code: g.code, Kind: p.kind,
		Choices: []string{}, Changes: []Change{}, Notes: []string{}, Links: []PhotoLink{}, Issues: []Issue{}}
	p.read(g, &it)
	if len(g.issues) > 0 {
		it.Action, it.Changes, it.Notes, it.Links = ActionProblem, []Change{}, []string{}, []PhotoLink{}
		if len(g.issues) > maxIssues {
			g.issues = g.issues[:maxIssues]
			it.Notes = append(it.Notes, "More rows of it have problems too. Fix these first and upload the sheet again to see the rest.")
		}
		slices.SortStableFunc(g.issues, func(a, b Issue) int { return a.Row - b.Row })
		it.Issues = g.issues
	}
	if it.Name == "" {
		it.Name = it.Code
	}
	if len(it.Key) > 1000 { // a whole page pasted into the name: always a problem, never saved
		it.Key, it.Name, it.Code = fmt.Sprintf("row:%d", it.Row), short(it.Name), short(it.Code)
	}
	return it
}

func (p *importPlan) read(g *importGroup, it *ImportItem) {
	nameTitle, codeTitle, priceTitle := p.title(colName, "Product name"), p.title(colCode, "Item code"), p.title(colPrice, "Price")
	noun := "product"
	if p.kind == KindService {
		noun = "service"
	}
	first := g.rows[0].n
	for _, r := range g.rows {
		if n := oneLine(r.text(colName)); g.code != "" && n != "" && !equalText(n, g.name) {
			g.add(r.n, codeTitle, "%s is the item code of %q too (row %d). Every product needs its own", g.code, g.name, first)
			return
		}
	}
	name := p.text(g, colName, "Product name", 200, true)
	code := p.text(g, colCode, "Item code", 64, true)
	if totalRe.MatchString(g.name) {
		g.add(first, nameTitle, "this looks like the total of your sheet, not a %s", noun)
		return
	}
	if len(g.issues) > 0 && name == nil && code == nil {
		return
	}

	// ---- which product is it
	stored, problem := p.store.find(g.code, g.name)
	if problem != "" {
		g.add(first, codeTitle, "%s", problem)
		return
	}
	if stored != nil {
		if stored.Kind != p.kind {
			what := "a product"
			if stored.IsService() {
				what = "a service"
			}
			g.add(first, nameTitle, "%q is saved as %s in your store. Use another name, or change it in the app", stored.Name, what)
			return
		}
		if other := p.taken[stored.ID]; other != nil {
			g.add(first, nameTitle, "rows %d and %d are both %q from your store. Keep them under one name and item code", other.rows[0].n, first, stored.Name)
			return
		}
		p.taken[stored.ID] = g
		it.id, it.stored, it.Photos, it.Name, it.Code = stored.ID, stored, len(stored.Images), stored.Name, stored.Sku
		if len(stored.Images) > 0 {
			it.Cover = stored.Images[0]
		}
	} else if name == nil && len(g.issues) == 0 {
		g.add(first, nameTitle, "no %s in your store has the item code %s. Add a name and a price to make it a new one", noun, g.code)
		return
	} else if name != nil && len([]rune(*name)) < 2 {
		g.add(first, nameTitle, "the name is too short")
	} else if at := p.store.name[sameText(g.name)]; name != nil && len(at) > 0 {
		it.Notes = append(it.Notes, fmt.Sprintf("Your store already has a %q with the item code %s. This adds one more.", g.name, p.store.products[at[0]].Sku))
	}

	in := Input{Kind: p.kind}
	if stored != nil {
		in = Input{Name: stored.Name, Description: stored.Description, Category: stored.Category, Price: stored.Price,
			ResellerPrice: stored.ResellerPrice, ComparePrice: stored.ComparePrice, Sku: stored.Sku, Kind: stored.Kind, PriceKind: stored.PriceKind}
	}
	change := func(field, from, to string) {
		if from != to {
			it.Changes = append(it.Changes, Change{Field: field, From: from, To: to})
		}
	}
	setText := func(field string, into *string, v *string) {
		if v != nil && tidy(*v) != tidy(*into) {
			change(field, *into, *v)
			*into = *v
		}
	}
	if stored != nil { // typed in another case to find it, not to rename it
		if code != nil && equalText(*code, stored.Sku) {
			code = nil
		} else if name != nil && equalText(*name, stored.Name) {
			name = nil
		}
	}
	setText("Name", &in.Name, name)
	setText("Item code", &in.Sku, code)
	if it.Name = in.Name; stored == nil {
		it.Changes = it.Changes[:0] // a new product's name and code are its heading
	}
	it.Code = in.Sku
	category := p.text(g, colCategory, "Category", 60, true)
	if category != nil { // "kurtis" and "Kurtis" are one shelf, spelled as it was first
		if known, ok := p.store.categories[sameText(*category)]; ok {
			category = &known
		} else {
			p.store.categories[sameText(*category)] = *category
		}
	}
	setText("Category", &in.Category, category)

	// ---- price
	if p.kind == KindService {
		p.servicePrice(g, it, &in, stored)
	}
	groups, combos := p.combos(g, stored)
	if len(g.issues) == 0 || combos != nil {
		p.versions(g, it, &in, stored, groups, combos, priceTitle)
	}
	setMoney := func(field string, into *int, v *int) bool {
		if v == nil || *v == *into {
			return false
		}
		from, to := moneyText(*into), moneyText(*v)
		if to == "" {
			to = "Removed"
		}
		change(field, from, to)
		*into = *v
		return true
	}
	if p.kind == KindProduct {
		priceMoved := stored == nil || in.Price != stored.Price
		oldMoved := setMoney("Old price", &in.ComparePrice, p.money(g, colOldPrice, "Old price"))
		if (priceMoved || oldMoved) && in.ComparePrice > 0 && in.Price > 0 && in.ComparePrice <= in.Price {
			g.add(first, p.title(colOldPrice, "Old price"), "the old price (%s) must be more than the price (%s)", notify.Rupees(in.ComparePrice), notify.Rupees(in.Price))
		}
		if setMoney("Reseller price", &in.ResellerPrice, p.money(g, colReseller, "Reseller price")) && in.ResellerPrice >= in.Price && in.Price > 0 {
			it.Notes = append(it.Notes, "The reseller price is not lower than the price.")
		}
		mrp := 0
		if stored != nil {
			mrp = stored.MRP
		}
		if setMoney("MRP", &mrp, p.money(g, colMRP, "MRP")) {
			in.MRP = &mrp
		}
		if err := in.checkMRP(mrp); err != nil {
			g.add(first, p.title(colMRP, "MRP"), "%s", err)
		}
	}

	setText("Description", &in.Description, p.text(g, colDescription, "Description", 5000, false))
	p.extras(g, it, &in, stored)
	if p.kind == KindService {
		p.questions(g, it, &in, stored)
	}
	p.photos(g, it, groups)
	if len(g.issues) > 0 {
		return
	}

	// the same check every other way of saving a product goes through
	probe := in
	probe.Options, probe.Variants, probe.Ask = slices.Clone(in.Options), slices.Clone(in.Variants), slices.Clone(in.Ask)
	if err := probe.validate(); err != nil {
		g.add(first, "", "%s", err)
		return
	}
	it.input = in
	it.Price = priceRange(in, stored)
	switch {
	case stored == nil:
		it.Action = ActionNew
	case len(it.Changes) > 0:
		it.Action = ActionUpdate
	default:
		it.Action = ActionSame
	}
}

// combos reads the size and colour cells of a product: the groups it uses and
// one combo per version. nil combos: it has none, or they are not clear.
func (p *importPlan) combos(g *importGroup, stored *Product) ([]Option, []combo) {
	var used []int // positions in head.groups
	for i := range p.head.groups {
		if slices.ContainsFunc(g.rows, func(r importRow) bool { return r.options[i].Text != "" }) {
			used = append(used, i)
		}
	}
	if len(used) == 0 {
		if len(g.rows) > 1 {
			g.add(g.rows[1].n, p.title(colName, "Product name"), "%q is also in row %d. If these are its sizes or colours, write them in the Size and Colour columns. If it is another product, give each its own item code", g.name, g.rows[0].n)
		}
		return nil, nil
	}
	if len(used) > maxOptions {
		g.add(g.rows[0].n, "", "one product can have up to %d kinds of choices, like size, colour and material", maxOptions)
		return nil, nil
	}
	groups := make([]Option, len(used))
	for i, at := range used {
		groups[i].Name = p.head.groups[at]
	}
	// a value is written the way the store, or the first row, writes it
	canonical := func(i int, v string) string {
		if known, ok := groups[i].value(v); ok {
			return known
		}
		if stored != nil {
			for _, o := range stored.Options {
				if groupKey(o.Name) == groupKey(groups[i].Name) || len(stored.Options) == 1 && len(used) == 1 && o.Name == legacyOption {
					if known, ok := o.value(v); ok {
						v = known
					}
				}
			}
		}
		groups[i].Values = append(groups[i].Values, OptionValue{Name: v})
		return v
	}
	known := func(i int) func(string) (string, bool) {
		if stored == nil {
			return nil
		}
		return func(v string) (string, bool) {
			for _, o := range stored.Options {
				if groupKey(o.Name) == groupKey(groups[i].Name) || len(stored.Options) == 1 && len(used) == 1 {
					return o.value(v)
				}
			}
			return "", false
		}
	}
	var out []combo
	rowOf := map[string]int{}
	whole := true
	tooMany := func(o Option) bool { return len(o.Values) > maxOptionValues }
	for _, r := range g.rows {
		if len(out) > maxVariants || slices.ContainsFunc(groups, tooMany) {
			break // refused below, however many more there are
		}
		sets := [][]string{{}}
		for i, at := range used {
			c, title := r.options[at], groups[i].Name
			if c.Text == "" {
				g.add(r.n, title, "the %s is missing. Every row of %q needs one", strings.ToLower(title), g.name)
				whole = false
				continue
			}
			if f := flaw(c, true); f != "" {
				g.add(r.n, title, "%s", f)
				whole = false
				continue
			}
			values := splitList(c.Text, known(i))
			if len(values) == 0 {
				g.add(r.n, title, "the %s is missing. Every row of %q needs one", strings.ToLower(title), g.name)
				whole = false
				continue
			}
			var next [][]string
			for _, v := range values {
				if len([]rune(v)) > 40 {
					g.add(r.n, title, "%q is too long. Keep each %s under 40 characters", short(v), strings.ToLower(title))
					whole = false
				}
				v = canonical(i, v)
				for _, s := range sets {
					next = append(next, append(slices.Clone(s), v))
				}
			}
			if sets = next; len(sets) > maxVariants {
				g.add(r.n, title, "this makes more than %d versions of one product. List it as two products", maxVariants)
				return nil, nil
			}
		}
		if !whole {
			continue
		}
		st := p.stock(g, r)
		if len(sets) > 1 && st.qty != nil {
			g.add(r.n, p.title(colStock, "Stock"), "this row has %d sizes or colours, so it is not clear how many of each you have. Give each its own row, or write yes", len(sets))
		}
		var price *int
		if c := r.cells[colPrice]; c.Text != "" && !(p.kind == KindService && priceTypes[letters(c.Text)] == PriceQuote) {
			price = cellAmount(g, c, r.n, p.title(colPrice, "Price"))
		}
		for _, s := range sets {
			key := strings.ToLower(variantName(s))
			if before, ok := rowOf[key]; ok {
				if before == r.n {
					continue
				}
				g.add(r.n, "", "%s of %q is already in row %d", variantName(s), g.name, before)
				continue
			}
			rowOf[key] = r.n
			out = append(out, combo{row: r.n, values: s, price: price, stock: st})
		}
	}
	if len(out) > maxVariants {
		g.add(g.rows[0].n, "", "one product can have up to %d sizes and colours together. List it as two products", maxVariants)
		return nil, nil
	}
	for i := range groups {
		if tooMany(groups[i]) {
			g.add(g.rows[0].n, groups[i].Name, "one product can have up to %d choices of %s", maxOptionValues, strings.ToLower(groups[i].Name))
			return nil, nil
		}
	}
	if !whole {
		return nil, nil
	}
	return groups, out
}

// versions settles price and stock, for the product and each size or colour.
func (p *importPlan) versions(g *importGroup, it *ImportItem, in *Input, stored *Product, groups []Option, combos []combo, priceTitle string) {
	first := g.rows[0].n
	quote := in.PriceKind == PriceQuote
	noPrice := "the price is missing"
	if _, ok := p.head.cols[colPrice]; !ok {
		noPrice += ". Your sheet has no column called Price: add one"
	}
	if combos == nil {
		if len(g.issues) > 0 {
			return
		}
		r := g.rows[0]
		if c := r.cells[colPrice]; c.Text != "" && !quote {
			if n := cellAmount(g, c, r.n, priceTitle); n != nil {
				p.setPrice(g, it, in, stored, *n, r.n, priceTitle)
			}
		} else if stored == nil && !quote {
			g.add(r.n, priceTitle, "%s", noPrice)
		}
		p.wholeStock(g, it, in, stored, p.stock(g, r))
		if stored != nil && in.Price != stored.Price {
			for _, v := range stored.Variants {
				if v.Price > 0 && v.Price != in.Price {
					it.Notes = append(it.Notes, fmt.Sprintf("%s keeps its own price, %s.", v.Name, notify.Rupees(v.Price)))
				}
			}
		}
		return
	}
	if quote {
		for i := range combos {
			if combos[i].price != nil && *combos[i].price > 0 {
				g.add(combos[i].row, priceTitle, "the price is on request, but a price is written. Keep one of them")
				return
			}
			combos[i].price = nil
		}
	}
	for _, c := range combos {
		if c.price != nil && *c.price == 0 {
			g.add(c.row, priceTitle, "the price must be more than 0")
			return
		}
	}
	for _, o := range groups {
		for _, v := range o.Values {
			if rangeRe.MatchString(v.Name) {
				it.Notes = append(it.Notes, fmt.Sprintf("%q is saved as one %s. To let buyers pick, write each one, like S, M, L.", v.Name, strings.ToLower(o.Name)))
			}
		}
	}
	if stored != nil && len(stored.Variants) > 0 {
		p.mergeVersions(g, it, in, stored, groups, combos)
		return
	}

	// ---- a product with no versions yet
	written := map[int]bool{}
	for _, c := range combos {
		if c.price != nil {
			written[*c.price] = true
		}
	}
	prices := make([]int, len(combos))
	for i, c := range combos {
		switch {
		case c.price != nil:
			prices[i] = *c.price
		case stored != nil:
			prices[i] = stored.Price
		case len(written) == 1: // written once, meant for every row
			for prices[i] = range written {
			}
		case len(written) > 1:
			g.add(c.row, priceTitle, "the price is missing. Other rows of %q have different prices, so this one needs its own", g.name)
			return
		}
		if prices[i] == 0 && !quote {
			g.add(first, priceTitle, "%s", noPrice)
			return
		}
	}
	base := slices.Min(prices)
	if stored != nil && base != stored.Price {
		it.Changes = append(it.Changes, Change{Field: "Price", From: moneyText(stored.Price), To: moneyText(base)})
	}
	in.Price = base
	counted, uncounted := false, false
	in.Options = groups
	for i, c := range combos {
		v := Variant{Name: variantName(c.values), Options: c.values}
		price := prices[i]
		if price != base {
			v.Price = price
		}
		v.StockQty, v.InStock, _ = c.stock.set(Untracked, true)
		if c.stock.qty != nil && v.StockQty == nil {
			v.StockQty = c.stock.qty
		}
		counted, uncounted = counted || v.StockQty != nil, uncounted || !c.stock.said()
		in.Variants = append(in.Variants, v)
		says := []string{}
		if !quote {
			says = append(says, moneyText(price))
		}
		if p.kind == KindProduct || v.InStock != nil && !*v.InStock {
			says = append(says, p.after(Untracked, true, v.StockQty, v.InStock))
		}
		it.Changes = append(it.Changes, Change{Field: v.Name, To: strings.Join(says, ", ")})
	}
	if counted && uncounted {
		it.Notes = append(it.Notes, "Sizes or colours with no stock written will always show as in stock.")
	}
	if stored != nil && stored.StockQty >= 0 && counted {
		none, yes := Untracked, true // the pieces are counted per size now
		in.StockQty, in.InStock = &none, &yes
	}
}

// rangeRe is a span of sizes written as one: "S-XL", "36 to 44".
var rangeRe = regexp.MustCompile(`(?i)^(xs|s|m|l)\s*(-|–|to)\s*(m|l|xl|xxl|\dxl)$|^\d{2}\s+to\s+\d{2}$`)

func (p *importPlan) setPrice(g *importGroup, it *ImportItem, in *Input, stored *Product, n, row int, title string) {
	if n == 0 {
		g.add(row, title, "the price must be more than 0")
		return
	}
	if stored != nil && n != in.Price {
		it.Changes = append(it.Changes, Change{Field: "Price", From: moneyText(in.Price), To: moneyText(n)})
	}
	in.Price = n
}

// wholeStock is the Stock cell of a product written on a single row.
func (p *importPlan) wholeStock(g *importGroup, it *ImportItem, in *Input, stored *Product, st stock) {
	if !st.said() {
		return
	}
	row, title := g.rows[0].n, p.title(colStock, p.title(colAvailable, "Stock"))
	if stored == nil {
		in.StockQty, in.InStock, _ = st.set(Untracked, true)
		if p.kind == KindProduct || in.InStock != nil && !*in.InStock {
			it.Changes = append(it.Changes, Change{Field: "Stock", To: p.after(Untracked, true, in.StockQty, in.InStock)})
		}
		return
	}
	if len(stored.Variants) > 0 {
		if st.qty != nil {
			g.add(row, title, "%q comes in sizes or colours. Give each its own row to set its pieces", stored.Name)
			return
		}
		if *st.in && !stored.InStock && !slices.ContainsFunc(stored.Variants, Variant.Stocked) {
			g.add(row, title, "every size and colour of %q is sold out. Give each its own row with its pieces", stored.Name)
			return
		}
	}
	qty, on, changed := st.set(stored.StockQty, stored.InStock)
	if !changed || p.keepStock {
		return
	}
	in.StockQty, in.InStock = qty, on
	it.Changes = append(it.Changes, Change{Field: "Stock", From: p.stockText(stored.StockQty, stored.InStock),
		To: p.after(stored.StockQty, stored.InStock, qty, on), Stock: true})
}

// mergeVersions puts the sheet's sizes and colours over the ones a product
// already has. What the sheet leaves out stays as it is.
func (p *importPlan) mergeVersions(g *importGroup, it *ImportItem, in *Input, stored *Product, groups []Option, combos []combo) {
	first := g.rows[0].n
	options := make([]Option, len(stored.Options))
	at := make([]int, len(stored.Options)) // stored group → sheet group
	for i, o := range stored.Options {
		options[i] = Option{Name: o.Name, Values: slices.Clone(o.Values)}
		at[i] = slices.IndexFunc(groups, func(x Option) bool { return groupKey(x.Name) == groupKey(o.Name) })
	}
	if len(options) == 1 && len(groups) == 1 && at[0] < 0 && options[0].Name == legacyOption {
		at[0] = 0 // a plain list of choices gets the name the sheet gives it
		options[0].Name = groups[0].Name
		it.Changes = append(it.Changes, Change{Field: "Choice name", From: legacyOption, To: groups[0].Name})
	}
	if len(groups) != len(options) || slices.Contains(at, -1) {
		g.add(first, "", "%q is saved with %s, and the sheet has %s. Use the same columns, or change the product in the app",
			stored.Name, groupList(stored.Options), groupList(groups))
		return
	}
	variants := make([]Variant, len(stored.Variants))
	price := make([]int, len(stored.Variants))
	for i, v := range stored.Variants {
		variants[i] = Variant{ID: v.ID, Name: v.Name, Options: slices.Clone(v.Options), Price: v.Price, Sku: v.Sku} // stock: kept
		if price[i] = v.Price; v.Price == 0 {
			price[i] = stored.Price
		}
	}
	priced, moved, restocked := map[int]bool{}, false, false
	// a product off sale with sizes left was switched off by the seller
	soldOut := !slices.ContainsFunc(stored.Variants, Variant.Stocked)
	for _, c := range combos {
		values := make([]string, len(options))
		for i := range options {
			values[i] = c.values[at[i]]
		}
		i := slices.IndexFunc(variants, func(v Variant) bool {
			return slices.EqualFunc(v.Options, values, func(a, b string) bool { return strings.EqualFold(oneLine(a), oneLine(b)) })
		})
		if i < 0 {
			for j, v := range values {
				if known, ok := options[j].value(v); ok {
					values[j] = known
				} else {
					options[j].Values = append(options[j].Values, OptionValue{Name: v})
				}
			}
			v := Variant{Name: variantName(values), Options: values}
			v.StockQty, v.InStock, _ = c.stock.set(Untracked, true)
			eff := stored.Price
			if c.price != nil {
				eff = *c.price
			}
			variants, price = append(variants, v), append(price, eff)
			priced[len(variants)-1] = true
			moved = moved || eff != stored.Price
			restocked = restocked || v.Stocked()
			it.Changes = append(it.Changes, Change{Field: v.Name, To: strings.Trim("New: "+moneyText(eff)+", "+p.after(Untracked, true, v.StockQty, v.InStock), ", ")})
			continue
		}
		old := stored.Variants[i]
		on := old.Stocked() && (stored.InStock || soldOut)
		if c.price != nil {
			priced[i] = true
			if *c.price != price[i] {
				it.Changes = append(it.Changes, Change{Field: old.Name + " price", From: moneyText(price[i]), To: moneyText(*c.price)})
				price[i], moved = *c.price, true
			}
		}
		qty, in, changed := c.stock.set(old.Qty(), on)
		if changed && !p.keepStock {
			variants[i].StockQty, variants[i].InStock = qty, in
			restocked = restocked || in != nil && *in
			it.Changes = append(it.Changes, Change{Field: old.Name + " stock", From: p.stockText(old.Qty(), on),
				To: p.after(old.Qty(), on, qty, in), Stock: true})
		}
	}
	if len(it.Changes) == 0 && len(variants) == len(stored.Variants) {
		return
	}
	if moved && in.PriceKind != PriceQuote {
		if len(priced) == len(variants) { // every price is known: the lowest is what the shop shows first
			in.Price = slices.Min(price)
		}
		for i := range variants {
			if variants[i].Price = price[i]; price[i] == in.Price {
				variants[i].Price = 0
			}
		}
	}
	if restocked && !stored.InStock { // off sale until now
		yes := true
		in.InStock = &yes
		if stored.StockQty == 0 {
			none := Untracked
			in.StockQty = &none
		}
	}
	in.Options, in.Variants, in.Images = options, variants, slices.Clone(stored.Images)
	if in.Images == nil {
		in.Images = []string{}
	}
}

// servicePrice reads how a service is priced.
func (p *importPlan) servicePrice(g *importGroup, it *ImportItem, in *Input, stored *Product) {
	title := p.title(colPriceType, "Price type")
	kind := ""
	c, row := g.single(colPriceType, title, equalText)
	if c.Text != "" {
		if kind = priceTypes[letters(c.Text)]; kind == "" {
			g.add(row, title, "%q is not a price type. Write Fixed price, Starting from or On request", short(c.Text))
			return
		}
	}
	for _, r := range g.rows { // "On request" written where the price goes
		if priceTypes[letters(r.text(colPrice))] == PriceQuote {
			if kind != "" && kind != PriceQuote {
				g.add(r.n, p.title(colPrice, "Price"), "%s says %s, but the price says on request. Keep one of them", title, priceTypeNames[kind])
				return
			}
			kind = PriceQuote
		}
	}
	if kind == "" {
		if kind = PriceFixed; stored != nil {
			kind = stored.PriceKind
			if kind == PriceQuote && slices.ContainsFunc(g.rows, func(r importRow) bool { return r.text(colPrice) != "" }) {
				g.add(g.rows[0].n, title, "%q is saved with its price on request. Write Fixed price or Starting from to give it a price", stored.Name)
				return
			}
		}
	}
	if kind == PriceQuote {
		for _, r := range g.rows {
			if t := r.text(colPrice); t != "" && priceTypes[letters(t)] != PriceQuote {
				g.add(r.n, p.title(colPrice, "Price"), "the price is on request, but a price is written. Keep one of them")
				return
			}
		}
		in.Price = 0
	} else if stored != nil && stored.PriceKind == PriceQuote && !slices.ContainsFunc(g.rows, func(r importRow) bool { return r.text(colPrice) != "" }) {
		g.add(g.rows[0].n, p.title(colPrice, "Price"), "the price is missing")
		return
	}
	from := ""
	if stored != nil {
		from = priceTypeNames[stored.PriceKind]
	}
	if to := priceTypeNames[kind]; from != to && (stored != nil || kind != PriceFixed) {
		it.Changes = append(it.Changes, Change{Field: "Price type", From: from, To: to})
	}
	in.PriceKind = kind
	if unit := p.text(g, colUnit, "Per", maxPriceUnit, true); unit != nil {
		v := *unit
		if !strings.HasPrefix(strings.ToLower(v), "per ") {
			v = "per " + v // the column is called Per: "person" means "per person"
		}
		old := ""
		if stored != nil {
			old = stored.PriceUnit
		}
		if v != old && kind != PriceQuote {
			it.Changes = append(it.Changes, Change{Field: "Per", From: old, To: v})
			in.PriceUnit = &v
		}
	}
}

func (p *importPlan) questions(g *importGroup, it *ImportItem, in *Input, stored *Product) {
	title := p.title(colAsk, "Questions to ask")
	c, row := g.single(colAsk, title, equalText)
	if c.Text == "" {
		return
	}
	if f := flaw(c, true); f != "" {
		g.add(row, title, "%s", f)
		return
	}
	ask := questionsOf(c.Text)
	if len(ask) > maxQuestions {
		g.add(row, title, "there are %d questions. Keep up to %d", len(ask), maxQuestions)
		return
	}
	old := ""
	if stored != nil {
		old = questionText(stored.Ask)
	}
	if to := questionText(ask); to != old && to != "" {
		it.Changes = append(it.Changes, Change{Field: "Questions to ask", From: old, To: to})
		in.Ask = ask
	}
}

// extras are the label and tax columns, there only when the seller adds them.
func (p *importPlan) extras(g *importGroup, it *ImportItem, in *Input, stored *Product) {
	var old Product
	old.GstRate = -1
	if stored != nil {
		old = *stored
	}
	set := func(field, from string, v *string) *string {
		if v == nil || *v == from {
			return nil
		}
		it.Changes = append(it.Changes, Change{Field: field, From: from, To: *v})
		return v
	}
	hsnTitle := p.title(colHSN, "HSN code")
	if v := p.text(g, colHSN, "HSN code", 8, true); v != nil {
		if !hsnRe.MatchString(*v) {
			g.add(g.rows[0].n, hsnTitle, "%q is not a code of 4, 6 or 8 digits", *v)
		} else {
			in.HSN = set("HSN code", old.HSN, v)
		}
	}
	gstTitle := p.title(colGST, "GST rate")
	if c, row := g.single(colGST, gstTitle, equalText); c.Text != "" {
		if f := flaw(c, false); f != "" {
			g.add(row, gstTitle, "%s", f)
		} else if rate, err := gstOf(c.Text); err != nil {
			g.add(row, gstTitle, "%s", err)
		} else if rate != old.GstRate {
			from := ""
			if old.GstRate >= 0 {
				from = fmt.Sprintf("%d%%", old.GstRate)
			}
			it.Changes = append(it.Changes, Change{Field: "GST rate", From: from, To: fmt.Sprintf("%d%%", rate)})
			in.GstRate = &rate
		}
	}
	if p.kind == KindProduct {
		in.OriginCountry = set("Country of origin", old.OriginCountry, p.text(g, colOrigin, "Country of origin", 60, true))
		in.Manufacturer = set("Made or packed by", old.Manufacturer, p.text(g, colMaker, "Made or packed by", 300, false))
	}
}

var hsnRe = regexp.MustCompile(`^\d{4}(\d{2}){0,2}$`)

// looksVisual is a group whose choices usually look different, so photos can
// belong to one of them. Mirrors the product form.
var looksVisual = regexp.MustCompile(`(?i)colou?r|shade|finish|design|print|pattern|style|metal|stone|plating`)

// photos collects the links of every row. A link belongs to a colour only when
// the sheet gives different colours different links; a link on one row alone is
// usually the product's, not that row's.
func (p *importPlan) photos(g *importGroup, it *ImportItem, groups []Option) {
	title := p.title(colPhotos, "Photos")
	visual := -1
	var stored []Option
	if it.stored != nil {
		stored = it.stored.Options
	}
	for i, o := range groups {
		if looksVisual.MatchString(o.Name) {
			visual = slices.Index(p.head.groups, o.Name)
			for _, v := range groups[i].Values {
				it.Choices = append(it.Choices, v.Name)
			}
			break
		}
	}
	for _, o := range stored { // a sheet without the colours can still get photos of them
		if looksVisual.MatchString(o.Name) {
			for _, v := range o.Values {
				if !slices.ContainsFunc(it.Choices, func(c string) bool { return strings.EqualFold(c, v.Name) }) {
					it.Choices = append(it.Choices, v.Name)
				}
			}
			break
		}
	}
	owners := map[string][]string{} // link → the colours of its rows
	var order []string
	colours := map[string]bool{}
	for _, r := range g.rows {
		c := r.cells[colPhotos]
		if c.Text == "" {
			continue
		}
		links, bad := linksOf(c.Text)
		if f := flaw(c, false); f != "" {
			g.add(r.n, title, "%s", f)
			continue
		}
		if bad != "" {
			g.add(r.n, title, "%q is not a link. A photo link starts with https://. You can also leave this empty and add photos in the next step", bad)
			continue
		}
		own := ""
		if visual >= 0 && visual < len(r.options) {
			if v := splitList(r.options[visual].Text, nil); len(v) == 1 {
				own = strings.ToLower(v[0])
			}
		}
		for _, l := range links {
			if _, ok := owners[l]; !ok {
				order = append(order, l)
			}
			if !slices.Contains(owners[l], own) {
				owners[l] = append(owners[l], own)
			}
			if own != "" {
				colours[own] = true
			}
		}
	}
	if len(order) > maxPhotos {
		it.Notes = append(it.Notes, fmt.Sprintf("Only the first %d of %d photos are used.", maxPhotos, len(order)))
		order = order[:maxPhotos]
	}
	for _, l := range order {
		if it.stored != nil && slices.Contains(it.stored.Images, l) {
			continue // our own copy, from a sheet downloaded here
		}
		if it.stored != nil && slices.ContainsFunc(it.stored.Images, func(img string) bool {
			return strings.Contains(img, "/"+secure.Fingerprint(l)+".")
		}) {
			continue // copied in by an earlier upload of this sheet
		}
		link := PhotoLink{URL: l, Ours: p.ownFiles != "" && strings.HasPrefix(l, p.ownFiles)}
		if own := owners[l]; len(colours) > 1 && len(own) == 1 && own[0] != "" {
			for _, c := range it.Choices {
				if strings.EqualFold(c, own[0]) {
					link.Choice = c
				}
			}
		}
		it.Links = append(it.Links, link)
	}
}

// priceRange is the price as a buyer will see it.
func priceRange(in Input, stored *Product) string {
	p := Product{Price: in.Price, Kind: in.Kind, PriceKind: in.PriceKind}
	if in.PriceUnit != nil {
		p.PriceUnit = *in.PriceUnit
	} else if stored != nil {
		p.PriceUnit = stored.PriceUnit
	}
	if in.Kind == KindService {
		label := []rune(p.PriceLabel())
		return string(unicode.ToUpper(label[0])) + string(label[1:])
	}
	variants := in.Variants
	if variants == nil && stored != nil {
		variants = stored.Variants
	}
	low, high := in.Price, in.Price
	for i, v := range variants {
		n := v.Price
		if n == 0 {
			n = in.Price
		}
		if i == 0 {
			low, high = n, n
		}
		low, high = min(low, n), max(high, n)
	}
	if low == high {
		return notify.Rupees(low)
	}
	return notify.Rupees(low) + " to " + notify.Rupees(high)
}

// withPhotos adds uploaded photos to what is about to be saved. Photos are
// only ever added: the ones a product has stay first.
func (it *ImportItem) withPhotos(photos []ImportPhoto) bool {
	images := slices.Clone(it.input.Images)
	if it.stored != nil && images == nil {
		images = slices.Clone(it.stored.Images)
	}
	had := len(images)
	limit := max(maxPhotos, had)
	byChoice := map[string][]string{}
	tagged := false
	for _, ph := range photos {
		if !slices.Contains(images, ph.URL) {
			if len(images) >= limit {
				continue
			}
			images = append(images, ph.URL)
		}
		if ph.Choice != "" {
			key := strings.ToLower(ph.Choice)
			byChoice[key] = append(byChoice[key], ph.URL)
		}
	}
	options, variants := it.input.Options, it.input.Variants
	if it.stored != nil && options == nil && len(byChoice) > 0 {
		for _, o := range it.stored.Options {
			options = append(options, Option{Name: o.Name, Values: slices.Clone(o.Values)})
		}
		for _, v := range it.stored.Variants {
			variants = append(variants, Variant{ID: v.ID, Name: v.Name, Options: slices.Clone(v.Options), Price: v.Price, Sku: v.Sku})
		}
	}
	for i := range options {
		if !looksVisual.MatchString(options[i].Name) {
			continue
		}
		for j := range options[i].Values {
			v := &options[i].Values[j]
			for _, url := range byChoice[strings.ToLower(v.Name)] {
				if !slices.Contains(v.Images, url) && len(v.Images) < maxValueImages {
					v.Images = append(slices.Clone(v.Images), url)
					tagged = true
				}
			}
		}
		break
	}
	if len(images) == had && !tagged {
		return false
	}
	it.input.Images = images
	if len(variants) > 0 {
		it.input.Options, it.input.Variants = options, variants
	}
	return true
}

// importSlice is how long one call saves products before it answers: long
// sheets go in several calls, so the screen can show how far it is and no
// proxy on the way gives up waiting.
const importSlice = 15 * time.Second

// ImportSheet reads the sheet again and saves it, from opt.From on. Each
// product is saved on its own, so one that fails never takes the others with
// it, and a call carries on when the seller's phone loses the connection:
// uploading the same sheet again then finds those products saved.
func (s *Service) ImportSheet(ctx context.Context, bizID string, data []byte, opt ImportOptions) (*ImportResult, error) {
	// ponytail: one server, so the lock lives in memory; a second instance needs it in Redis
	if _, running := s.importing.LoadOrStore(bizID, true); running {
		return nil, ErrImportRunning
	}
	defer s.importing.Delete(bizID)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*importSlice)
	defer cancel()

	plan, err := s.planImport(ctx, bizID, data, opt.KeepStock)
	if err != nil {
		return nil, err
	}
	one := audit.Quiet(ctx) // the log gets one line for the lot
	res := &ImportResult{Failed: []ImportFailure{}, Total: len(plan.Items)}
	stop := time.Now().Add(importSlice)
	end := len(plan.Items)
	if opt.To > 0 {
		end = min(end, opt.To)
	}
	for res.Next = max(opt.From, 0); res.Next < end && time.Now().Before(stop); res.Next++ {
		it := &plan.Items[res.Next]
		if it.Action == ActionProblem {
			res.Skipped++
			continue
		}
		added := it.withPhotos(opt.Photos[it.Key])
		if it.Action == ActionSame && !added {
			res.Same++
			continue
		}
		if it.Action == ActionNew {
			_, err = s.Create(one, bizID, it.input)
		} else {
			_, err = s.Update(one, bizID, it.id, it.input)
		}
		switch {
		case err != nil:
			text := err.Error()
			if httpx.Internal(err) {
				s.log.Error("sheet import", "err", err, "business", bizID, "row", it.Row)
				text = "something went wrong while saving it. Upload the sheet again"
			}
			res.Failed = append(res.Failed, ImportFailure{Name: it.Name, Text: text})
		case it.Action == ActionNew:
			res.Created++
		default:
			res.Updated++
		}
	}
	res.Next = min(res.Next, res.Total)
	if res.Created+res.Updated == 0 {
		audit.Skip(ctx)
	}
	audit.Note(ctx, "created", res.Created)
	audit.Note(ctx, "updated", res.Updated)
	return res, nil
}
