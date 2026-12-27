package product

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"carthedge/internal/secure"
	"carthedge/internal/sheet"
)

// plan reads a CSV against a store and says, per product, what would happen.
func plan(t *testing.T, csv string, saved ...Product) []ImportItem {
	t.Helper()
	return planWith(t, csv, false, saved...)
}

func planWith(t *testing.T, csv string, keepStock bool, saved ...Product) []ImportItem {
	t.Helper()
	p, err := planSheet([]byte(csv), catalog{sells: "products", saved: saved, ownFiles: "https://shop.test/uploads/abc/"}, keepStock)
	if err != nil {
		t.Fatalf("%v\n%s", err, csv)
	}
	return p.Items
}

func changes(it ImportItem) string {
	out := []string{}
	for _, c := range it.Changes {
		s := c.Field + ": " + c.To
		if c.From != "" {
			s = c.Field + ": " + c.From + " > " + c.To
		}
		out = append(out, s)
	}
	return strings.Join(out, "; ")
}

func issues(it ImportItem) string {
	out := []string{}
	for _, i := range it.Issues {
		out = append(out, fmt.Sprintf("%d %s: %s", i.Row, i.Column, i.Text))
	}
	return strings.Join(out, "; ")
}

func ptr[T any](v T) *T { return &v }

func savedKurti() Product { // Cotton Kurti as it is saved: two sizes, two colours, one combination not made
	return Product{ID: "p1", Name: "Cotton Kurti", Sku: "KUR01", Category: "Kurtis", Description: "Soft", Price: 89900, ComparePrice: 129900,
		ResellerPrice: 74900, Images: []string{"https://shop.test/uploads/abc/1.jpg"}, InStock: true, StockQty: Untracked, GstRate: -1,
		Kind: KindProduct, PriceKind: PriceFixed,
		Options: []Option{{Name: "Size", Values: []OptionValue{{Name: "S"}, {Name: "M"}}}, {Name: "Colour", Values: []OptionValue{{Name: "Pink", Images: []string{"https://shop.test/uploads/abc/1.jpg"}}, {Name: "Blue"}}}},
		Variants: []Variant{
			{ID: "v1", Name: "S / Pink", Options: []string{"S", "Pink"}, InStock: ptr(true), StockQty: ptr(5)},
			{ID: "v2", Name: "M / Pink", Options: []string{"M", "Pink"}, InStock: ptr(false), StockQty: ptr(0)},
			{ID: "v3", Name: "S / Blue", Options: []string{"S", "Blue"}, Price: 94900, InStock: ptr(true), StockQty: ptr(-1)},
		}}
}

func jhumka() Product {
	return Product{ID: "p2", Name: "Oxidised Jhumka", Sku: "JHU01", Category: "Jewellery", Price: 34900, ComparePrice: 49900, Images: []string{},
		InStock: true, StockQty: 25, GstRate: -1, Kind: KindProduct, PriceKind: PriceFixed, Options: []Option{}, Variants: []Variant{}}
}

