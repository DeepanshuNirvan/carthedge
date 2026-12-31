//go:build integration

package server_test

import (
	"slices"
	"strings"
	"testing"

	"carthedge/internal/sheet"
)

// download returns the file's sheets as rows of text under their headings.
func (u *user) download(query string) map[string][]map[string]string {
	u.Helper()
	code, body := u.raw("GET", "/export?"+query, nil)
	if code != 200 {
		u.Fatalf("export %s: %d %.120s", query, code, body)
	}
	tabs, err := sheet.Read([]byte(body))
	if err != nil {
		u.Fatal(err)
	}
	out := map[string][]map[string]string{}
	for _, tab := range tabs {
		out[tab.Name] = []map[string]string{}
		for _, row := range tab.Rows[1:] {
			m := map[string]string{}
			for i := range tab.Rows[0].Cells {
				m[tab.Rows[0].At(i).Text] = row.At(i).Text
			}
			out[tab.Name] = append(out[tab.Name], m)
		}
	}
	return out
}

func (u *user) same(what string, got map[string]string, want map[string]string) {
	u.Helper()
	for k, v := range want {
		if got[k] != v {
			u.Errorf("%s: %s is %q, want %q", what, k, got[k], v)
		}
	}
}

func TestExport(t *testing.T) {
	r := newRig(t)
	s, other := r.shop("pro"), r.shop("pro")
	owner, stranger := r.login(s.email, laptop), r.login(other.email, laptop)
	stranger.ok("POST", "/orders", order(stranger.product("Not Yours", 5), mobile()))

	kurti := owner.product("Red Kurti", 50)
	buyer, buyer2, lead, waiter, asker := "9811111101", "9811111102", "9811111103", "9811111104", "9811111105"
	id := owner.ok("POST", "/orders", order(kurti, buyer))["id"].(string)
	cod := order(kurti, buyer2)
	cod["paymentMethod"], cod["name"], cod["items"] = "cod", "कविता", []obj{{"productId": kurti, "qty": 3}}
	codID := owner.ok("POST", "/orders", cod)["id"].(string)
	conv := func(channel, contact, name, cart string) string {
		return scalar[string](r, `insert into conversations (business_id, channel, contact_id, contact_name, cart, last_inbound_at)
			values ($1,$2,$3,$4,$5::jsonb,now()) returning id::text`, s.id, channel, contact, name, cart)
	}
	// the first buyer ordered from Instagram; the second also wrote on WhatsApp
	r.exec(`update orders set conversation_id=$2, discount=2000, prepaid_discount=1050, total=subtotal-3050+shipping+cod_fee, notes='Gift wrap' where id=$1`, id, conv("instagram", "1", "@asha.styles", "{}"))
	conv("whatsapp", "91"+buyer2, "Kavita", "{}")
	r.exec(`insert into refunds (business_id, order_id, amount, method, status) values ($1,$2,10000,'upi','processed'), ($1,$2,5000,'upi','pending')`, s.id, id)
	r.exec(`update orders set token_amount=5000, payment_status='token_paid' where id=$1`, codID)
	// three leads: one on two channels with a dropped checkout, one waiting, one who asked
	conv("whatsapp", "91"+lead, "Meena", `{"items":[{"name":"Red Kurti","variant":"M","qty":2}]}`)
	conv("instagram", "2", "@meena_k", `{"phone":"`+lead+`"}`)
	r.exec(`insert into checkout_sessions (business_id, phone, items) values ($1,$2,jsonb_build_array(jsonb_build_object('productId',$3::text,'qty',1)))`, s.id, lead, kurti)
	r.exec(`insert into checkout_sessions (business_id, phone, items) values ($1,$2,'{"bad":1}'), ($1,$3,'[]')`, s.id, "9811111106", buyer)
	r.exec(`insert into waitlist (business_id, product_id, phone) values ($1,$2,$3), ($1,$2,$4)`, s.id, kurti, waiter, buyer2)
	owner.ok("POST", "/enquiries", obj{"name": "Ritu", "phone": asker, "about": "Mehendi", "details": "Sunday"})

	all := owner.download("sheets=customers,leads,orders")
	if len(all) != 3 || len(all["Customers"]) != 2 || len(all["Orders"]) != 2 || len(all["Leads"]) != 4 {
		t.Fatalf("%d sheets, %d customers, %d orders, %d leads", len(all), len(all["Customers"]), len(all["Orders"]), len(all["Leads"]))
	}
	find := func(rows []map[string]string, phone string) map[string]string {
		i := slices.IndexFunc(rows, func(m map[string]string) bool { return m["Phone"] == phone })
		if i < 0 {
			t.Fatalf("%s is missing", phone)
		}
		return rows[i]
	}
	owner.same("buyer", find(all["Customers"], buyer), map[string]string{"Name": "Buyer One", "Instagram": "asha.styles", "City": "Jaipur",
		"Pincode": "302001", "Orders": "1", "Type": "Retail", "WhatsApp offers": "No"})
	owner.same("buyer two", find(all["Customers"], buyer2), map[string]string{"Name": "कविता", "Instagram": ""})
	owner.same("order", find(all["Orders"], buyer), map[string]string{"Items": "Red Kurti x 1", "Pieces": "1", "Payment": "Prepaid",
		"Subtotal": "500", "Discount": "30.5", "Refunded": "100", "Cash to collect": "0", "Notes": "Gift wrap", "Address": "2 Lane"})
	owner.same("COD order", find(all["Orders"], buyer2), map[string]string{"Items": "Red Kurti x 3", "Pieces": "3", "Payment": "COD",
		"Payment status": "Token paid", "Subtotal": "1500", "Refunded": "0"})
	// the money on every row adds up to what the database holds
	if a, b := find(all["Orders"], buyer2)["Cash to collect"], scalar[string](r, `select ((total-token_amount)/100)::text from orders where id=$1`, codID); a != b {
		t.Errorf("cash to collect %s, want %s", a, b)
	}
	owner.same("lead", find(all["Leads"], lead), map[string]string{"Name": "Meena", "Instagram": "meena_k",
		"Interested in": "Red Kurti (M) x 2, Red Kurti", "Enquiry": ""})
	for _, from := range []string{"WhatsApp chat", "Instagram chat", "Dropped checkout"} {
		if !strings.Contains(find(all["Leads"], lead)["Came from"], from) {
			t.Errorf("the lead's %s is missing", from)
		}
	}
	owner.same("waiting", find(all["Leads"], waiter), map[string]string{"Came from": "Waiting for stock", "Interested in": "Red Kurti"})
	owner.same("asked", find(all["Leads"], asker), map[string]string{"Name": "Ritu", "Came from": "Enquiry", "Enquiry": "New"})

	// the screens' filters
	for query, want := range map[string]int{"payment=cod": 1, "status=delivered": 0, "search=" + buyer: 1, "from=2020-01-01&to=2020-02-01": 0, "from=2020-01-01": 2, "risk=true": 0} {
		rows := owner.download("sheets=orders&" + query)["Orders"]
		if want == 0 && (len(rows) != 1 || rows[0]["Order"] != "No orders match") || want > 0 && len(rows) != want {
			t.Errorf("orders with %s: %d rows, want %d", query, len(rows), want)
		}
	}
	if rows := owner.download("sheets=customers&customerSearch=" + buyer2)["Customers"]; len(rows) != 1 {
		t.Errorf("one customer searched, %d came", len(rows))
	}
	for _, bad := range []string{"", "sheets=", "sheets=staff", "sheets=customers,staff", "sheets=orders&from=31-12-2026", "sheets=orders&from=2026-12-31&to=2026-01-01"} {
		if code, _ := owner.raw("GET", "/export?"+bad, nil); code != 400 {
			t.Errorf("%q gave %d, want 400", bad, code)
		}
	}

	// a helper gets only what their switches open, with numbers hidden when the owner said so
	_, packer := owner.hire("packer", nil)
	_, chat := owner.hire("custom", obj{"perms": []string{"orders", "chats", "customers"}, "hidePhones": true})
	_, ca := owner.hire("accountant", nil)
	packer.download("sheets=orders")
	for u, sheets := range map[*user][]string{packer: {"customers", "leads", "orders,leads"}, ca: {"customers", "leads", "orders"}} {
		for _, what := range sheets {
			if code, body := u.raw("GET", "/export?sheets="+what, nil); !refused(code, body) {
				t.Errorf("a helper took %s: %d", what, code)
			}
		}
	}
	code, body := chat.raw("GET", "/export?sheets=customers,leads,orders", nil)
	tabs, err := sheet.Read([]byte(body))
	if code != 200 || err != nil {
		t.Fatal(code, err)
	}
	for _, tab := range tabs {
		for _, row := range tab.Rows {
			for _, c := range row.Cells {
				if strings.Contains(c.Text, "98111111") || c.Text == "Spent" {
					t.Errorf("%s shows a helper %q", tab.Name, c.Text)
				}
			}
		}
	}
	if n := scalar[int](r, `select count(*) from activity where business_id=$1 and action='data.export' and actor like 'Packer%' and detail->'sheets' = '["orders"]'`, s.id); n != 1 {
		t.Errorf("the packer's download is in the log %d times", n)
	}

	// a buyer who asked to be forgotten is in no sheet
	owner.ok("POST", "/customers/"+scalar[string](r, `select customer_id::text from orders where id=$1`, id)+"/erase", nil)
	all = owner.download("sheets=customers,leads,orders")
	if len(all["Customers"]) != 1 || len(all["Orders"]) != 2 {
		t.Errorf("after erasing: %d customers, %d orders", len(all["Customers"]), len(all["Orders"]))
	}
	for name, rows := range all {
		for _, m := range rows {
			if m["Phone"] == buyer || strings.HasPrefix(m["Phone"], "erased") || m["Instagram"] == "asha.styles" {
				t.Errorf("%s still has the erased buyer: %v", name, m)
			}
		}
	}
}
