package product

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"carthedge/internal/sheet"
)

// The columns of the sheets we hand out. The reader finds columns by name, so
// a seller may move, rename within reason, or delete any but the required ones.
var productColumns = []sheet.Column{
	{Title: "Product name", Width: 30, Required: true, Hint: "One row for one product. If it has sizes or colours, one row for each size or colour with the same name."},
	{Title: "Item code", Width: 13, Hint: "Your own short code, like KUR01. The same code on every size and colour of one product. Different products need different codes."},
	{Title: "Category", Width: 16, Hint: "Like Kurtis, Jewellery or Home decor."},
	{Title: "Price", Width: 11, Required: true, Number: true, Hint: "What the buyer pays, in rupees. Only the number, like 1499."},
	{Title: "Old price", Width: 11, Number: true, Hint: "Optional. The higher price shown crossed out."},
	{Title: "Size", Width: 11, Hint: "One size in each row, like M. Leave empty if there are no sizes."},
	{Title: "Colour", Width: 13, Hint: "One colour in each row, like Pink. Leave empty if there are no colours."},
	{Title: "Stock", Width: 11, Number: true, Hint: "How many pieces you have, like 12. Not counting? Write yes or no."},
	{Title: "Description", Width: 44, Wrap: true, Hint: "What the buyer should know: fabric, size, care."},
	{Title: "Photos", Width: 36, Hint: "Optional. Links that start with https://, with a space between them. Or leave empty and add photos from your phone in the next step."},
	{Title: "Reseller price", Width: 14, Number: true, Hint: "Optional. The price for your resellers."},
}

var serviceColumns = []sheet.Column{
	{Title: "Service name", Width: 30, Required: true, Hint: "One row for one service."},
	{Title: "Category", Width: 16, Hint: "Like Makeup, Decoration or Classes."},
	{Title: "Price type", Width: 15, Hint: "Fixed price, Starting from or On request.", Choices: []string{"Fixed price", "Starting from", "On request"}},
	{Title: "Price", Width: 11, Number: true, Hint: "In rupees. Only the number, like 5000. Leave empty if the price is on request."},
	{Title: "Per", Width: 13, Hint: "Optional. What the price is for, like person, event or hour."},
	{Title: "Description", Width: 44, Wrap: true, Hint: "What is included, how long it takes, where you work."},
	{Title: "Questions to ask", Width: 40, Wrap: true, Hint: "Asked before the enquiry comes to you. Put a ; between questions and a * after the ones that must be answered."},
	{Title: "Photos", Width: 36, Hint: "Optional. Links that start with https://, with a space between them. Or leave empty and add photos from your phone in the next step."},
}

var guideColumns = []sheet.Column{{Title: "Column", Width: 24}, {Title: "What to write", Width: 90, Wrap: true}}