func TestImportReadsGoodSheets(t *testing.T) {
	for name, c := range map[string]struct{ csv, want string }{
		"any column order": {"Price,Product name\n₹ 1\u00a0,Mug\n", "Mug ₹1 []"},
		"our template": {"Product name *,Item code,Category,Price *,Old price,Size,Colour,Stock,Description,Photos,Reseller price\n" +
			"Kurti,K1,Kurtis,899,1299,S,Pink,5,Soft,,749\nKurti,K1,Kurtis,949,1299,M,Pink,0,,,749\n",
			"Kurti ₹899 to ₹949 [Category: Kurtis; S / Pink: ₹899, 5 pieces; M / Pink: ₹949, Sold out; Old price: ₹1,299; Reseller price: ₹749; Description: Soft]"},
		"title rows above": {"My shop price list,,\n,,\nItem,Rate,Qty\nMug,\"1,499.50\",12 pcs\n", "Mug ₹1,499.50 [Stock: 12 pieces]"},
		"old sheet names":  {"name,description,category,price,resellerPrice,sku,inStock\nMug,,,499,,M1,no\n", "Mug ₹499 [Stock: Sold out]"},
		"rows with only the size go with the product above": {"Name,Price,Size,Stock\nTee,499,S,1\n,,M,2\n,,L,3\n",
			"Tee ₹499 [S: ₹499, 1 piece; M: ₹499, 2 pieces; L: ₹499, 3 pieces]"},
		"a list in one cell": {"Name,Price,Size,Colour,Stock\nTee,499,\"S, M\",Pink | Blue,yes\n",
			"Tee ₹499 [S / Pink: ₹499, In stock, not counted; M / Pink: ₹499, In stock, not counted; S / Blue: ₹499, In stock, not counted; M / Blue: ₹499, In stock, not counted]"},
		"spelling of a colour differs": {"Name,Price,Colour,Size\nTee,499,Pink,S\ntee ,499,pink,M\n", "Tee ₹499 [Pink / S: ₹499, In stock, not counted; Pink / M: ₹499, In stock, not counted]"},
		"named option":                 {"Name,Price,Option: Material\nRing,499,Silver\nRing,899,Gold\n", "Ring ₹499 to ₹899 [Silver: ₹499, In stock, not counted; Gold: ₹899, In stock, not counted]"},
		"amounts":                      {"Name,Price,MRP,Old price\nMug,Rs. 1499/- only,₹2000,\"1,49,900\"\n", "Mug ₹1,499 [Old price: ₹1,49,900; MRP: ₹2,000]"},
		"hindi headings and digits":    {"नाम,कीमत,स्टॉक\nकुर्ती,४९९,१२\n", "कुर्ती ₹499 [Stock: 12 pieces]"},
		"nothing written":              {"Name,Price,Old price,Category,Stock\nMug,499,-,N/A,\n", "Mug ₹499 []"},
		"lost rupee sign":              {"Name,Price\nMug,?1499\n", "Mug ₹1,499 []"},
		"tax and label": {"Name,Price,HSN,GST,Country of origin,Made or packed by\nMug,499,6912,12%,India,Clay Co\n",
			"Mug ₹499 [HSN code: 6912; GST rate: 12%; Country of origin: India; Made or packed by: Clay Co]"},
		"gst cell kept as a fraction": {"Name,Price,GST rate\nMug,499,0.05\n", "Mug ₹499 [GST rate: 5%]"},
		"two designs, same name and sizes": {"Name,Code,Price,Size\nKurti,K1,499,\"S, M\"\nKurti,K2,599,\"S, M\"\n",
			"Kurti ₹499 [S: ₹499, In stock, not counted; M: ₹499, In stock, not counted]\nKurti ₹599 [S: ₹599, In stock, not counted; M: ₹599, In stock, not counted]"},
		"service sheet": {"Service name,Price type,Price,Per,Questions to ask\nMakeup,Fixed price,15000,person,Date*; Venue\nDecor,Starting from,5000,,\nPhotos,On request,,,\nMehndi,,On request,,\n",
			"Makeup ₹15,000 per person [Per: per person; Questions to ask: Date*; Venue]\nDecor From ₹5,000 [Price type: Starting from]\nPhotos Price on request [Price type: On request]\nMehndi Price on request [Price type: On request]"},
	} {
		var got []string
		for _, it := range plan(t, c.csv) {
			if it.Action != ActionNew {
				t.Errorf("%s: %s is %q: %s", name, it.Name, it.Action, issues(it))
			}
			got = append(got, fmt.Sprintf("%s %s [%s]", it.Name, it.Price, changes(it)))
		}
		if g := strings.Join(got, "\n"); g != c.want {
			t.Errorf("%s:\n got %s\nwant %s", name, g, c.want)
		}
	}
}

