package product

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"carthedge/internal/httpx"
	"carthedge/internal/notify"
	"carthedge/internal/sheet"
)

// The columns an import sheet can have. A column is found by its heading, in
// any order; what a heading may be called is in importHeads.
const (
	colName        = "name"
	colCode        = "code"
	colCategory    = "category"
	colPrice       = "price"
	colOldPrice    = "oldPrice"
	colReseller    = "reseller"
	colMRP         = "mrp"
	colStock       = "stock"
	colAvailable   = "available"
	colDescription = "description"
	colPhotos      = "photos"
	colHSN         = "hsn"
	colGST         = "gst"
	colOrigin      = "origin"
	colMaker       = "maker"
	colPriceType   = "priceType"
	colUnit        = "unit"
	colAsk         = "ask"
)

// importHeads maps a heading, lower case with only its letters and digits, to
// its column. The names an earlier version of the sheet used still work.
var importHeads = map[string]string{}

func init() {
	for col, names := range map[string]string{
		colName:        "productname,servicename,name,product,service,item,itemname,title,producttitle,nameofproduct,nameofservice,नाम",
		colCode:        "itemcode,code,sku,productcode,skucode,itemno,stylecode,styleno,designno,designcode",
		colCategory:    "category,productcategory,servicecategory,collection",
		colPrice:       "price,sellingprice,saleprice,offerprice,discountprice,discountedprice,rate,sp,priceinr,priceinrs,pricers,startingprice,कीमत,दाम,मूल्य",
		colOldPrice:    "oldprice,compareprice,compareatprice,originalprice,strikeprice,cutprice,beforeprice",
		colReseller:    "resellerprice,reseller,resellerrate",
		colMRP:         "mrp,maximumretailprice,mrpinr,mrprs",
		colStock:       "stock,quantity,qty,stockqty,stockquantity,pieces,piecesinstock,availableqty,availablequantity,inventory,units,noofpieces,स्टॉक,मात्रा",
		colAvailable:   "instock,available,availability,takingbookings,onsale",
		colDescription: "description,productdescription,servicedescription,details,about,desc",
		colPhotos:      "photos,photo,photolink,photolinks,images,image,imagelink,imagelinks,imageurl,imageurls,picture,pictures",
		colHSN:         "hsn,hsncode,sac,saccode,hsnsac,hsnsaccode",
		colGST:         "gst,gstrate,gstpercent,gstpercentage,taxrate",
		colOrigin:      "countryoforigin,origin,madein,country",
		colMaker:       "madeorpackedby,manufacturer,maker,madeby,packedby,importer,brandowner",
		colPriceType:   "pricetype,pricekind,howisitpriced,pricing",
		colUnit:        "per,priceper,priceunit",
		colAsk:         "questionstoask,questions,ask,askbeforehandingover,questiontoask",
	} {
		for _, n := range strings.Split(names, ",") {
			importHeads[n] = col
		}
	}
}

// optionHeads are the choices a buyer makes that need no "Option:" in front.
// Words that could as well describe the product (material, weight) do need it:
// guessing would put a pointless choice on the product page.
var optionHeads = map[string]string{
	"size": "Size", "sizes": "Size", "availablesizes": "Size", "sizesavailable": "Size", "साइज": "Size", "साइज़": "Size",
	"colour": "Colour", "color": "Colour", "colours": "Colour", "colors": "Colour", "colourname": "Colour", "colorname": "Colour",
	"availablecolours": "Colour", "availablecolors": "Colour", "रंग": "Colour",
	"flavour": "Flavour", "flavor": "Flavour", "flavours": "Flavour", "flavors": "Flavour", "shade": "Shade", "shades": "Shade",
	"storage": "Storage", "option": legacyOption, "options": legacyOption,
}

// numberHeads are row-number columns: nothing to read, nothing to report.
var numberHeads = []string{"", "sno", "srno", "slno", "serialno", "serialnumber", "no", "number", "sr", "sl"}

