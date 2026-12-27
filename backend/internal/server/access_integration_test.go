//go:build integration

package server_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// These try to get round the permissions instead of using them: every route
// with every switch, forged logins, another shop's ids, hidden numbers.

var switches = []string{"orders", "payments", "catalog", "chats", "customers", "sales", "invoices", "offers"}

type route struct {
	method, path string
	need         []string // switches; or one of owner, admin, anyone, platform
}

// routes reads router.go, so a route added later is attacked too.
func routes(t *testing.T) (all []route) {
	src, err := os.ReadFile("router.go")
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`(?m)^\s*handle\("(GET|POST|PUT|PATCH|DELETE) /api/v1(/[^"]*)", [\w.]+, (.*)$`)
	for _, m := range line.FindAllStringSubmatch(string(src), -1) {
		r := route{method: m[1], path: m[2]}
		if c := regexp.MustCompile(`^can\(([^)]*)\)`).FindStringSubmatch(m[3]); c != nil {
			for _, s := range strings.Split(c[1], ",") {
				r.need = append(r.need, strings.Trim(s, ` "`))
			}
		} else if c := regexp.MustCompile(`^(owner|adminAuthed|admin|anyone)\b`).FindString(m[3]); c != "" {
			r.need = []string{strings.Replace(c, "adminAuthed", "platform", 1)}
		} else {
			continue // public
		}
		all = append(all, r)
	}
	if len(all) < 120 {
		t.Fatalf("read only %d guarded routes", len(all))
	}
	return all
}

const nobody = "00000000-0000-4000-8000-000000000000"

func (r route) url() string {
	return strings.NewReplacer("{id}", nobody, "{channel}", "instagram", "{section}", "policies").Replace(r.path)
}