// Whatever is unclear is left out with a reason, never guessed.
func TestImportStopsUnclearRows(t *testing.T) {
	long := strings.Repeat("x", 201)
	for name, c := range map[string]struct{ csv, want string }{
		"no price":                       {"Name,Price\nMug,\n", "2 Price: the price is missing"},
		"no price column":                {"Name,Category\nMug,Home\n", "add one"},
		"price 0":                        {"Name,Price\nMug,0\n", "more than 0"},
		"negative price":                 {"Name,Price\nMug,-5\n", "less than 0"},
		"price in words":                 {"Name,Price\nMug,five hundred\n", "not one clear amount"},
		"price range":                    {"Name,Price\nMug,499-899\n", "not one clear amount"},
		"two prices":                     {"Name,Price\nMug,499/599\n", "not one clear amount"},
		"price with + ":                  {"Name,Price\nMug,499+\n", "not one clear amount"},
		"european amount":                {"Name,Price\nMug,\"1.499,00\"\n", "not one clear amount"},
		"bad grouping":                   {"Name,Price\nMug,\"14,99\"\n", "not one clear amount"},
		"k for thousand":                 {"Name,Price\nMug,2k\n", "not one clear amount"},
		"three decimals":                 {"Name,Price\nMug,499.999\n", "2 digits after the point"},
		"huge price":                     {"Name,Price\nMug,99999999999999999999\n", "₹2 crore"},
		"over 2 crore":                   {"Name,Price\nMug,20000001\n", "₹2 crore"},
		"scientific price":               {"Name,Price\nMug,1.5E+3\n", "not one clear amount"},
		"excel error":                    {"Name,Price\nMug,#REF!\n", "Excel error"},
		"no name":                        {"Name,Price\n,499\n", "2 Name: the name is missing"},
		"short name":                     {"Name,Price\nM,499\n", "too short"},
		"long name":                      {"Name,Price\n" + long + ",499\n", "201 characters"},
		"lost letters":                   {"Name,Price\n??????,499\n", "letters were lost"},
		"total row":                      {"Name,Price\nTotal,4990\n", "total of your sheet"},
		"old price lower":                {"Name,Price,Old price\nMug,499,399\n", "must be more than the price"},
		"price over mrp":                 {"Name,Price,MRP\nMug,499,399\n", "more than the MRP"},
		"size price over mrp":            {"Name,Price,MRP,Size\nMug,499,500,S\nMug,599,500,M\n", "more than the MRP"},
		"stock in words":                 {"Name,Price,Stock\nMug,499,few\n", "not a number of pieces"},
		"half a piece":                   {"Name,Price,Stock\nMug,499,2.5\n", "not a number of pieces"},
		"negative stock":                 {"Name,Price,Stock\nMug,499,-3\n", "not a number of pieces"},
		"stock range":                    {"Name,Price,Stock\nMug,499,10-20\n", "not a number of pieces"},
		"huge stock":                     {"Name,Price,Stock\nMug,499,1000001\n", "10 lakh"},
		"stock says two things":          {"Name,Price,Stock,Available\nMug,499,0,yes\n", "different things"},
		"stock for several sizes":        {"Name,Price,Size,Stock\nMug,499,\"S, M\",10\n", "not clear how many of each"},
		"size became a date":             {"Name,Price,Size\nFrock,499,06-Jul\n", "turned this into a date"},
		"code was shortened":             {"Name,Price,Item code\nFrock,499,8.90123E+12\n", "shortened this long number"},
		"size missing in one row":        {"Name,Price,Size\nTee,499,S\nTee,499,\n", "3 Size: the size is missing"},
		"same size twice":                {"Name,Price,Size\nTee,499,S\nTee,599,s\n", "already in row 2"},
		"same product twice":             {"Name,Price\nTee,499\nTee,599\n", "also in row 2"},
		"one code, two products":         {"Name,Item code,Price\nTee,K1,499\nMug,K1,599\n", "K1 is the item code of \"Tee\" too"},
		"a code for every size":          {"Name,Item code,Price,Size\nTee,T-S,499,S\nTee,T-M,499,M\n", "use one item code for all of them"},
		"price missing among several":    {"Name,Price,Size\nTee,499,S\nTee,599,M\nTee,,L\n", "4 Price: the price is missing"},
		"category differs":               {"Name,Price,Size,Category\nTee,499,S,Tops\nTee,499,M,Shirts\n", "row 2 says something else"},
		"four kinds of choices":          {"Name,Price,Size,Colour,Storage,Flavour\nTee,499,S,Red,64,Mint\n", "up to 3 kinds"},
		"too many choices":               {"Name,Price,Size\nTee,499," + `"` + strings.Join(numbers(31), ",") + `"` + "\n", "up to 30 choices"},
		"too many versions":              {"Name,Price,Size,Colour\nTee,499," + `"` + strings.Join(numbers(20), ",") + `","` + strings.Join(numbers(20), ",") + `"` + "\n", "more than 100 versions"},
		"long size":                      {"Name,Price,Size\nTee,499," + strings.Repeat("x", 41) + "\n", "too long"},
		"photo is not a link":            {"Name,Price,Photos\nTee,499,IMG_2031.jpg\n", "not a link"},
		"photo is a script":              {"Name,Price,Photos\nTee,499,javascript:alert(1)\n", "not a link"},
		"wrong gst":                      {"Name,Price,GST\nTee,499,15\n", "not a GST rate"},
		"wrong hsn":                      {"Name,Price,HSN\nTee,499,12\n", "4, 6 or 8 digits"},
		"unknown price type":             {"Service name,Price,Price type\nMakeup,499,Cheap\n", "not a price type"},
		"on request with a price":        {"Service name,Price,Price type\nMakeup,499,On request\n", "Keep one of them"},
		"too many questions":             {"Service name,Price,Questions to ask\nMakeup,499,aa;bb;cc;dd;ee;ff;gg;hh;ii\n", "up to 8"},
		"service without a price":        {"Service name,Price type\nMakeup,Fixed price\n", "price is missing"},
		"a code nobody has, and no name": {"Item code,Stock\nZZZ,5\n", "no product in your store has the item code ZZZ"},
	} {
		items := plan(t, c.csv)
		var all []string
		for _, it := range items {
			if it.Action == ActionProblem {
				if len(it.Issues) == 0 || len(it.Changes) > 0 || len(it.Links) > 0 {
					t.Errorf("%s: a problem without its reason, or with changes: %+v", name, it)
				}
				all = append(all, issues(it))
			}
		}
		if got := strings.Join(all, "\n"); !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want it to mention %q (%s %+v)", name, got, c.want, items[0].Action, items[0].input)
		}
	}
}