// letters is text down to its letters and digits, for comparing headings.
func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// sameText is text for comparing names: case and spacing do not count.
func sameText(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// groupKey compares option group names: Color and Colour are one group.
func groupKey(name string) string {
	key := sameText(name)
	if known, ok := optionHeads[letters(key)]; ok {
		return strings.ToLower(known)
	}
	return key
}

var optionHeadRe = regexp.MustCompile(`(?i)^\s*option\s*[:\-–]\s*(.+)$`)

// heading reads one column title: a known column, an option group, or neither.
func heading(title string) (col, group string) {
	title = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(title), "*"))
	if m := optionHeadRe.FindStringSubmatch(title); m != nil {
		group = strings.Join(strings.Fields(m[1]), " ")
		if known, ok := optionHeads[letters(group)]; ok {
			group = known
		}
		return "", group
	}
	bare, _, _ := strings.Cut(title, "(")
	key := letters(bare)
	if key == "" {
		key = letters(title)
	}
	if g, ok := optionHeads[key]; ok {
		return "", g
	}
	return importHeads[key], ""
}

// importHead is the heading row of a sheet, read.
type importHead struct {
	at      int            // index in Tab.Rows
	cols    map[string]int // column → position
	titles  map[string]string
	groups  []string // option groups, in column order
	groupAt []int
	ignored []string // headings nothing is read from
	kind    string   // "" when the sheet does not say
}

// findHead looks for the row that names the columns: a sheet may start with
// the shop's name or a blank line.
func findHead(rows []sheet.Row) (*importHead, error) {
	for i, r := range rows[:min(len(rows), 15)] {
		h := &importHead{at: i, cols: map[string]int{}, titles: map[string]string{}}
		var twice string
		for c, cell := range r.Cells {
			if cell.Text == "" {
				continue
			}
			title := oneLine(strings.TrimRight(cell.Text, "* "))
			col, group := heading(cell.Text)
			switch {
			case group != "":
				if slices.Contains(h.groups, group) {
					twice = title
				}
				h.groups, h.groupAt = append(h.groups, group), append(h.groupAt, c)
			case col != "":
				if first, ok := h.titles[col]; ok {
					twice = fmt.Sprintf("%s and %s", first, title)
					if first == title {
						twice = title
					}
				}
				h.cols[col], h.titles[col] = c, title
				switch letters(title) {
				case "servicename", "nameofservice", "service":
					h.kind = KindService
				case "productname", "nameofproduct", "product", "producttitle":
					h.kind = KindProduct
				}
			case !slices.Contains(numberHeads, letters(title)):
				h.ignored = append(h.ignored, title)
			}
		}
		_, name := h.cols[colName]
		_, code := h.cols[colCode]
		if !name && !code || len(h.cols)+len(h.groups) < 2 {
			continue
		}
		if twice != "" {
			return nil, fmt.Errorf("two columns mean the same thing: %s. Keep one of them and upload again", twice)
		}
		if h.kind == "" {
			for _, c := range []string{colPriceType, colUnit, colAsk} {
				if _, ok := h.cols[c]; ok {
					h.kind = KindService
				}
			}
		}
		return h, nil
	}
	return nil, nil
}

// Tabs of our own template that are there to be read, not imported.
const (
	exampleTab = "Example"
	guideTab   = "How to fill"
)

func isGuideTab(name string) bool {
	return strings.EqualFold(name, exampleTab) || strings.EqualFold(name, guideTab)
}