// raw is one request as its status and exact answer, whatever its type.
func (u *user) raw(method, path string, body any) (int, string) {
	u.Helper()
	var in []byte
	if body != nil {
		in, _ = json.Marshal(body)
	}
	req, _ := http.NewRequest(method, u.base+path, bytes.NewReader(in))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", u.ua)
	req.Header.Set("CF-Connecting-IP", fmt.Sprintf("10.%d.%d.%d", rand.IntN(250), rand.IntN(250), rand.IntN(250)))
	if u.token != "" {
		req.Header.Set("Authorization", "Bearer "+u.token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		u.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(out)
}

func refused(code int, body string) bool {
	return code == 403 && strings.Contains(body, `"notAllowed"`)
}

func TestEveryRouteWithEveryLogin(t *testing.T) {
	r := newRig(t)
	all := routes(t)
	owner := r.login(r.shop("scale").email, laptop)
	id, helper := owner.hire("custom", obj{"perms": []string{"orders"}})
	_, ca := owner.hire("accountant", nil)
	_, admin := owner.hire("admin", nil)

	// what every login may do, by hand: adding to it should be a decision
	everyone := []string{"GET /me", "PUT /auth/password", "POST /auth/sessions/revoke", "GET /push/key", "POST /push/subscriptions",
		"DELETE /push/subscriptions", "POST /push/test", "GET /business", "GET /subscription", "GET /dashboard"}
	ownersAlone := []string{"GET /account/export", "POST /account/delete", "POST /account/restore", "PUT /business/payments"}

	tried := 0
	sweep := func(name string, u *user, may func(route) bool) {
		for _, rt := range all {
			if rt.need[0] == "platform" || rt.path == "/auth/sessions/revoke" {
				continue
			}
			code, body := u.raw(rt.method, rt.url(), obj{})
			tried++
			if refused(code, body) == may(rt) {
				t.Errorf("%s: %s %s gave %d %.90s, want allowed=%v", name, rt.method, rt.path, code, body, may(rt))
			}
		}
	}
	for _, rt := range all {
		at := rt.method + " " + rt.path
		if (rt.need[0] == "anyone") != slices.Contains(everyone, at) {
			t.Errorf("%s: open to every login is %v", at, rt.need[0] == "anyone")
		}
		if (rt.need[0] == "owner") != slices.Contains(ownersAlone, at) {
			t.Errorf("%s: the owner's alone is %v", at, rt.need[0] == "owner")
		}
	}
	// one switch at a time, on the same login: what it opens and nothing else
	for _, s := range switches {
		owner.ok("PUT", "/team/"+id, obj{"name": "Helper", "role": "custom", "perms": []string{s}})
		sweep(s+" only", helper, func(rt route) bool { return rt.need[0] == "anyone" || slices.Contains(rt.need, s) })
	}
	// all eight still do not make an admin
	owner.ok("PUT", "/team/"+id, obj{"name": "Helper", "role": "custom", "perms": switches})
	sweep("all eight", helper, func(rt route) bool { return rt.need[0] != "admin" && rt.need[0] != "owner" })
	// the CA looks and never changes
	sweep("CA", ca, func(rt route) bool {
		return rt.need[0] == "anyone" || rt.method == "GET" && (slices.Contains(rt.need, "sales") || slices.Contains(rt.need, "invoices"))
	})
	sweep("admin", admin, func(rt route) bool { return rt.need[0] != "owner" })
	t.Logf("%d calls on %d routes", tried, len(all))

	// a made-up switch, or the admin's own word, gives nothing
	for _, perms := range [][]string{{"admin"}, {"owner"}, {"anyone"}, {"*"}, {}} {
		if code, out := owner.do("PUT", "/team/"+id, obj{"name": "Helper", "role": "custom", "perms": perms}); code != 400 {
			t.Errorf("switches %v were taken: %d %v", perms, code, out)
		}
	}
	if code, out := owner.do("PUT", "/team/"+id, obj{"name": "Helper", "role": "owner"}); code != 400 {
		t.Errorf("a second owner was made: %d %v", code, out)
	}
}

func TestForgedLogins(t *testing.T) {
	r := newRig(t)
	s := r.shop("scale")
	owner := r.login(s.email, laptop)
	_, packer := owner.hire("packer", nil)
	part := strings.Split(packer.token, ".")
	raw, _ := base64.RawURLEncoding.DecodeString(part[1])
	claims := obj{}
	json.Unmarshal(raw, &claims)
	enc := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	// the packer rewrites their own token into the owner's
	asOwner := maps.Clone(claims)
	delete(asOwner, "role")
	delete(asOwner, "staff")
	for name, token := range map[string]string{
		"none":                "",
		"rubbish":             "abc.def.ghi",
		"owner's claims":      part[0] + "." + enc(asOwner) + "." + part[2],
		"no signature":        enc(obj{"alg": "none", "typ": "JWT"}) + "." + enc(asOwner) + ".",
		"refresh as access":   packer.refresh,
		"signature cut short": packer.token[:len(packer.token)-4],
	} {
		u := &user{rig: r, ua: laptop, token: token}
		for _, rt := range routes(t) {
			if code, body := u.raw(rt.method, rt.url(), obj{}); code != 401 {
				t.Errorf("%s: %s %s gave %d %.80s", name, rt.method, rt.path, code, body)
			}
		}
	}
	// a seller's login opens nothing of CartHedge's own admin, nor in the address
	for _, u := range []*user{owner, packer} {
		for _, rt := range routes(t) {
			if rt.need[0] == "platform" {
				if code, _ := u.raw(rt.method, rt.url(), obj{}); code != 401 && code != 403 {
					t.Errorf("a seller opened %s %s: %d", rt.method, rt.path, code)
				}
			}
		}
	}
	bare := &user{rig: r, ua: laptop}
	if code, _ := bare.raw("GET", "/orders?accessToken="+owner.token, nil); code != 401 {
		t.Errorf("a token in the address was taken: %d", code)
	}
	// asking a different way: verb and path tricks
	for _, c := range [][2]string{{"GET", "/team/"}, {"GET", "//team"}, {"GET", "/orders/../team"}, {"GET", "/Team"}, {"GET", "/%74eam"}, {"POST", "/account/export"}, {"HEAD", "/team"}, {"HEAD", "/account/export"}} {
		if code, body := packer.raw(c[0], c[1], nil); code < 400 && body != "" || code == 200 && c[0] == "HEAD" {
			t.Errorf("%s %s: %d %.80s", c[0], c[1], code, body)
		}
	}
}

func TestAdminsAndHelpers(t *testing.T) {
	r := newRig(t)
	owner := r.login(r.shop("pro").email, laptop)
	boss, admin := owner.hire("admin", nil)
	pid, packer := admin.hire("packer", nil) // an admin gives a login
	edit := func(role string, extra obj) obj {
		in := obj{"name": "New Name", "role": role}
		maps.Copy(in, extra)
		return in
	}
	// an admin edits, resets, pauses and deletes a helper
	if out := admin.ok("PUT", "/team/"+pid, edit("custom", obj{"perms": []string{"catalog"}, "hidePhones": true}))["member"]; out != nil {
		if m := out.(obj); m["name"] != "New Name" || m["role"] != "custom" || m["hidePhones"] != true {
			t.Errorf("the edit did not take: %v", m)
		}
	}
	if a, b := first(packer.raw("GET", "/orders", nil)), first(packer.raw("GET", "/products", nil)); a != 403 || b != 200 {
		t.Errorf("after the edit: orders %d, products %d", a, b)
	}
	admin.ok("POST", "/team/"+pid+"/pause", obj{"paused": true})
	if code := first(packer.raw("GET", "/products", nil)); code != 401 {
		t.Errorf("a paused login still works: %d", code)
	}
	admin.ok("POST", "/team/"+pid+"/pause", obj{"paused": false})
	admin.ok("PUT", "/team/"+pid+"/password", obj{"password": pass + "x"})
	admin.ok("POST", "/team/"+pid+"/link", nil)

	// an admin cannot move up, make another admin, or touch one, themself included
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"PUT", "/team/" + pid, edit("admin", nil)},
		{"PUT", "/team/" + boss, edit("admin", nil)},
		{"PUT", "/team/" + boss, edit("packer", nil)},
		{"PUT", "/team/" + boss + "/password", obj{"password": pass + "y"}},
		{"POST", "/team/" + boss + "/link", nil},
		{"POST", "/team/" + boss + "/pause", obj{"paused": true}},
		{"DELETE", "/team/" + boss, nil},
		{"POST", "/team", obj{"name": "Two", "mobile": mobile(), "role": "admin"}},
	} {
		if code, body := admin.raw(c.method, c.path, c.body); code != 403 {
			t.Errorf("an admin did %s %s: %d %.90s", c.method, c.path, code, body)
		}
	}
	// nor change where the money goes or who the owner is, by any door
	before := scalar[string](r, `select concat_ws('|', b.upi_id, b.email, b.phone, b.razorpay_key_id, b.razorpay_key_secret, b.password_hash) from businesses b
		join staff s on s.business_id=b.id where s.id=$1`, boss)
	evil := obj{"upiId": "me@upi", "upi_id": "me@upi", "razorpayKeyId": "rzp_test_x", "razorpayKeySecret": "x", "email": "me@example.test", "password": "Mine#12345"}
	for _, p := range []string{"/business", "/business/ai", "/business/payments", "/business/settings/checkout", "/business/settings/policies", "/business/settings/gst", "/business/settings/alerts", "/business/settings/ai", "/business/settings/payments"} {
		admin.raw("PUT", p, evil)
	}
	if after := scalar[string](r, `select concat_ws('|', b.upi_id, b.email, b.phone, b.razorpay_key_id, b.razorpay_key_secret, b.password_hash) from businesses b
		join staff s on s.business_id=b.id where s.id=$1`, boss); after != before {
		t.Error("an admin changed the owner's payment or login details")
	}
	admin.ok("DELETE", "/team/"+pid, nil)
	if code, _ := admin.raw("DELETE", "/team/"+pid, nil); code != 404 {
		t.Errorf("deleted twice: %d", code)
	}
	// the owner does all of it to an admin, and it bites at once
	owner.ok("PUT", "/team/"+boss, edit("packer", nil))
	if code := first(admin.raw("GET", "/team", nil)); code == 200 {
		t.Error("a former admin still sees the team")
	}
	owner.ok("DELETE", "/team/"+boss, nil)
	if code, out := admin.do("GET", "/me", nil); code != 401 {
		t.Errorf("a deleted login still works: %d %v", code, out)
	}
	if code, out := r.call(laptop, "", "POST", "/auth/refresh", obj{"refreshToken": admin.refresh}); code != 401 {
		t.Errorf("a deleted login renewed itself: %d %v", code, out)
	}
}