func numbers(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprint(i + 1)
	}
	return out
}

func TestImportRefusesSheets(t *testing.T) {
	template, err := Template(KindProduct)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		data []byte
		want string
	}{
		"no headings":         {[]byte("Mug,499\nTee,599\n"), "headings were not found"},
		"nothing under them":  {[]byte("Name,Price\n"), "no products under them"},
		"two price columns":   {[]byte("Name,Price,Selling price\nMug,1,2\n"), "Price and Selling price"},
		"two size columns":    {[]byte("Name,Price,Size,Sizes\nMug,1,2,3\n"), "two columns mean the same thing"},
		"the template itself": {template, "\"Products\" tab is empty"},
		"too many products":   {[]byte("Name,Price\n" + manyRows(maxImport+1)), "2001 products"},
	} {
		if p, err := planSheet(c.data, catalog{}, false); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v %v, want %q", name, p, err, c.want)
		}
	}
}

// Small files built to keep the server busy or eat its memory. Before the
// limits each of these ran for minutes or took over a gigabyte.
func TestImportSurvivesHostileSheets(t *testing.T) {
	xlsx := func(tabs int, cells, shared string) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for name, v := range map[string]string{
			"xl/workbook.xml":            `<workbook><sheets>` + strings.Repeat(`<sheet name="a" id="r1"/>`, tabs) + `</sheets></workbook>`,
			"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="r1" Target="worksheets/sheet1.xml"/></Relationships>`,
			"xl/sharedStrings.xml":       `<sst><si><t>` + shared + `</t></si></sst>`,
			"xl/worksheets/sheet1.xml":   `<worksheet><sheetData><row><c t="str"><v>Name</v></c><c t="str"><v>Price</v></c></row>` + cells + `</worksheet>`,
		} {
			w, _ := zw.Create(name)
			w.Write([]byte(v))
		}
		zw.Close()
		return buf.Bytes()
	}
	csv := func(head string, n int, row func(i int) string) []byte {
		var b strings.Builder
		b.WriteString(head + "\n")
		for i := range n {
			b.WriteString(row(i) + "\n")
		}
		return []byte(b.String())
	}
	ones := strings.Repeat(`<row>`+strings.Repeat(`<c><v>1</v></c>`, 60)+`</row>`, 9000)
	for name, c := range map[string]struct {
		data []byte
		want string // in the refusal, or in the first problem
	}{
		"one tab listed 2000 times": {xlsx(2000, ones+`</sheetData>`, ""), "more than 50 tabs"},
		"one tab listed 50 times":   {xlsx(50, ones+`</sheetData>`, ""), "too big"},
		"one long text everywhere":  {xlsx(1, strings.Repeat(`<row>`+strings.Repeat(`<c t="s"><v>0</v></c>`, 90)+`</row>`, 9000)+`</sheetData>`, strings.Repeat("x ", 5<<20)), "too big"},
		"merged ten thousand times": {xlsx(1, strings.Repeat(`<row><c><v>1</v></c><c><v>2</v></c></row>`, 9000)+`</sheetData>`+strings.Repeat(`<mergeCell ref="A2:A9000"/>`, 10_000), ""), "too big"},
		"every cell wrong": {csv("Name,Category,Price,Old price,MRP,Stock,Size,HSN", 9000, func(i int) string {
			return strings.ReplaceAll("K,c#,p#,o#,m#,s#,#,h#", "#", fmt.Sprint(i))
		}), "says something else"},
		"nine thousand sizes":     {csv("Name,Price,Size,Colour", 9000, func(i int) string { return fmt.Sprintf("K,10,s%d,c%d", i, i) }), "up to 30 choices"},
		"400,000 sizes in a cell": {csv("Name,Price,Size", 1, func(int) string { return `K,10,"` + manyRows(400_000) + `"` }), "more than 100 versions"},
		"a name of 3 MB":          {csv("Name,Price", 1, func(int) string { return strings.Repeat("n", 3<<20) + ",10" }), "Keep it under 200"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			p, err := planSheet(c.data, catalog{}, false)
			got := fmt.Sprint(err)
			if err == nil {
				got = issues(p.Items[0])
				if answer, _ := json.Marshal(p); len(answer) > 100_000 || len(p.Items[0].Issues) > maxIssues {
					t.Errorf("the answer is %d bytes, %d problems", len(answer), len(p.Items[0].Issues))
				}
			}
			if !strings.Contains(got, c.want) {
				t.Errorf("got %q, want %q", short(got), c.want)
			}
			if took := time.Since(start); took > 20*time.Second {
				t.Errorf("took %v", took)
			}
		})
	}
}

