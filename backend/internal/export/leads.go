package export

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"carthedge/internal/enquiry"
	"carthedge/internal/middleware"
	"carthedge/internal/sheet"
	"carthedge/internal/shop"

	"github.com/jackc/pgx/v5"
)

// A lead is someone who showed interest and is not in the customer list: they
// wrote to the shop, sent an enquiry that was not won, dropped a checkout or
// wait for an item to come back. One person is one row, however many of these
// they did; a phone number tells that two are the same person.

// signal is one of those things, as read from the database.
type signal struct {
	conv   string // the chat it came from, "" when none
	source string
	name   string
	phone  string
	handle string // Instagram, without the @
	wants  []string
	status string // enquiries: new | contacted | quoted | won | lost
	quoted int
	first  time.Time
	last   time.Time
}

type lead struct {
	name, phone, handle string
	sources, wants      []string
	status              string
	quoted              int
	first, last         time.Time
}

// leadsFrom joins the signals into people. Enquiries must come oldest first,
// so the newest one's status is the one shown. customers are the phones and
// bought the chats of people who already ordered.
func leadsFrom(chats, enquiries, rest []signal, customers, bought map[string]bool) []lead {
	// a chat is known by its number, or by the number given in it
	numberOf := map[string]string{}
	for _, c := range chats {
		numberOf[c.conv] = c.phone
	}
	skip := map[string]bool{}
	for _, e := range enquiries {
		if e.conv != "" && numberOf[e.conv] == "" {
			numberOf[e.conv] = e.phone
		}
		if e.status == "won" {
			skip[e.phone] = e.phone != ""
			skip["chat:"+e.conv] = e.conv != ""
		}
	}
	people := map[string]*lead{}
	var order []string
	for _, s := range slices.Concat(enquiries, chats, rest) {
		phone := cmp.Or(s.phone, numberOf[s.conv])
		if s.status == "won" || customers[phone] || skip[phone] || s.conv != "" && (bought[s.conv] || skip["chat:"+s.conv]) {
			continue
		}
		key := cmp.Or(phone, "chat:"+s.conv)
		if key == "chat:" {
			key = fmt.Sprintf("only:%d", len(order)) // a name with no number and no chat: nobody to join it to
		}
		p := people[key]
		if p == nil {
			p = &lead{phone: phone, first: s.first, last: s.last}
			people[key], order = p, append(order, key)
		}
		p.name, p.handle = cmp.Or(p.name, s.name), cmp.Or(p.handle, s.handle)
		if !slices.Contains(p.sources, s.source) {
			p.sources = append(p.sources, s.source)
		}
		for _, w := range s.wants {
			if w != "" && !slices.Contains(p.wants, w) {
				p.wants = append(p.wants, w)
			}
		}
		if s.status != "" {
			p.status, p.quoted = s.status, s.quoted
		}
		if s.first.Before(p.first) {
			p.first = s.first
		}
		if s.last.After(p.last) {
			p.last = s.last
		}
	}
	out := make([]lead, len(order))
	for i, key := range order {
		out[i] = *people[key]
	}
	slices.SortStableFunc(out, func(a, b lead) int { return b.last.Compare(a.last) })
	return out
}

func (h *Handler) leadSheet(r *http.Request, bizID string) (sheet.Out, error) {
	ctx := r.Context()
	customers, bought, err := h.buyers(ctx, bizID)
	if err != nil {
		return sheet.Out{}, err
	}
	chats, err := h.chats(ctx, bizID)
	if err != nil {
		return sheet.Out{}, err
	}
	enquiries, err := h.enquiries(ctx, bizID)
	if err != nil {
		return sheet.Out{}, err
	}
	rest, err := h.checkoutsAndWaits(ctx, bizID)
	if err != nil {
		return sheet.Out{}, err
	}
	leads := leadsFrom(chats, enquiries, rest, customers, bought)
	if len(leads) > maxRows {
		return sheet.Out{}, tooMany("there are more than 50,000 leads. Write to support and we will send them in parts")
	}
	out := sheet.Out{Name: "Leads", Empty: "No leads yet", Columns: []sheet.Column{
		{Title: "Name", Width: 28}, {Title: "Phone", Width: 16}, {Title: "Instagram", Width: 30}, {Title: "Came from", Width: 34},
		{Title: "Interested in", Width: 48}}}
	// only a shop that takes enquiries has these two to show
	asks := slices.ContainsFunc(leads, func(l lead) bool { return l.status != "" })
	if asks {
		out.Columns = append(out.Columns, sheet.Column{Title: "Enquiry", Width: 12}, sheet.Column{Title: "Quoted price", Number: true, Width: 14})
	}
	out.Columns = append(out.Columns, sheet.Column{Title: "First contact", Date: true}, sheet.Column{Title: "Last contact", Date: true})
	who := middleware.Who(ctx)
	for _, l := range leads {
		row := []string{l.name, who.Phone(l.phone), l.handle, strings.Join(l.sources, ", "), strings.Join(l.wants, ", ")}
		if asks {
			price := ""
			if l.quoted > 0 {
				price = rupees(int64(l.quoted))
			}
			row = append(row, title(l.status), price)
		}
		out.Rows = append(out.Rows, append(row, l.first.In(shop.IST).Format(time.DateOnly), l.last.In(shop.IST).Format(time.DateOnly)))
	}
	return out, nil
}