func first(code int, _ string) int { return code }

// everything makes one of each thing a shop keeps and returns their ids.
func (u *user) everything(s shopRig, buyer string) map[string]string {
	u.Helper()
	id := func(o obj) string { return o["id"].(string) }
	ids := map[string]string{}
	ids["products"] = u.product("Sentinel Saree", 50)
	ids["orders"] = id(u.ok("POST", "/orders", order(ids["products"], buyer)))
	ids["links"] = id(u.ok("POST", "/links", obj{"kind": "cart", "title": "Diwali", "items": []obj{{"productId": ids["products"], "qty": 1}}}))
	ids["customers"] = scalar[string](u.rig, `select customer_id::text from orders where id=$1`, ids["orders"])
	ids["enquiries"] = id(u.ok("POST", "/enquiries", obj{"name": "Buyer Two", "phone": buyer, "about": "Mehendi", "details": "Sunday"}))
	u.exec(`insert into offers (business_id, code, kind, value) values ($1,'SAVE10','percent',10)`, s.id)
	ids["offers"] = scalar[string](u.rig, `select id::text from offers where business_id=$1`, s.id)
	ids["broadcasts"] = scalar[string](u.rig, `insert into broadcasts (business_id, name, message, segment, status) values ($1,'Sale','Hello','all','draft') returning id::text`, s.id)
	ids["conversations"] = scalar[string](u.rig, `insert into conversations (business_id, channel, contact_id, contact_name, contact_handle, last_message_at, last_inbound_at)
		values ($1,'whatsapp',$2,'Buyer One',$2,now(),now()) returning id::text`, s.id, "91"+buyer)
	u.exec(`insert into conversation_messages (conversation_id, direction, body) values ($1,'in','hello')`, ids["conversations"])
	ids["ai/drafts"] = scalar[string](u.rig, `insert into ai_drafts (business_id, conversation, draft, conversation_id)
		values ($1,'hello',jsonb_build_object('name','Buyer One','phone',$2::text),$3) returning id::text`, s.id, buyer, ids["conversations"])
	u.ok("POST", "/orders/"+ids["orders"]+"/payment/confirm", obj{"approved": true})
	for _, st := range []string{"packed", "shipped", "delivered"} {
		u.ok("PATCH", "/orders/"+ids["orders"]+"/status", obj{"status": st})
	}
	u.ok("POST", "/invoices", obj{"orderId": ids["orders"]})
	ids["invoices"] = scalar[string](u.rig, `select id::text from invoices where business_id=$1`, s.id)
	ids["returns"] = id(u.ok("POST", "/orders/"+ids["orders"]+"/returns", obj{"kind": "return", "reason": "size", "items": []obj{{"index": 0, "qty": 1}}}))
	ids["refunds"] = scalar[string](u.rig, `insert into refunds (business_id, order_id, amount, method, status) values ($1,$2,1000,'upi','pending') returning id::text`, s.id, ids["orders"])
	ids["team"], _ = u.hire("packer", nil)
	return ids
}