func manyRows(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "Mug %d,499\n", i)
	}
	return b.String()
}

func TestImportUpdatesOnlyWhatTheSheetSays(t *testing.T) {
	bare := jhumka()
	bare.Sku = ""
	off := jhumka()
	off.InStock = false
	soldOut := jhumka()
	soldOut.InStock, soldOut.StockQty = false, 0
	legacy := Product{ID: "p3", Name: "Tee", Price: 49900, InStock: true, StockQty: Untracked, GstRate: -1, Kind: KindProduct, PriceKind: PriceFixed,
		Options: []Option{{Name: "Option", Values: []OptionValue{{Name: "S"}, {Name: "M"}}}}, Variants: []Variant{{ID: "a", Name: "S", Options: []string{"S"}}, {ID: "b", Name: "M", Options: []string{"M"}}}}
	other := jhumka()
	other.ID, other.Sku = "p9", "JHU02"
	kurtiOff := savedKurti()
	kurtiOff.InStock = false
	service := Product{ID: "s1", Name: "Makeup", Price: 500000, Kind: KindService, PriceKind: PriceFrom, PriceUnit: "per person", InStock: true, StockQty: Untracked, GstRate: -1, Ask: []Question{{"Date", true}}}

	for name, c := range map[string]struct {
		csv, want string
		saved     Product
		more      []Product
	}{
		"same again":           {"Name,Item code,Category,Price,Old price,Stock\nOxidised Jhumka,JHU01,jewellery,349,499,25\n", "same", jhumka(), nil},
		"blank cells keep":     {"Name,Item code,Category,Price,Old price,Stock,Description\nOxidised Jhumka,JHU01,,399,,,\n", "update Price: ₹349 > ₹399", jhumka(), nil},
		"stock only":           {"Item code,Stock\njhu01,0\n", "update Stock: 25 pieces > Sold out", jhumka(), nil},
		"found by name":        {"Name,Price\noxidised  jhumka,299\n", "update Price: ₹349 > ₹299", jhumka(), nil},
		"gets its code":        {"Name,Item code\nOxidised Jhumka,J9\n", "update Item code: J9", bare, nil},
		"0 removes old price":  {"Item code,Old price\nJHU01,0\n", "update Old price: ₹499 > Removed", jhumka(), nil},
		"switched off stays":   {"Item code,Stock\nJHU01,no\n", "same", off, nil},
		"back on sale":         {"Item code,Stock\nJHU01,yes\n", "update Stock: Sold out > In stock, not counted", soldOut, nil},
		"price reaches old":    {"Item code,Price\nJHU01,499\n", "problem 2 Old price: the old price (₹499) must be more than the price (₹499)", jhumka(), nil},
		"unknown code":         {"Name,Item code,Price\nJhumka two,JHU77,299\n", "new ", jhumka(), nil},
		"same name, new code":  {"Name,Item code,Price\nOxidised Jhumka,JHU77,299\n", "new  (Your store already has a \"Oxidised Jhumka\" with the item code JHU01. This adds one more.)", jhumka(), nil},
		"which of two":         {"Name,Price\nOxidised Jhumka,299\n", "problem 2 Item code: 2 products in your store are called \"Oxidised Jhumka\". Add the item code, so the right one changes", jhumka(), []Product{other}},
		"a size's price":       {"Name,Size,Colour,Price\nCotton Kurti,S,Pink,799\n", "update S / Pink price: ₹899 > ₹799", savedKurti(), nil},
		"a size's stock":       {"Item code,Size,Colour,Stock\nKUR01,m,PINK,4\n", "update M / Pink stock: Sold out > 4 pieces", savedKurti(), nil},
		"a new size":           {"Item code,Size,Colour,Stock,Price\nKUR01,L,Pink,4,999\n", "update L / Pink: New: ₹999, 4 pieces", savedKurti(), nil},
		"color is colour":      {"Item code,Color,Size,Stock\nKUR01,Pink,S,5\n", "same", savedKurti(), nil},
		"whole product count":  {"Item code,Stock\nKUR01,50\n", "problem 2 Stock: \"Cotton Kurti\" comes in sizes or colours. Give each its own row to set its pieces", savedKurti(), nil},
		"price of one row":     {"Item code,Price\nKUR01,849\n", "update Price: ₹899 > ₹849 (S / Blue keeps its own price, ₹949.)", savedKurti(), nil},
		"other choices":        {"Item code,Size,Stock\nKUR01,S,5\n", "problem 2 : \"Cotton Kurti\" is saved with Size, Colour, and the sheet has Size. Use the same columns, or change the product in the app", savedKurti(), nil},
		"off, no for each":     {"Item code,Size,Colour,Stock\nKUR01,S,Pink,no\nKUR01,S,Blue,no\n", "same", kurtiOff, nil},
		"off, one comes back":  {"Item code,Size,Colour,Stock\nKUR01,S,Pink,5\n", "update S / Pink stock: Switched off (5 pieces) > 5 pieces", kurtiOff, nil},
		"list gets its name":   {"Name,Size,Stock\nTee,S,3\n", "update Choice name: Option > Size; S stock: In stock, not counted > 3 pieces", legacy, nil},
		"service found":        {"Service name,Price\nMakeup,6000\n", "update Price: ₹5,000 > ₹6,000", service, nil},
		"service same":         {"Service name,Price type,Price,Per,Questions to ask\nMakeup,starting from,5000,person,Date*\n", "same", service, nil},
		"service to request":   {"Service name,Price type,Price\nMakeup,On request,\n", "update Price type: Starting from > On request", service, nil},
		"service as a product": {"Product name,Price\nMakeup,600\n", "problem 2 Product name: \"Makeup\" is saved as a service in your store. Use another name, or change it in the app", service, nil},
	} {
		it := plan(t, c.csv, append([]Product{c.saved}, c.more...)...)[0]
		got := it.Action
		if d := changes(it); it.Action != ActionSame && it.Action != ActionProblem {
			got += " " + d
		}
		if it.Action == ActionProblem {
			got += " " + issues(it)
		}
		if len(it.Notes) > 0 {
			got += " (" + strings.Join(it.Notes, " ") + ")"
		}
		if got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, c.want)
		}
	}
}