// Template is the empty sheet: a tab to fill, one that shows how, and the rules.
func Template(kind string) ([]byte, error) {
	if kind == KindService {
		return sheet.Write([]sheet.Out{
			{Name: "Services", Columns: serviceColumns},
			{Name: exampleTab, Columns: serviceColumns, Rows: [][]string{
				{"Bridal makeup", "Makeup", "Fixed price", "15000", "person", "HD makeup, hair styling and saree draping. About 3 hours.", "Wedding date*; Venue*; Number of people"},
				{"Birthday decoration", "Decoration", "Starting from", "5000", "event", "Balloon arch, backdrop and cake table. We set up and clear away.", "Event date*; Venue and area*; Theme or colours"},
				{"Wedding photography", "Photography", "On request", "", "", "Photos and film for all functions.", "Wedding dates*; City*; Number of functions"},
			}},
			{Name: guideTab, Columns: guideColumns, Rows: [][]string{
				{"Start here", "Write your services in the Services tab, one row for each. The Example tab only shows how: it is never added to your store."},
				{"Service name", "Needed. The name buyers see."},
				{"Price type", "Fixed price, Starting from or On request. Empty means Fixed price."},
				{"Price", "Only the number, like 5000. Leave it empty when the price type is On request."},
				{"Per", "What the price is for: person, event, hour. It shows as \"per person\"."},
				{"Questions to ask", "What you need to know before you answer. Put a ; between questions. A * after a question means it must be answered. Up to 8."},
				{"Photos", "Leave it empty and add photos from your phone after you upload the sheet. Or paste links that start with https://, with a space between them."},
				{"Changing prices later", "Change this sheet and upload it again. A service with the same name is updated, not added twice. An empty cell keeps what is saved. Nothing is ever deleted."},
				{"More columns", "You can add these: Item code, Available (yes or no), SAC code, GST rate."},
			}},
		})
	}
	return sheet.Write([]sheet.Out{
		{Name: "Products", Columns: productColumns},
		{Name: exampleTab, Columns: productColumns, Rows: [][]string{
			{"Cotton Kurti", "KUR01", "Kurtis", "899", "1299", "S", "Pink", "5", "Soft cotton, straight cut. Machine wash.", "", "749"},
			{"Cotton Kurti", "KUR01", "Kurtis", "899", "1299", "M", "Pink", "8", "", "", "749"},
			{"Cotton Kurti", "KUR01", "Kurtis", "899", "1299", "S", "Blue", "0", "", "", "749"},
			{"Cotton Kurti", "KUR01", "Kurtis", "949", "1299", "M", "Blue", "3", "", "", "749"},
			{"Oxidised Jhumka", "JHU01", "Jewellery", "349", "", "", "", "25", "Light weight, 5 cm long.", "", "249"},
			{"Scented Candle", "CAN01", "Home decor", "299", "", "", "", "yes", "Burns for about 20 hours.", "", ""},
		}},
		{Name: guideTab, Columns: guideColumns, Rows: [][]string{
			{"Start here", "Write your products in the Products tab. The Example tab only shows how: it is never added to your store."},
			{"Product name", "Needed. The name buyers see."},
			{"Sizes and colours", "Write one row for each size and colour you sell. Use the same product name and item code in all of them. Each row can have its own price and stock."},
			{"Item code", "Your own short code, like KUR01. It is how a product is found when you upload the sheet again, and how photos are matched: name them KUR01-pink.jpg, KUR01-blue.jpg."},
			{"Price", "Needed. Only the number, like 1499."},
			{"Old price", "Shown crossed out next to the price. It must be more than the price."},
			{"Stock", "How many pieces you have. 0 shows as sold out. If you do not count pieces, write yes or no. Empty means in stock."},
			{"Photos", "Leave it empty and add photos from your phone after you upload the sheet. Or paste links that start with https://, with a space between them."},
			{"Changing prices or stock later", "Change this sheet and upload it again. A product with the same item code (or the same name) is updated, not added twice. An empty cell keeps what is saved. Nothing is ever deleted."},
			{"More columns", "You can add these: MRP, HSN code, GST rate, Country of origin, Made or packed by. For another choice buyers make, name the column like this: Option: Material."},
		}},
	})
}

// ExportSheet is the store's catalog as a sheet that, uploaded unchanged,
// changes nothing.
func (s *Service) ExportSheet(ctx context.Context, bizID, kind string) ([]byte, error) {
	products, err := s.List(ctx, bizID, Filter{Kind: kind, Sort: "name"})
	if err != nil {
		return nil, err
	}
	if kind == KindService {
		return sheet.Write([]sheet.Out{serviceSheet(products)})
	}
	return sheet.Write([]sheet.Out{productSheet(products)})
}

// rupeeText is an amount as a seller types it: 1499, or 1499.50.
func rupeeText(paise int) string {
	if paise == 0 {
		return ""
	}
	if paise%100 == 0 {
		return strconv.Itoa(paise / 100)
	}
	return strconv.FormatFloat(float64(paise)/100, 'f', 2, 64)
}

// optional adds a column only when some product has something in it.
func optional(columns *[]sheet.Column, products []Product, c sheet.Column, value func(Product) string) func(Product) []string {
	if !slices.ContainsFunc(products, func(p Product) bool { return value(p) != "" }) {
		return func(Product) []string { return nil }
	}
	*columns = append(*columns, c)
	return func(p Product) []string { return []string{value(p)} }
}

func gstText(p Product) string {
	if p.GstRate < 0 {
		return ""
	}
	return strconv.Itoa(p.GstRate) + "%"
}

