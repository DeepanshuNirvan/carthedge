// Package export makes the Excel file a seller downloads: their customers,
// leads and orders, one sheet each. Customers and orders are read through the
// same lists the app shows, so the file and the screen cannot disagree.
package export

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"carthedge/internal/audit"
	"carthedge/internal/customer"
	"carthedge/internal/httpx"
	"carthedge/internal/middleware"
	"carthedge/internal/order"
	"carthedge/internal/sheet"
	"carthedge/internal/shop"

	"github.com/jackc/pgx/v5/pgxpool"
)

// maxRows is the longest sheet we make. A longer list is refused with what to
// do about it, never cut short without saying so.
const maxRows = 50_000

type tooMany string

func (e tooMany) Error() string { return string(e) }

type Handler struct {
	pool      *pgxpool.Pool
	customers *customer.Service
	orders    *order.Service
}

func NewHandler(pool *pgxpool.Pool, customers *customer.Service, orders *order.Service) *Handler {
	return &Handler{pool: pool, customers: customers, orders: orders}
}

type part struct {
	name string
	may  func(p *middleware.Person) bool // the same switches as the screens the rows come from
	make func(h *Handler, r *http.Request, bizID string) (sheet.Out, error)
}

// parts are the sheets on offer, in the order they appear in the file.
var parts = []part{
	{"customers", func(p *middleware.Person) bool { return p.Can("customers") }, (*Handler).customerSheet},
	// chats and enquiries, dropped checkouts, and who is or is not a customer
	{"leads", func(p *middleware.Person) bool { return p.Can("chats") && p.Can("orders") && p.Can("customers") }, (*Handler).leadSheet},
	{"orders", func(p *middleware.Person) bool { return p.Can("orders") || p.Can("payments") }, (*Handler).orderSheet},
}