// each runs a query and hands over its rows one by one.
func (h *Handler) each(ctx context.Context, sql, bizID string, row func(pgx.Rows) error) error {
	rows, err := h.pool.Query(ctx, sql, bizID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := row(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// buyers are the phones in the customer list and the chats an order came from.
func (h *Handler) buyers(ctx context.Context, bizID string) (phones, chats map[string]bool, err error) {
	phones, chats = map[string]bool{}, map[string]bool{}
	err = h.each(ctx, `select phone, '' from customers where business_id=$1
		union all select '', conversation_id::text from orders where business_id=$1 and conversation_id is not null`, bizID,
		func(rows pgx.Rows) error {
			var phone, chat string
			if err := rows.Scan(&phone, &chat); err != nil {
				return err
			}
			if phone != "" {
				phones[phone] = true
			} else {
				chats[chat] = true
			}
			return nil
		})
	return phones, chats, err
}

// indianMobile is a WhatsApp contact id that is an Indian number; the rest of
// the app keeps such a number as its last ten digits.
var (
	indianMobile = regexp.MustCompile(`^91[6-9][0-9]{9}$`)
	anyNumber    = regexp.MustCompile(`^[0-9]{8,15}$`)
)

func (h *Handler) chats(ctx context.Context, bizID string) (out []signal, err error) {
	err = h.each(ctx, `select id::text, channel, contact_id, contact_name, cart, created_at,
		greatest(created_at, coalesce(last_inbound_at, created_at)) from conversations where business_id=$1`, bizID,
		func(rows pgx.Rows) error {
			var s signal
			var channel, contact, name string
			var raw []byte
			if err := rows.Scan(&s.conv, &channel, &contact, &name, &raw, &s.first, &s.last); err != nil {
				return err
			}
			var cart struct {
				Name  string `json:"name"`
				Phone string `json:"phone"`
				Items []struct {
					Name    string `json:"name"`
					Variant string `json:"variant"`
					Qty     int    `json:"qty"`
				} `json:"items"`
			}
			json.Unmarshal(raw, &cart)
			for _, it := range cart.Items {
				s.wants = append(s.wants, wanted(it.Name, it.Variant, it.Qty))
			}
			s.source, s.phone = "Instagram chat", cart.Phone
			if channel == "whatsapp" {
				s.source = "WhatsApp chat"
				switch {
				case indianMobile.MatchString(contact):
					s.phone = contact[2:]
				case anyNumber.MatchString(contact):
					s.phone = contact
				}
			}
			if handle, is := strings.CutPrefix(name, "@"); is && channel == "instagram" {
				s.handle, name = handle, ""
			}
			s.name = cmp.Or(cart.Name, name)
			out = append(out, s)
			return nil
		})
	return out, err
}

func (h *Handler) enquiries(ctx context.Context, bizID string) (out []signal, err error) {
	err = h.each(ctx, `select coalesce(conversation_id::text, ''), name, phone, items, status, quoted_amount, created_at
		from enquiries where business_id=$1 order by created_at, id`, bizID,
		func(rows pgx.Rows) error {
			s := signal{source: "Enquiry"}
			var raw []byte
			if err := rows.Scan(&s.conv, &s.name, &s.phone, &raw, &s.status, &s.quoted, &s.first); err != nil {
				return err
			}
			var items []enquiry.Item
			json.Unmarshal(raw, &items)
			for _, it := range items {
				s.wants = append(s.wants, wanted(it.Name, it.Option, it.Qty))
			}
			s.last = s.first
			out = append(out, s)
			return nil
		})
	return out, err
}

func (h *Handler) checkoutsAndWaits(ctx context.Context, bizID string) (out []signal, err error) {
	add := func(source string) func(pgx.Rows) error {
		return func(rows pgx.Rows) error {
			s := signal{source: source}
			if err := rows.Scan(&s.phone, &s.wants, &s.first); err != nil {
				return err
			}
			s.last = s.first
			out = append(out, s)
			return nil
		}
	}
	// compared as text: a cart holds whatever the buyer's browser sent
	if err = h.each(ctx, `select cs.phone, array(select distinct p.name from jsonb_array_elements(
			case when jsonb_typeof(cs.items) = 'array' then cs.items else '[]' end) i
			join products p on p.id::text = i->>'productId' and p.business_id = cs.business_id), cs.verified_at
		from checkout_sessions cs where cs.business_id=$1`, bizID, add("Dropped checkout")); err != nil {
		return nil, err
	}
	err = h.each(ctx, `select w.phone, array_agg(p.name order by w.created_at desc), min(w.created_at) from waitlist w
		join products p on p.id = w.product_id where w.business_id=$1 group by w.phone`, bizID, add("Waiting for stock"))
	return out, err
}

func wanted(name, variant string, qty int) string {
	if qty > 1 {
		return fmt.Sprintf("%s x %d", itemName(name, variant), qty)
	}
	return itemName(name, variant)
}