// one of a route's kind of thing: /orders/{id}/ship is about an order.
func fill(rt route, ids map[string]string) (string, bool) {
	kind, _, has := strings.Cut(strings.TrimPrefix(rt.path, "/"), "/{id}")
	if !has {
		return rt.url(), false
	}
	return strings.Replace(rt.path, "{id}", ids[kind], 1), true
}

// snapshot is every row a shop owns, table by table.
func (r *rig) snapshot(shop string, ids map[string]string) string {
	out := ""
	for _, q := range []string{"products", "orders", "order_links", "customers", "enquiries", "offers", "broadcasts", "conversations", "ai_drafts", "invoices", "return_requests", "refunds", "staff", "channel_connections", "subscriptions", "marketing_consents"} {
		out += q + scalar[string](r, `select coalesce(md5(string_agg(t::text, '|' order by t::text)), '') from `+q+` t where business_id=$1`, shop) + "\n"
	}
	return out + scalar[string](r, `select md5(b::text) from businesses b where id=$1`, shop) +
		scalar[string](r, `select coalesce(md5(string_agg(v::text, '|' order by v::text)), '') from product_variants v join products p on p.id=v.product_id where p.business_id=$1`, shop) +
		scalar[string](r, `select md5(string_agg(m::text, '|' order by m::text)) from conversation_messages m where conversation_id=$1`, ids["conversations"])
}