// pickTab finds the tab to import. Others that look like product lists are
// named, so a seller is never left thinking they went in too.
func pickTab(tabs []sheet.Tab) (tab sheet.Tab, head *importHead, others []string, err error) {
	filledExample := false
	var firstErr error
	for _, t := range tabs {
		h, err := findHead(t.Rows)
		if err != nil && !isGuideTab(t.Name) && firstErr == nil && head == nil {
			firstErr = err
		}
		if h == nil {
			continue
		}
		if isGuideTab(t.Name) {
			filledExample = true
			continue
		}
		if len(t.Rows) == h.at+1 {
			if head == nil {
				tab, head = t, h // an empty one, unless a filled one follows
			}
			continue
		}
		if head != nil && len(tab.Rows) > head.at+1 {
			others = append(others, t.Name)
			continue
		}
		tab, head = t, h
	}
	switch {
	case head == nil && firstErr != nil:
		return tab, nil, nil, firstErr
	case head == nil:
		return tab, nil, nil, errors.New("the column headings were not found. The first row must have headings like Product name and Price. Download our sheet and copy your products into it")
	case len(tab.Rows) == head.at+1 && firstErr != nil:
		return tab, nil, nil, firstErr
	case len(tab.Rows) == head.at+1 && filledExample:
		return tab, nil, nil, fmt.Errorf("the %q tab is empty. Fill that one: the Example tab is only for looking at and is never added", tab.Name)
	case len(tab.Rows) == head.at+1:
		return tab, nil, nil, errors.New("this sheet has headings but no products under them")
	}
	return tab, head, others, nil
}

// Issue is one thing in the sheet the seller has to fix.
type Issue struct {
	Row    int    `json:"row,omitempty"`
	Column string `json:"column,omitempty"`
	Text   string `json:"text"`
}

// importRow is one line of the sheet with its cells by column.
type importRow struct {
	n       int
	cells   map[string]sheet.Cell
	options []sheet.Cell // one per head.groups
}

func (r importRow) text(col string) string { return r.cells[col].Text }

func (r importRow) hasOption() bool {
	return slices.ContainsFunc(r.options, func(c sheet.Cell) bool { return c.Text != "" })
}

// importGroup is the rows that describe one product.
type importGroup struct {
	key    string
	code   string
	name   string
	rows   []importRow
	issues []Issue
}

// maxIssues is how many problems of one product are listed. With more than
// that it is the same mistake on every row, and the first ones show it.
const maxIssues = 50

func (g *importGroup) add(row int, column, format string, args ...any) {
	if len(g.issues) > maxIssues {
		return
	}
	text := []rune(fmt.Sprintf(format, args...))
	if len(text) > 500 { // a whole page pasted into the name
		text = append(text[:500], '…')
	}
	if issue := (Issue{Row: row, Column: column, Text: string(text)}); !slices.Contains(g.issues, issue) {
		g.issues = append(g.issues, issue)
	}
}

var (
	// what Excel leaves in a CSV after it turned "6-7" into a date
	csvDateRe = regexp.MustCompile(`(?i)^(\d{1,2}-(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)|(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)-\d{2})$`)
	// and after it shortened a long code
	csvLongRe  = regexp.MustCompile(`(?i)^\d(\.\d+)?e\+\d+$`)
	lostTextRe = regexp.MustCompile(`\?{3,}|\x{FFFD}`)
	totalRe    = regexp.MustCompile(`(?i)^(grand |sub ?)?totals?:?$`)
)

// flaw words what the spreadsheet program did to a cell, or "".
func flaw(c sheet.Cell, typed bool) string {
	switch {
	case c.Text == "":
		return ""
	case c.Flaw == sheet.Error:
		return fmt.Sprintf("this cell shows an Excel error (%s). Type the value itself", c.Text)
	case c.Flaw == sheet.Date && !typed:
		return fmt.Sprintf("this cell is a date (%s), not a number. Type the number itself", c.Text)
	case c.Flaw == sheet.Date || typed && csvDateRe.MatchString(c.Text):
		return fmt.Sprintf("Excel turned this into a date (%s). Type it again with ' in front, like '6-7", c.Text)
	case c.Flaw == sheet.Long || typed && csvLongRe.MatchString(c.Text):
		return "Excel shortened this long number. Type it again with ' in front, so it stays as you typed it"
	case typed && lostTextRe.MatchString(c.Text):
		return "the letters were lost when this was saved as CSV. Save the sheet as an Excel file (.xlsx) and upload that"
	}
	return ""
}