// Download is GET /export?sheets=customers,leads,orders with the list filters
// of the screens: customerSearch, segment, customerRisk for customers; search,
// status, payment, risk, from, to for orders.
func (h *Handler) Download(w http.ResponseWriter, r *http.Request) {
	ctx, q := r.Context(), r.URL.Query()
	if middleware.Impersonator(ctx) != "" {
		// support looks at screens; a copy of the buyers is the shop's alone
		httpx.Err(w, http.StatusForbidden, "only the shop can download its data")
		return
	}
	asked := strings.Split(q.Get("sheets"), ",")
	for _, a := range asked {
		if !slices.ContainsFunc(parts, func(p part) bool { return p.name == a }) {
			httpx.Err(w, http.StatusBadRequest, "choose what to download: customers, leads or orders")
			return
		}
	}
	from, to := q.Get("from"), q.Get("to")
	for _, d := range []string{from, to} {
		if _, err := time.Parse(time.DateOnly, d); d != "" && err != nil {
			httpx.Err(w, http.StatusBadRequest, "dates must look like 2026-12-31")
			return
		}
	}
	if from != "" && to != "" && from > to {
		httpx.Err(w, http.StatusBadRequest, "the first date is after the last one")
		return
	}

	var tabs []sheet.Out
	var names []string
	for _, p := range parts {
		if !slices.Contains(asked, p.name) {
			continue
		}
		if !p.may(middleware.Who(ctx)) {
			httpx.JSON(w, http.StatusForbidden, httpx.M{
				"error": "your login does not include " + p.name + ". Ask the shop owner", "code": "notAllowed"})
			return
		}
		tab, err := p.make(h, r, middleware.BusinessID(ctx))
		var long tooMany
		if errors.As(err, &long) {
			httpx.Err(w, http.StatusBadRequest, long.Error())
			return
		}
		if err != nil {
			httpx.Err(w, http.StatusInternalServerError, "could not make the file, try again in a moment")
			return
		}
		tab.Report = true
		tabs, names = append(tabs, tab), append(names, p.name)
	}
	data, err := sheet.Write(tabs)
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, "could not make the file, try again in a moment")
		return
	}
	audit.Note(ctx, "sheets", names)
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="carthedge-%s-%s.xlsx"`,
		strings.Join(names, "-"), time.Now().In(shop.IST).Format(time.DateOnly)))
	w.Header().Set("Cache-Control", "no-store")
	w.Write(data)
}

func (h *Handler) customerSheet(r *http.Request, bizID string) (sheet.Out, error) {
	ctx, q := r.Context(), r.URL.Query()
	list, err := h.customers.List(ctx, bizID, q.Get("customerSearch"), q.Get("segment"), q.Get("customerRisk") == "true", maxRows+1, 0)
	if err != nil {
		return sheet.Out{}, err
	}
	if len(list) > maxRows {
		return sheet.Out{}, tooMany("there are more than 50,000 customers. Search or filter the list first, then download")
	}
	handles, err := h.handles(ctx, bizID)
	if err != nil {
		return sheet.Out{}, err
	}
	who := middleware.Who(ctx)
	out := sheet.Out{Name: "Customers", Empty: "No customers here yet", Columns: []sheet.Column{
		{Title: "Name", Width: 28}, {Title: "Phone", Width: 16}, {Title: "Instagram", Width: 30}, {Title: "Email", Width: 34},
		{Title: "Address", Width: 60}, {Title: "City", Width: 20}, {Title: "State", Width: 20}, {Title: "Pincode", Width: 10},
		{Title: "Type", Width: 10}, {Title: "Orders", Number: true, Width: 10}}}
	// what the shop earns is for logins with that switch, as on the screen
	sales := who.Can("sales")
	if sales {
		out.Columns = append(out.Columns, sheet.Column{Title: "Spent", Number: true, Width: 16})
	}
	out.Columns = append(out.Columns, sheet.Column{Title: "Last order", Date: true}, sheet.Column{Title: "COD refusals", Number: true, Width: 12},
		sheet.Column{Title: "Returns", Number: true, Width: 10}, sheet.Column{Title: "COD risk", Width: 10},
		sheet.Column{Title: "WhatsApp offers", Width: 16}, sheet.Column{Title: "Customer since", Date: true})
	for _, c := range list {
		if erased(c.Phone) {
			continue // asked for their details to go: nothing is left to list
		}
		row := []string{c.Name, who.Phone(c.Phone), handles[c.ID], c.Email, c.LastAddress.Line, c.LastAddress.City, c.LastAddress.State,
			c.LastAddress.Pincode, title(c.Segment), strconv.Itoa(c.OrdersCount)}
		if sales {
			row = append(row, rupees(c.TotalSpent))
		}
		out.Rows = append(out.Rows, append(row, day(c.LastOrderAt), strconv.Itoa(c.CodRefusals), strconv.Itoa(c.Returns),
			yesNo(c.RiskFlagged), yesNo(c.MarketingOptIn), day(c.CreatedAt)))
	}
	return out, nil
}

// handles are the Instagram names of buyers who ordered from an Instagram
// chat, by customer. It is the only place a handle and a buyer meet.
func (h *Handler) handles(ctx context.Context, bizID string) (map[string]string, error) {
	rows, err := h.pool.Query(ctx, `select distinct on (o.customer_id) o.customer_id::text, substr(c.contact_name, 2)
		from orders o join conversations c on c.id = o.conversation_id
		where o.business_id=$1 and c.channel='instagram' and c.contact_name like '@%'
		order by o.customer_id, o.created_at desc`, bizID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, handle string
		if err := rows.Scan(&id, &handle); err != nil {
			return nil, err
		}
		out[id] = handle
	}
	return out, rows.Err()
}

func (h *Handler) orderSheet(r *http.Request, bizID string) (sheet.Out, error) {
	ctx, q := r.Context(), r.URL.Query()
	list, err := h.orders.List(ctx, bizID, order.ListFilter{Status: q.Get("status"), Search: q.Get("search"), Payment: q.Get("payment"),
		RiskOnly: q.Get("risk") == "true", From: q.Get("from"), To: q.Get("to"), Limit: maxRows + 1})
	if err != nil {
		return sheet.Out{}, err
	}
	if len(list) > maxRows {
		return sheet.Out{}, tooMany("there are more than 50,000 orders. Choose shorter dates and download in parts")
	}
	refunds, err := h.refunds(ctx, bizID)
	if err != nil {
		return sheet.Out{}, err
	}
	who := middleware.Who(ctx)
	out := sheet.Out{Name: "Orders", Empty: "No orders match", Columns: []sheet.Column{
		{Title: "Order", Width: 16}, {Title: "Date", Date: true}, {Title: "Status", Width: 12}, {Title: "Customer", Width: 28},
		{Title: "Phone", Width: 16}, {Title: "Address", Width: 60}, {Title: "City", Width: 20}, {Title: "State", Width: 20},
		{Title: "Pincode", Width: 10}, {Title: "Items", Width: 60}, {Title: "Pieces", Number: true, Width: 8}, {Title: "Payment", Width: 10},
		{Title: "Payment status", Width: 18}, {Title: "Subtotal", Number: true, Width: 14}, {Title: "Discount", Number: true, Width: 14},
		{Title: "Shipping", Number: true, Width: 14}, {Title: "COD fee", Number: true, Width: 14}, {Title: "Total", Number: true, Width: 14},
		{Title: "Refunded", Number: true, Width: 14}, {Title: "Cash to collect", Number: true, Width: 14}, {Title: "Courier", Width: 18},
		{Title: "Tracking number", Width: 24}, {Title: "Notes", Width: 40}}}
	for _, o := range list {
		phone, pieces := who.Phone(o.CustomerPhone), 0
		if erased(phone) {
			phone = ""
		}
		items := make([]string, len(o.Items))
		for i, l := range o.Items {
			pieces += l.Qty
			items[i] = fmt.Sprintf("%s x %d", itemName(l.Name, l.Variant), l.Qty)
		}
		method := "Prepaid"
		if o.PaymentMethod == "cod" {
			method = "COD"
		}
		out.Rows = append(out.Rows, []string{o.Code, day(o.CreatedAt), title(o.Status), o.CustomerName, phone,
			o.Address.Line, o.Address.City, o.Address.State, o.Address.Pincode, strings.Join(items, ", "), strconv.Itoa(pieces), method,
			paymentStatus(&o), rupees(int64(o.Subtotal)), rupees(int64(o.Discount + o.PrepaidDiscount)), rupees(int64(o.Shipping)),
			rupees(int64(o.CodFee)), rupees(int64(o.Total)), rupees(refunds[o.ID]), rupees(int64(toCollect(&o))),
			o.CourierName, o.CourierTracking, o.Notes})
	}
	return out, nil
}

// refunds is what went back to the buyer, by order.
func (h *Handler) refunds(ctx context.Context, bizID string) (map[string]int64, error) {
	rows, err := h.pool.Query(ctx, `select order_id::text, sum(amount)::bigint from refunds
		where business_id=$1 and status='processed' group by order_id`, bizID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var amount int64
		if err := rows.Scan(&id, &amount); err != nil {
			return nil, err
		}
		out[id] = amount
	}
	return out, rows.Err()
}

// toCollect is the cash still due at the door: nothing once the parcel is
// delivered, back or cancelled.
func toCollect(o *order.Order) int {
	if !slices.Contains([]string{"new", "confirmed", "packed", "shipped"}, o.Status) {
		return 0
	}
	return o.CodDue()
}

// paymentStatus words it as the order's own screen does: the courier took the
// cash when a COD parcel was delivered.
func paymentStatus(o *order.Order) string {
	if o.PaymentMethod == "cod" && o.Status == "delivered" && (o.PaymentStatus == "pending" || o.PaymentStatus == "token_paid") {
		return "Paid"
	}
	if o.PaymentStatus == "claimed" {
		return "Payment reported"
	}
	return title(strings.ReplaceAll(o.PaymentStatus, "_", " "))
}

func itemName(name, variant string) string {
	if variant != "" {
		return name + " (" + variant + ")"
	}
	return name
}

func title(s string) string {
	if s == "rto" {
		return "RTO"
	}
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func yesNo(b bool) string {
	if b {
		return "Yes"
	}
	return "No"
}

// rupees is an amount as a plain number, with paise only when there are any.
func rupees(paise int64) string {
	if paise%100 == 0 {
		return strconv.FormatInt(paise/100, 10)
	}
	return strconv.FormatFloat(float64(paise)/100, 'f', 2, 64)
}

// day is a stored time as its date in India, "" when there is none.
func day(utc string) string {
	t, err := time.Parse(time.RFC3339, utc)
	if err != nil {
		return ""
	}
	return t.In(shop.IST).Format(time.DateOnly)
}

func erased(phone string) bool { return strings.HasPrefix(phone, "erased-") }