func TestImportMergeKeepsTheRest(t *testing.T) {
	// one price goes below the product's own: only a full list of prices moves what the shop shows first
	in := plan(t, "Item code,Size,Colour,Price\nKUR01,S,Pink,799\n", savedKurti())[0].input
	if in.Price != 89900 || in.Variants[0].Price != 79900 || in.Variants[1].Price != 0 || in.Variants[2].Price != 94900 {
		t.Errorf("one price: base %d, %+v", in.Price, in.Variants)
	}
	in = plan(t, "Item code,Size,Colour,Price\nKUR01,S,Pink,799\nKUR01,M,Pink,799\nKUR01,S,Blue,949\n", savedKurti())[0].input
	if in.Price != 79900 || in.Variants[0].Price != 0 || in.Variants[1].Price != 0 || in.Variants[2].Price != 94900 {
		t.Errorf("all prices: base %d, %+v", in.Price, in.Variants)
	}
	// every size is sent back with its id, and the ones not in the sheet without stock, so it stays
	in = plan(t, "Item code,Size,Colour,Stock\nKUR01,S,Pink,2\n", savedKurti())[0].input
	if len(in.Variants) != 3 || in.Variants[2].ID != "v3" || in.Variants[2].StockQty != nil || in.Variants[2].InStock != nil || *in.Variants[0].StockQty != 2 {
		t.Errorf("stock: %+v", in.Variants)
	}
	if len(in.Images) != 1 || len(in.Options[1].Values[0].Images) != 1 {
		t.Errorf("photos were lost: %+v %+v", in.Images, in.Options)
	}
	if in.Description != "Soft" || in.ComparePrice != 129900 || in.ResellerPrice != 74900 {
		t.Errorf("product fields were lost: %+v", in)
	}
	// a sold-out product with one size back is on sale again
	k := savedKurti()
	k.InStock = false
	for i := range k.Variants {
		k.Variants[i].InStock, k.Variants[i].StockQty = ptr(false), ptr(0)
	}
	in = plan(t, "Item code,Size,Colour,Stock\nKUR01,S,Pink,2\n", k)[0].input
	if in.InStock == nil || !*in.InStock {
		t.Error("restocked product is still off sale")
	}
}