var blankRe = regexp.MustCompile(`(?i)^([-–—.]+|n/?a|nil)$`)

// filledIn is the cell, or a blank one when it only says there is nothing.
func filledIn(c sheet.Cell) sheet.Cell {
	if c.Flaw == "" && blankRe.MatchString(c.Text) {
		return sheet.Cell{}
	}
	return c
}

// groupRows gathers the rows of each product: the same item code, else the
// same name. A row with neither, straight under a product and with a size or
// colour of its own, is one more version of the product above it.
func groupRows(tab sheet.Tab, head *importHead) []*importGroup {
	var rows []importRow
	for _, r := range tab.Rows[head.at+1:] {
		row := importRow{n: r.N, cells: map[string]sheet.Cell{}}
		filled := false
		for col, at := range head.cols {
			if c := filledIn(r.At(at)); c.Text != "" {
				row.cells[col], filled = c, true
			}
		}
		for _, at := range head.groupAt {
			c := filledIn(r.At(at))
			row.options, filled = append(row.options, c), filled || c.Text != ""
		}
		if filled { // a row with only a serial number is still blank
			rows = append(rows, row)
		}
	}

	byKey := map[string]*importGroup{}
	codesOf := map[string][]*importGroup{} // name → groups with a code
	open := func(key, code, name string) *importGroup {
		g := byKey[key]
		if g == nil {
			g = &importGroup{key: key, code: code, name: name}
			byKey[key] = g
		}
		return g
	}
	clean := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	// coded rows first, so a row that only repeats the name finds its product
	for _, r := range rows {
		if code := clean(r.text(colCode)); code != "" {
			name := clean(r.text(colName))
			key := "code:" + sameText(code)
			fresh := byKey[key] == nil
			g := open(key, code, name)
			if g.name == "" {
				g.name = name
			}
			if n := sameText(name); n != "" && (fresh || !slices.Contains(codesOf[n], g)) {
				codesOf[n] = append(codesOf[n], g)
			}
		}
	}
	var groups []*importGroup
	var above *importGroup
	aboveRow := 0
	for _, r := range rows {
		code, name := clean(r.text(colCode)), clean(r.text(colName))
		var g *importGroup
		switch {
		case code != "":
			g = byKey["code:"+sameText(code)]
		case name != "":
			coded := codesOf[sameText(name)]
			switch len(coded) {
			case 0:
				g = open("name:"+sameText(name), "", name)
			case 1:
				g = coded[0]
			default:
				g = open("name:"+sameText(name), "", name)
				g.add(r.n, head.titles[colCode], "%q is in this sheet with %d different item codes. Write the item code in this row too", name, len(coded))
			}
		case r.hasOption() && above != nil && aboveRow == r.n-1:
			g = above
		default:
			g = &importGroup{key: "row:" + strconv.Itoa(r.n)}
			what := head.titles[colName]
			if what == "" {
				what = head.titles[colCode]
			}
			g.add(r.n, what, "the name is missing")
		}
		if len(g.rows) == 0 {
			groups = append(groups, g)
		}
		g.rows = append(g.rows, r)
		above, aboveRow = g, r.n
	}
	return groups
}

// single is a value every row of a product shares: the first one written.
// Rows that say different things are the seller's to settle, never ours.
func (g *importGroup) single(col, title string, same func(a, b string) bool) (cell sheet.Cell, row int) {
	for _, r := range g.rows {
		c := r.cells[col]
		if c.Text == "" {
			continue
		}
		if cell.Text == "" {
			cell, row = c, r.n
		} else if !same(c.Text, cell.Text) {
			g.add(r.n, title, "row %d says something else for the same product. Write the same in both, or leave this one empty", row)
		}
	}
	return cell, row
}