func TestAnotherShopsThings(t *testing.T) {
	r := newRig(t)
	a := r.shop("pro")
	victim := r.login(a.email, laptop)
	ids := victim.everything(a, mobile())
	thief := r.login(r.shop("pro").email, laptop)

	bodies := map[string]any{
		"PUT /products/{id}":                obj{"name": "Stolen", "price": 100},
		"PATCH /products/{id}/stock":        obj{"stockQty": 0},
		"PATCH /products/{id}/trending":     obj{"trending": true},
		"PATCH /offers/{id}":                obj{"active": false},
		"PUT /offers/{id}":                  obj{"code": "SAVE90", "kind": "percent", "value": 90},
		"PATCH /links/{id}":                 obj{"active": false},
		"PATCH /orders/{id}/status":         obj{"status": "cancelled"},
		"POST /orders/{id}/ship":            obj{"courier": "Delhivery", "trackingId": "X1"},
		"POST /orders/{id}/payment/confirm": obj{"approved": true},
		"PATCH /orders/{id}/address":        obj{"address": obj{"line": "9 Thief Lane", "city": "Delhi", "state": "Delhi", "pincode": "110001"}},
		"POST /orders/{id}/returns":         obj{"kind": "return", "reason": "size", "items": []obj{{"index": 0, "qty": 1}}},
		"POST /orders/{id}/refunds":         obj{"amount": 1000, "method": "upi", "reference": "UTR123456789"},
		"POST /returns/{id}/status":         obj{"status": "approved"},
		"POST /returns/{id}/replacement":    obj{},
		"POST /ai/drafts/{id}/confirm":      obj{},
		"POST /refunds/{id}/process":        obj{"method": "upi", "reference": "UTR123456789"},
		"PATCH /customers/{id}":             obj{"segment": "reseller", "riskFlagged": true},
		"PATCH /enquiries/{id}":             obj{"status": "lost"},
		"POST /enquiries/{id}/quote":        obj{"amount": 100, "note": "x"},
		"POST /conversations/{id}/reply":    obj{"text": "hi"},
		"PUT /conversations/{id}/ai":        obj{"paused": true},
		"PUT /team/{id}":                    obj{"name": "Mine", "role": "packer"},
		"POST /team/{id}/pause":             obj{"paused": true},
		"PUT /team/{id}/password":           obj{"password": pass + "z"},
	}
	// steps an order takes before it ships need one that has not
	early := maps.Clone(ids)
	unpaid := order(ids["products"], mobile())
	unpaid["paymentMethod"] = "cod"
	early["orders"] = victim.ok("POST", "/orders", unpaid)["id"].(string)
	idsFor := func(rt route) map[string]string {
		if slices.Contains([]string{"/orders/{id}/status", "/orders/{id}/ship", "/orders/{id}/resend-confirmation", "/orders/{id}/address"}, rt.path) {
			return early
		}
		return ids
	}
	before := r.snapshot(a.id, ids)
	var kept []route
	answers := map[string]string{}
	for _, rt := range routes(t) {
		path, has := fill(rt, idsFor(rt))
		if !has || rt.need[0] == "platform" {
			continue
		}
		if strings.Contains(path, "//") || strings.HasSuffix(path, "/") {
			t.Fatalf("no id to try %s %s with", rt.method, rt.path)
		}
		kept = append(kept, rt)
		code, body := thief.raw(rt.method, path, bodies[rt.method+" "+rt.path])
		answers[rt.method+rt.path] = body
		if code < 400 && !strings.Contains(body, `[]`) || strings.Contains(body, "Sentinel") || strings.Contains(body, "Buyer") {
			t.Errorf("another shop: %s %s gave %d %.120s", rt.method, rt.path, code, body)
		}
		if after := r.snapshot(a.id, ids); after != before {
			t.Errorf("another shop changed something with %s %s:\n%s\n%s", rt.method, rt.path, before, after)
			before = after
		}
	}
	// ids carried in a body instead of the address
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/orders", order(ids["products"], mobile())},
		{"POST", "/orders/bulk-status", obj{"ids": []string{ids["orders"]}, "orderIds": []string{ids["orders"]}, "status": "cancelled"}},
		{"POST", "/invoices", obj{"orderId": ids["orders"]}},
		{"POST", "/links", obj{"kind": "cart", "title": "x", "items": []obj{{"productId": ids["products"], "qty": 1}}}},
		{"GET", "/orders?customer=" + ids["customers"], nil},
		{"GET", "/activity?target=" + ids["orders"], nil},
		{"GET", "/activity?who=" + ids["team"], nil},
	} {
		code, body := thief.raw(c.method, c.path, c.body)
		if strings.Contains(body, "Sentinel") || strings.Contains(body, "Buyer One") {
			t.Errorf("another shop: %s %s gave %d %.160s", c.method, c.path, code, body)
		}
		if after := r.snapshot(a.id, ids); after != before {
			t.Errorf("another shop changed something with %s %s: %d %.120s", c.method, c.path, code, body)
			before = after
		}
	}
	// the same calls are real: the shop itself gets through with most of them
	done := 0
	for _, rt := range kept {
		if rt.method == "DELETE" || strings.Contains(rt.path, "erase") {
			continue
		}
		path, _ := fill(rt, idsFor(rt))
		code, body := victim.raw(rt.method, path, bodies[rt.method+" "+rt.path])
		if code == 404 {
			t.Errorf("the shop itself: %s %s gave 404 %.120s", rt.method, rt.path, body)
		}
		if code < 300 {
			done++
		} else {
			t.Logf("%s %s: the shop itself gets %d %.90s; the other shop %.90s", rt.method, rt.path, code, body, answers[rt.method+rt.path])
		}
	}
	t.Logf("%d routes tried as another shop, %d of them go through for the shop itself", len(kept), done)
}