func TestImportKeepStock(t *testing.T) {
	csv := "Item code,Name,Price,Stock,Size,Colour\nJHU01,,299,3,,\nKUR01,,,1,S,Pink\nNEW1,Mug,99,7,,\n"
	items := planWith(t, csv, true, jhumka(), savedKurti())
	if got := changes(items[0]); got != "Price: ₹349 > ₹299" || items[0].input.StockQty != nil {
		t.Errorf("saved product: %s, %v", got, items[0].input.StockQty)
	}
	if items[1].Action != ActionSame {
		t.Errorf("saved size: %s %s", items[1].Action, changes(items[1]))
	}
	if q := items[2].input.StockQty; q == nil || *q != 7 {
		t.Error("a new product must still get its stock")
	}
	for _, c := range plan(t, csv, jhumka(), savedKurti())[0].Changes {
		if c.Stock != (c.Field == "Stock") {
			t.Errorf("stock mark on %+v", c)
		}
	}
}

func TestImportPhotos(t *testing.T) {
	a, b := "https://cdn.test/a.jpg?w=1,2", "https://cdn.test/b.jpg"
	it := plan(t, "Name,Price,Colour,Size,Photos\nTee,9,Red,S,\""+a+" "+b+"\"\nTee,9,Red,M,"+b+"\nTee,9,Blue,S,https://cdn.test/c.jpg\n")[0]
	if want := []PhotoLink{{URL: a, Choice: "Red"}, {URL: b, Choice: "Red"}, {URL: "https://cdn.test/c.jpg", Choice: "Blue"}}; !slices.Equal(it.Links, want) {
		t.Errorf("colour photos: %+v", it.Links)
	}
	if it := plan(t, "Name,Price,Colour,Photos\nTee,9,Red,"+b+"\nTee,9,Blue,\n")[0]; len(it.Links) != 1 || it.Links[0].Choice != "" {
		t.Errorf("one link belongs to the product: %+v", it.Links)
	}
	// uploaded once already, under the name of its link; ours; and already on the product
	j := jhumka()
	j.Images = []string{"https://shop.test/uploads/abc/" + secure.Fingerprint(b) + ".jpg", "https://shop.test/uploads/abc/9.jpg"}
	it = plan(t, "Item code,Photos\nJHU01,"+b+" https://shop.test/uploads/abc/9.jpg https://shop.test/uploads/abc/5.jpg\n", j)[0]
	if len(it.Links) != 1 || !it.Links[0].Ours || it.Photos != 2 {
		t.Errorf("known photos: %+v", it.Links)
	}

	// adding them keeps what is there, tags the colour, and never goes over the limit
	it = plan(t, "Item code,Stock\nKUR01,yes\n", savedKurti())[0]
	if it.Action != ActionSame || !slices.Equal(it.Choices, []string{"Pink", "Blue"}) {
		t.Fatalf("got %s %v", it.Action, it.Choices)
	}
	if it.withPhotos(nil) || it.withPhotos([]ImportPhoto{{URL: "https://shop.test/uploads/abc/1.jpg", Choice: "pink"}}) {
		t.Error("nothing new is not a change")
	}
	if !it.withPhotos([]ImportPhoto{{URL: "https://x/2.jpg", Choice: "BLUE"}, {URL: "https://x/3.jpg"}}) || len(it.input.Images) != 3 ||
		!slices.Equal(it.input.Options[1].Values[1].Images, []string{"https://x/2.jpg"}) || len(it.input.Variants) != 3 || it.input.Variants[0].StockQty != nil {
		t.Errorf("photos: %+v %+v", it.input.Images, it.input.Options)
	}
	if err := it.input.validate(); err != nil {
		t.Error(err)
	}
	var many []ImportPhoto
	for i := range 30 {
		many = append(many, ImportPhoto{URL: fmt.Sprintf("https://x/%d.jpg", i)})
	}
	it = plan(t, "Name,Price\nMug,99\n")[0]
	if it.withPhotos(many); len(it.input.Images) != maxPhotos {
		t.Errorf("got %d photos", len(it.input.Images))
	}
}