// digits writes Hindi, Gujarati, Tamil… numerals as 0-9.
func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 0x0900 && r <= 0x0DFF && unicode.IsDigit(r) {
			return '0' + (r-0x0900)%0x80 - 0x66
		}
		return r
	}, s)
}

var (
	plainNumberRe = regexp.MustCompile(`^\d+(\.\d+)?$`)
	// 1,499 and 1,49,900 and 149,900: the last group has three digits
	groupedRe  = regexp.MustCompile(`^\d{1,3}(,\d{2,3})*,\d{3}(\.\d+)?$`)
	currencyRe = regexp.MustCompile(`(?i)^(₹|\?|rs\.?|inr|rupees?)\s*|\s*(/-|/=|₹|rs\.?|inr|rupees?|only)$`)
	piecesRe   = regexp.MustCompile(`(?i)\s*(pcs?|pieces?|nos?|units?|left)\.?$`)
)

// amount reads a price the ways sellers write one: 1499, ₹1,499, Rs. 1499/-.
// Anything that is not clearly one amount is refused, never rounded or guessed.
func amount(text string) (int, error) {
	s := strings.TrimSpace(digits(text))
	for range 3 { // "Rs 1499/- only"
		s = strings.TrimSpace(currencyRe.ReplaceAllString(s, ""))
	}
	if strings.HasPrefix(s, "-") {
		return 0, errors.New("a price can't be less than 0")
	}
	if groupedRe.MatchString(s) {
		s = strings.ReplaceAll(s, ",", "")
	}
	if !plainNumberRe.MatchString(s) {
		return 0, fmt.Errorf("%q is not one clear amount. Write only the number, like 1499", short(text))
	}
	rupees, paise, _ := strings.Cut(s, ".")
	if paise = strings.TrimRight(paise, "0"); len(paise) > 2 {
		return 0, fmt.Errorf("%s has more than 2 digits after the point. Write it like 1499 or 1499.50", short(text))
	}
	if rupees = strings.TrimLeft(rupees, "0"); len(rupees) > 9 {
		return 0, errors.New("a price can be up to ₹2 crore")
	}
	n, _ := strconv.Atoi("0" + rupees)
	p, _ := strconv.Atoi((paise + "00")[:2])
	if n = n*100 + p; n > httpx.MaxMoney {
		return 0, errors.New("a price can be up to ₹2 crore")
	}
	return n, nil
}

var yesNo = map[string]bool{
	"yes": true, "y": true, "true": true, "instock": true, "available": true, "in": true, "haan": true, "ha": true, "हाँ": true, "हां": true,
	"no": false, "n": false, "false": false, "outofstock": false, "soldout": false, "out": false, "notavailable": false, "unavailable": false, "nahi": false, "नहीं": false,
}

// stockOf reads the Stock column: a count, or yes / no when pieces are not counted.
func stockOf(text string) (qty *int, in *bool, err error) {
	if v, ok := yesNo[letters(text)]; ok {
		return nil, &v, nil
	}
	s := strings.TrimSpace(piecesRe.ReplaceAllString(strings.TrimSpace(digits(text)), ""))
	if groupedRe.MatchString(s) {
		s = strings.ReplaceAll(s, ",", "")
	}
	if whole, rest, ok := strings.Cut(s, "."); ok && strings.Trim(rest, "0") == "" {
		s = whole
	}
	n, err := strconv.Atoi(s)
	if err != nil || strings.ContainsAny(s, "+-") {
		return nil, nil, fmt.Errorf("%q is not a number of pieces. Write a whole number like 12, or yes or no", short(text))
	}
	if n > maxStock {
		return nil, nil, errors.New("stock can be up to 10 lakh pieces")
	}
	return &n, nil, nil
}

// short keeps a quoted cell readable in a message.
func short(s string) string {
	if r := []rune(oneLine(s)); len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return oneLine(s)
}