func TestHiddenNumbersStayHidden(t *testing.T) {
	r := newRig(t)
	s := r.shop("pro")
	owner := r.login(s.email, laptop)
	buyer := "98" + fmt.Sprintf("%08d", 10_000_000+rand.IntN(80_000_000))
	ids := owner.everything(s, buyer)
	owner.exec(`update products set reseller_price=43219 where business_id=$1`, s.id)
	id, helper := owner.hire("custom", obj{"perms": switches, "hidePhones": true})

	gets := func(u *user, look func(at, body string)) (n int) {
		for _, rt := range routes(t) {
			if rt.method != "GET" || rt.need[0] == "platform" {
				continue
			}
			path, _ := fill(rt, ids)
			if code, body := u.raw("GET", path, nil); code == 200 {
				n++
				look(rt.path, body)
			}
		}
		return n
	}
	seen := 0
	gets(owner, func(_, body string) {
		if strings.Contains(body, buyer) {
			seen++
		}
	})
	if seen < 6 {
		t.Fatalf("the owner sees the number in only %d answers, so this proves nothing", seen)
	}
	n := gets(helper, func(at, body string) {
		if strings.Contains(body, buyer) || strings.Contains(body, buyer[:9]) {
			t.Errorf("GET %s sends a hidden number: %.300s", at, body[max(0, strings.Index(body, buyer[:9])-150):])
		}
	})
	t.Logf("%d answers read, the owner's hold the number in %d", n, seen)

	// searching part by part must not spell the number out
	for _, path := range []string{"/orders?search=", "/customers?search="} {
		for _, part := range []string{buyer[2:7], buyer[:6], buyer[:9], "+91" + buyer[:5], buyer[4:]} {
			if _, body := helper.raw("GET", path+strings.ReplaceAll(part, "+", "%2B"), nil); strings.Contains(body, "Buyer One") {
				t.Errorf("GET %s%s…: part of a hidden number finds its buyer", path, part[:3])
			}
		}
		// the whole number, from a buyer on the phone, still finds them
		if _, body := helper.raw("GET", path+buyer, nil); !strings.Contains(body, "Buyer One") {
			t.Errorf("GET %s with the whole number finds nobody", path)
		}
		if _, body := helper.raw("GET", path+"buyer", nil); !strings.Contains(body, "Buyer One") {
			t.Errorf("GET %s by name finds nobody", path)
		}
		if _, body := owner.raw("GET", path+buyer[2:7], nil); !strings.Contains(body, "Buyer One") {
			t.Errorf("GET %s: the owner lost searching by part of a number", path)
		}
	}

	// without Sales and Products: no earnings, no bulk price, anywhere
	rest := slices.DeleteFunc(slices.Clone(switches), func(s string) bool { return s == "sales" || s == "catalog" })
	owner.ok("PUT", "/team/"+id, obj{"name": "Helper", "role": "custom", "perms": rest})
	gets(helper, func(at, body string) {
		for _, secret := range []string{"43219", "monthRevenue", "todayRevenue", "totalSpent", "repeatRatePercent", "rtoMeter", "asha@okaxis", s.email, s.mobile} {
			// an invoice carries the shop's own number: it is printed for the buyer
			if strings.Contains(body, secret) && !(secret == s.mobile && at == "/invoices/{id}") {
				t.Errorf("GET %s sends %s to someone without Sales or Products", at, secret)
			}
		}
	})
}