func productSheet(products []Product) sheet.Out {
	// the choices this store uses, Size and Colour first
	groups := []string{"Size", "Colour"}
	for _, p := range products {
		for _, o := range p.Options {
			if !slices.ContainsFunc(groups, func(g string) bool { return groupKey(g) == groupKey(o.Name) }) {
				groups = append(groups, o.Name)
			}
		}
	}
	var columns []sheet.Column
	for _, c := range productColumns {
		switch c.Title {
		case "Size":
			for _, g := range groups {
				title := g
				if _, plain := optionHeads[letters(g)]; !plain {
					title = "Option: " + g
				}
				columns = append(columns, sheet.Column{Title: title, Width: 13})
			}
		case "Colour":
		default:
			columns = append(columns, c)
		}
	}
	mrp := optional(&columns, products, sheet.Column{Title: "MRP", Width: 11, Number: true}, func(p Product) string { return rupeeText(p.MRP) })
	hsn := optional(&columns, products, sheet.Column{Title: "HSN code", Width: 11}, func(p Product) string { return p.HSN })
	gst := optional(&columns, products, sheet.Column{Title: "GST rate", Width: 10}, gstText)
	origin := optional(&columns, products, sheet.Column{Title: "Country of origin", Width: 17}, func(p Product) string { return p.OriginCountry })
	maker := optional(&columns, products, sheet.Column{Title: "Made or packed by", Width: 30, Wrap: true}, func(p Product) string { return p.Manufacturer })

	out := sheet.Out{Name: "Products", Columns: columns}
	stock := func(qty int, in bool) string {
		if !in {
			if qty == 0 {
				return "0"
			}
			return "no"
		}
		if qty < 0 {
			return "yes"
		}
		return strconv.Itoa(qty)
	}
	for _, p := range products {
		row := func(price int, choices []string, stock string, first bool) {
			cells := []string{p.Name, p.Sku, p.Category, rupeeText(price), rupeeText(p.ComparePrice)}
			cells = append(append(cells, choices...), stock)
			description, photos := "", ""
			if first {
				description, photos = p.Description, strings.Join(p.Images, " ")
			}
			cells = append(cells, description, photos, rupeeText(p.ResellerPrice))
			for _, more := range []func(Product) []string{mrp, hsn, gst, origin, maker} {
				cells = append(cells, more(p)...)
			}
			out.Rows = append(out.Rows, cells)
		}
		if len(p.Variants) == 0 {
			row(p.Price, make([]string, len(groups)), stock(p.StockQty, p.InStock), true)
			continue
		}
		soldOut := !slices.ContainsFunc(p.Variants, Variant.Stocked)
		for i, v := range p.Variants {
			choices := make([]string, len(groups))
			for g, name := range groups {
				if at := slices.IndexFunc(p.Options, func(o Option) bool { return groupKey(o.Name) == groupKey(name) }); at >= 0 && at < len(v.Options) {
					choices[g] = v.Options[at]
				}
			}
			price := v.Price
			if price == 0 {
				price = p.Price
			}
			row(price, choices, stock(v.Qty(), v.Stocked() && (p.InStock || soldOut)), i == 0)
		}
	}
	return out
}

func serviceSheet(products []Product) sheet.Out {
	columns := slices.Clone(serviceColumns)
	// a service can come in versions too: "Bridal", "Party"
	var groups []string
	for _, p := range products {
		for _, o := range p.Options {
			if !slices.ContainsFunc(groups, func(g string) bool { return groupKey(g) == groupKey(o.Name) }) {
				groups = append(groups, o.Name)
				title := o.Name
				if _, plain := optionHeads[letters(title)]; !plain {
					title = "Option: " + title
				}
				columns = append(columns, sheet.Column{Title: title, Width: 15})
			}
		}
	}
	columns = append(columns, sheet.Column{Title: "Available", Width: 11, Choices: []string{"yes", "no"}})
	code := optional(&columns, products, sheet.Column{Title: "Item code", Width: 13}, func(p Product) string { return p.Sku })
	sac := optional(&columns, products, sheet.Column{Title: "SAC code", Width: 11}, func(p Product) string { return p.HSN })
	gst := optional(&columns, products, sheet.Column{Title: "GST rate", Width: 10}, gstText)

	out := sheet.Out{Name: "Services", Columns: columns}
	for _, p := range products {
		versions := p.Variants
		if len(versions) == 0 {
			versions = []Variant{{}}
		}
		soldOut := len(p.Variants) > 0 && !slices.ContainsFunc(p.Variants, Variant.Stocked)
		for i, v := range versions {
			price, unit := v.Price, strings.TrimPrefix(p.PriceUnit, "per ")
			if price == 0 {
				price = p.Price
			}
			cells := []string{p.Name, p.Category, priceTypeNames[p.PriceKind], rupeeText(price), unit, "", "", ""}
			if i == 0 {
				cells[5], cells[6], cells[7] = p.Description, questionText(p.Ask), strings.Join(p.Images, " ")
			}
			for _, name := range groups {
				choice := ""
				if at := slices.IndexFunc(p.Options, func(o Option) bool { return groupKey(o.Name) == groupKey(name) }); at >= 0 && at < len(v.Options) {
					choice = v.Options[at]
				}
				cells = append(cells, choice)
			}
			on := p.InStock
			if len(p.Variants) > 0 {
				on = v.Stocked() && (p.InStock || soldOut)
			}
			available := "no"
			if on {
				available = "yes"
			}
			cells = append(cells, available)
			for _, more := range []func(Product) []string{code, sac, gst} {
				cells = append(cells, more(p)...)
			}
			out.Rows = append(out.Rows, cells)
		}
	}
	return out
}