// splitList is the several values of one cell: "S, M, L". A cell that is
// already one of the known values stays whole ("Red, white and blue"). It stops
// once there are more than a product can have: the caller refuses those.
func splitList(text string, known func(string) (string, bool)) []string {
	if known != nil {
		if v, ok := known(text); ok {
			return []string{v}
		}
	}
	var out []string
	for _, v := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ';' || r == '|' || r == '\n' || r == '،' }) {
		v = oneLine(v)
		if v != "" && !slices.ContainsFunc(out, func(x string) bool { return strings.EqualFold(x, v) }) {
			if out = append(out, v); len(out) > maxVariants {
				break
			}
		}
	}
	return out
}

// questionsOf reads "Event date*, Venue": a star means the assistant must ask.
// Lines, semicolons or bars split them; commas only when nothing else does.
func questionsOf(text string) []Question {
	seps := "\n;|"
	if !strings.ContainsAny(text, seps) {
		seps = ","
	}
	out := []Question{}
	for _, v := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(seps, r) }) {
		label := oneLine(v)
		must := strings.HasSuffix(label, "*")
		if label = strings.TrimSpace(strings.TrimRight(label, "* ")); label != "" {
			out = append(out, Question{Label: label, Required: must})
		}
	}
	return out
}

func questionText(ask []Question) string {
	labels := make([]string, len(ask))
	for i, q := range ask {
		if labels[i] = q.Label; q.Required {
			labels[i] += "*"
		}
	}
	return strings.Join(labels, "; ")
}

var priceTypes = map[string]string{
	"fixed": PriceFixed, "fixedprice": PriceFixed,
	"from": PriceFrom, "startingfrom": PriceFrom, "startsfrom": PriceFrom, "startingat": PriceFrom, "startsat": PriceFrom, "starting": PriceFrom,
	"onrequest": PriceQuote, "request": PriceQuote, "quote": PriceQuote, "priceonrequest": PriceQuote, "askforprice": PriceQuote,
}

var priceTypeNames = map[string]string{PriceFixed: "Fixed price", PriceFrom: "Starting from", PriceQuote: "On request"}

// linksOf reads the photo links of one cell. bad is the first thing in it that
// is not a link. A comma only splits before the next link: many photo links
// have commas inside.
func linksOf(text string) (links []string, bad string) {
	for _, start := range []string{"http://", "https://", "/uploads/"} {
		text = strings.ReplaceAll(strings.ReplaceAll(text, ","+start, " "+start), ";"+start, " "+start)
	}
	seen := map[string]bool{}
	for _, l := range strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || r == '|' }) {
		if l = strings.Trim(l, ",;"); l == "" {
			continue
		}
		if !strings.HasPrefix(l, "https://") && !strings.HasPrefix(l, "http://") && !strings.HasPrefix(l, "/uploads/") || len(l) > 2000 {
			return nil, short(l)
		}
		if !seen[l] {
			seen[l] = true
			links = append(links, l)
		}
	}
	return links, ""
}

func gstOf(text string) (int, error) {
	s := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(digits(text)), "% "))
	f, err := strconv.ParseFloat(s, 64)
	if err == nil && f > 0 && f < 1 {
		f *= 100 // a percent cell: 5% is kept as 0.05
	}
	rate := int(f + 0.5)
	if err != nil || f-float64(rate) > 1e-6 || float64(rate)-f > 1e-6 || !slices.Contains([]int{0, 3, 5, 12, 18, 28, 40}, rate) {
		return 0, fmt.Errorf("%q is not a GST rate. Use 0, 3, 5, 12, 18, 28 or 40", short(text))
	}
	return rate, nil
}

func stockText(qty int, in bool) string {
	switch {
	case !in && qty > 0:
		return fmt.Sprintf("Switched off (%d pieces)", qty)
	case !in:
		return "Sold out"
	case qty < 0:
		return "In stock, not counted"
	case qty == 1:
		return "1 piece"
	}
	return fmt.Sprintf("%d pieces", qty)
}

func moneyText(paise int) string {
	if paise == 0 {
		return ""
	}
	return notify.Rupees(paise)
}