// Our own sheets must read back as nothing to do, and the example as good rows.
func TestTemplateAndExportRoundTrip(t *testing.T) {
	quote := Product{ID: "s2", Name: "Photography", Kind: KindService, PriceKind: PriceQuote, InStock: false, StockQty: Untracked, GstRate: 18, Images: []string{}, Ask: []Question{{"City", true}, {"Days", false}}}
	makeup := Product{ID: "s1", Name: "Makeup", Price: 500000, Kind: KindService, PriceKind: PriceFrom, PriceUnit: "per person", InStock: true, StockQty: Untracked, GstRate: -1,
		Options:  []Option{{Name: "Look", Values: []OptionValue{{Name: "Party"}, {Name: "Bridal"}}}},
		Variants: []Variant{{ID: "a", Name: "Party", Options: []string{"Party"}}, {ID: "b", Name: "Bridal", Options: []string{"Bridal"}, Price: 1500000}}}
	odd := jhumka()
	odd.ID, odd.Sku, odd.Name, odd.Description, odd.HSN, odd.GstRate, odd.MRP = "p4", "", "6-7  \"odd\" <b> कुर्ती", "=1+1\nline two  \n", "6912", 5, 99950
	odd.Price, odd.ComparePrice, odd.InStock = 34950, 0, false
	comma := savedKurti()
	comma.ID, comma.Sku, comma.Name, comma.InStock = "p5", "007", "Comma", false
	comma.Options = []Option{{Name: "Material", Values: []OptionValue{{Name: "Silk, cotton"}, {Name: "6-7"}}}}
	comma.Variants = []Variant{{ID: "x", Name: "Silk, cotton", Options: []string{"Silk, cotton"}, InStock: ptr(true), StockQty: ptr(3)}, {ID: "y", Name: "6-7", Options: []string{"6-7"}, InStock: ptr(false), StockQty: ptr(2)}}
	products, services := []Product{savedKurti(), jhumka(), odd, comma}, []Product{makeup, quote}
	for name, c := range map[string]struct {
		out   sheet.Out
		saved []Product
	}{"products": {productSheet(products), products}, "services": {serviceSheet(services), services}} {
		data, err := sheet.Write([]sheet.Out{c.out})
		if err != nil {
			t.Fatal(err)
		}
		p, err := planSheet(data, catalog{saved: c.saved}, false)
		if err != nil {
			t.Fatal(name, err)
		}
		if len(p.Items) != len(c.saved) || len(p.Ignored) > 0 {
			t.Errorf("%s: %d items, ignored %v", name, len(p.Items), p.Ignored)
		}
		for _, it := range p.Items {
			if it.Action != ActionSame || len(it.Links) > 0 {
				t.Errorf("%s: %s: %s [%s] %s %v", name, it.Name, it.Action, changes(it), issues(it), it.Links)
			}
		}
	}

	for _, kind := range []string{KindProduct, KindService} {
		data, err := Template(kind)
		if err != nil {
			t.Fatal(err)
		}
		tabs, err := sheet.Read(data)
		if err != nil || len(tabs) != 3 {
			t.Fatal(err, len(tabs))
		}
		// a seller who types the example into the first tab
		copied := sheet.Tab{Name: tabs[0].Name, Rows: tabs[1].Rows}
		_, head, _, err := pickTab([]sheet.Tab{copied, tabs[1], tabs[2]})
		if err != nil || head.kind != kind || len(head.ignored) > 0 {
			t.Fatalf("%s: %v %+v", kind, err, head)
		}
		p := importPlan{head: head, kind: kind, store: indexStore(nil), taken: map[string]*importGroup{}}
		groups := groupRows(copied, head)
		if len(groups) != 3 {
			t.Errorf("%s example has %d items", kind, len(groups))
		}
		for _, g := range groups {
			if it := p.item(g); it.Action != ActionNew || len(it.Notes) > 0 {
				t.Errorf("%s: %s %s %v", it.Name, it.Action, issues(it), it.Notes)
			}
		}
	}
}

// Junk never crashes it, and what it accepts is always something the store can save.
func FuzzPlanSheet(f *testing.F) {
	f.Add("Name,Item code,Price,Size,Colour,Stock,Photos\nCotton Kurti,KUR01,499,S,Pink,5,https://a/b.jpg\n,,,M,,yes,\n")
	f.Add("Service name,Price type,Price,Per,Questions to ask,Option: Look\nMakeup,From,₹5,person,a*;b,x\n")
	f.Add("Item code,Price,Old price,MRP,GST,HSN,Stock,Available\nJHU01,1,2,3,5,1234,no,no\n")
	f.Fuzz(func(t *testing.T, csv string) {
		saved := []Product{savedKurti(), jhumka()}
		p, err := planSheet([]byte(csv), catalog{saved: saved}, false)
		if err != nil {
			return
		}
		for _, it := range p.Items {
			switch it.Action {
			case ActionProblem:
				if len(it.Issues) == 0 {
					t.Fatalf("a problem without a reason: %+v", it)
				}
			case ActionNew, ActionUpdate, ActionSame:
				in := it.input
				if it.stored != nil && len(in.Variants) > 0 && len(in.Variants) < len(it.stored.Variants) {
					t.Fatalf("sizes were lost: %+v", in.Variants)
				}
				if err := in.validate(); err != nil {
					t.Fatalf("accepted but cannot be saved: %v\n%+v", err, it)
				}
				if in.PriceKind != PriceQuote && in.Price <= 0 {
					t.Fatalf("no price: %+v", in)
				}
			default:
				t.Fatalf("no action: %+v", it)
			}
		}
	})
}
