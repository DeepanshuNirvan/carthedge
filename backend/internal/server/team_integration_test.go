//go:build integration

package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
)

// The whole of team logins over HTTP, against a running server and its
// database (never the live one):
//
//	TEST_BASE_URL=http://localhost:8080 TEST_DATABASE_URL=postgres://… \
//	  go test -tags integration ./internal/server/

type obj = map[string]any

type rig struct {
	*testing.T
	base string
	db   *pgxpool.Pool
}

func newRig(t *testing.T) *rig {
	base, url := os.Getenv("TEST_BASE_URL"), os.Getenv("TEST_DATABASE_URL")
	if base == "" || url == "" {
		t.Skip("TEST_BASE_URL and TEST_DATABASE_URL are not set")
	}
	db, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	t.Parallel()
	return &rig{T: t, base: base + "/api/v1", db: db}
}

const (
	laptop = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/140.0"
	phone  = "Mozilla/5.0 (Linux; Android 15) Chrome/140.0 Mobile Safari/537.36"
	pass   = "Kurti#Rack42"
)

// user is one signed-in device.
type user struct {
	*rig
	ua, token, refresh string
}

func (r *rig) call(ua, token, method, path string, body any) (int, obj) {
	r.Helper()
	raw, _ := json.Marshal(body)
	if body == nil {
		raw = nil
	}
	url := r.base + path
	if strings.HasPrefix(path, "/p/") { // the buyer's side sits beside the API
		url = strings.TrimSuffix(r.base, "/api/v1") + path
	}
	req, _ := http.NewRequest(method, url, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ua)
	// every call from an address of its own: the per-IP limits are not under test
	req.Header.Set("CF-Connecting-IP", fmt.Sprintf("10.%d.%d.%d", rand.IntN(250), rand.IntN(250), rand.IntN(250)))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		r.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	out := obj{}
	json.Unmarshal(data, &out)
	return res.StatusCode, out
}

func (u *user) do(method, path string, body any) (int, obj) {
	u.Helper()
	return u.call(u.ua, u.token, method, path, body)
}

// ok is do for a call that must work.
func (u *user) ok(method, path string, body any) obj {
	u.Helper()
	code, out := u.do(method, path, body)
	if code >= 300 {
		u.Fatalf("%s %s: %d %v", method, path, code, out)
	}
	return out
}

func (r *rig) exec(sql string, args ...any) {
	r.Helper()
	if _, err := r.db.Exec(context.Background(), sql, args...); err != nil {
		r.Fatal(err)
	}
}

func scalar[T any](r *rig, sql string, args ...any) (v T) {
	r.Helper()
	if err := r.db.QueryRow(context.Background(), sql, args...).Scan(&v); err != nil {
		r.Fatalf("%s: %v", sql, err)
	}
	return v
}

func mobile() string { return fmt.Sprintf("9%09d", rand.IntN(1_000_000_000)) }

type shopRig struct {
	id, email, mobile string
}

// shop is a new seller on a plan.
func (r *rig) shop(plan string) shopRig {
	r.Helper()
	s := shopRig{email: fmt.Sprintf("t%d@example.test", rand.Uint64()), mobile: mobile()}
	hash, _ := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.MinCost)
	s.id = scalar[string](r, `insert into businesses (code, name, owner_name, email, email_normalized, phone, password_hash, upi_id, address, city, state, pincode)
		values ($1,'Test Shop','Asha',$2,$2,$3,$4,'asha@okaxis','1 Road','Jaipur','Rajasthan','302001') returning id::text`,
		fmt.Sprintf("t-%x", rand.Uint64()), s.email, s.mobile, string(hash))
	r.exec(`insert into subscriptions (business_id, plan_id, status, ends_at, order_quota, ai_chats)
		select $1, id, 'active', now() + interval '30 days', 5000, 500 from plans where code=$2`, s.id, plan)
	return s
}

func (r *rig) login(who, ua string) *user {
	r.Helper()
	code, out := r.call(ua, "", "POST", "/auth/login", obj{"email": who, "password": pass})
	if code != 200 || out["accessToken"] == nil {
		r.Fatalf("login %s: %d %v", who, code, out)
	}
	return &user{rig: r, ua: ua, token: out["accessToken"].(string), refresh: out["refreshToken"].(string)}
}

// hire adds someone and takes them through their link.
func (u *user) hire(role string, extra obj) (id string, them *user) {
	u.Helper()
	m := mobile()
	in := obj{"name": strings.Title(role) + " " + m[7:], "mobile": m, "role": role}
	for k, v := range extra {
		in[k] = v
	}
	out := u.ok("POST", "/team", in)
	_, token, _ := strings.Cut(out["link"].(string), "token=")
	code, s := u.call(laptop, "", "POST", "/join", obj{"token": token, "mobile": m, "password": pass})
	if code != 200 {
		u.Fatalf("join: %d %v", code, s)
	}
	return out["member"].(obj)["id"].(string), &user{rig: u.rig, ua: laptop, token: s["accessToken"].(string), refresh: s["refreshToken"].(string)}
}

func (u *user) product(name string, stock int) string {
	u.Helper()
	return u.ok("POST", "/products", obj{"name": name, "price": 50000, "resellerPrice": 40000, "stockQty": stock})["id"].(string)
}

func order(productID, phone string) obj {
	return obj{"name": "Buyer One", "phone": phone, "address": obj{"line": "2 Lane", "city": "Jaipur", "state": "Rajasthan", "pincode": "302001"},
		"items": []obj{{"productId": productID, "qty": 1}}, "paymentMethod": "prepaid"}
}

// at runs the same moment for everyone and returns each one's answer.
func at[T any](n int, fn func(i int) T) []T {
	out := make([]T, n)
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		ready.Add(1)
		done.Add(1)
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			out[i] = fn(i)
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
	return out
}

func count(codes []int, code int) (n int) {
	for _, c := range codes {
		if c == code {
			n++
		}
	}
	return n
}

func TestOwnerDevices(t *testing.T) {
	r := newRig(t)
	s := r.shop("starter")
	first, onPhone := r.login(s.email, laptop), r.login(s.mobile, phone)
	first.ok("GET", "/me", nil)
	onPhone.ok("GET", "/me", nil) // a phone beside a computer is fine

	second := r.login(s.email, laptop)
	if code, out := first.do("GET", "/orders", nil); code != 401 || out["code"] != "signedInElsewhere" {
		t.Errorf("first computer after a second one signed in: %d %v", code, out)
	}
	if code, out := r.call(laptop, "", "POST", "/auth/refresh", obj{"refreshToken": first.refresh}); code != 401 || out["code"] != "signedInElsewhere" {
		t.Errorf("its refresh token: %d %v", code, out)
	}
	second.ok("GET", "/me", nil)
	onPhone.ok("GET", "/me", nil)

	// refreshing keeps the login; signing out ends it for good
	code, out := r.call(laptop, "", "POST", "/auth/refresh", obj{"refreshToken": second.refresh})
	if code != 200 {
		t.Fatalf("refresh: %d %v", code, out)
	}
	second.ok("GET", "/me", nil)
	r.call(laptop, "", "POST", "/auth/logout", obj{"refreshToken": out["refreshToken"]})
	if code, out := second.do("GET", "/me", nil); code != 401 || out["code"] != "signedOut" {
		t.Errorf("after signing out: %d %v", code, out)
	}

	// ten logins at once leave exactly one signed in (more than that in the same
	// instant is what the guard against guessing stops, cache.LoginFails)
	all := at(10, func(int) *user { return r.login(s.email, laptop) })
	in := 0
	for _, u := range all {
		if code, _ := u.do("GET", "/me", nil); code == 200 {
			in++
		}
	}
	if in != 1 {
		t.Errorf("%d of 10 simultaneous logins stayed in, want 1", in)
	}
}

// A login from before this feature has no session row. It must go on working
// until the owner signs in again on the same kind of device.
func TestOldLoginLivesOn(t *testing.T) {
	r := newRig(t)
	url := os.Getenv("TEST_REDIS_URL")
	opt, err := redis.ParseURL(url)
	if url == "" || err != nil {
		t.Skip("TEST_REDIS_URL (the one the server uses) is not set")
	}
	rdb := redis.NewClient(opt)
	defer rdb.Close()
	s := r.shop("starter")
	// what the build before this one stored: business | code | issued
	old := fmt.Sprintf("%064x", rand.Uint64())
	rdb.Set(context.Background(), "auth:refresh:"+old, fmt.Sprintf("%s|t-old|%d", s.id, time.Now().UnixMilli()), time.Hour)
	code, out := r.call(laptop, "", "POST", "/auth/refresh", obj{"refreshToken": old})
	if code != 200 {
		t.Fatalf("an old login: %d %v", code, out)
	}
	u := &user{rig: r, ua: laptop, token: out["accessToken"].(string), refresh: out["refreshToken"].(string)}
	u.ok("GET", "/orders", nil)
	r.login(s.email, phone).ok("GET", "/me", nil)
	u.ok("GET", "/orders", nil) // a phone beside it is fine
	newer := r.login(s.email, laptop)
	newer.ok("GET", "/me", nil)
	if code, out := u.do("GET", "/orders", nil); code != 401 || out["code"] != "signedInElsewhere" {
		t.Errorf("an old login after a new one on another computer: %d %v", code, out)
	}
	if code, _ := r.call(laptop, "", "POST", "/auth/refresh", obj{"refreshToken": u.refresh}); code != 401 {
		t.Errorf("its refresh token: %d", code)
	}
	// and it stays out when the owner logs out of the newer one
	newer.do("POST", "/auth/logout", obj{"refreshToken": newer.refresh})
	if code, _ := newer.do("GET", "/me", nil); code != 401 {
		t.Errorf("the newer login after logging out: %d", code)
	}
	if code, _ := u.do("GET", "/orders", nil); code != 401 {
		t.Errorf("the old login came back after a logout: %d", code)
	}
	if code, _ := r.call(laptop, "", "POST", "/auth/refresh", obj{"refreshToken": u.refresh}); code != 401 {
		t.Errorf("its refresh token came back after a logout: %d", code)
	}
	if devices := r.login(s.email, phone).ok("GET", "/team", nil)["ownerDevices"].([]any); len(devices) != 1 {
		t.Errorf("a logged-out computer is still listed: %v", devices)
	}
}

func TestInvite(t *testing.T) {
	r := newRig(t)
	s := r.shop("scale")
	owner := r.login(s.email, laptop)
	m := mobile()
	out := owner.ok("POST", "/team", obj{"name": "Kinjal", "mobile": m, "role": "packer"})
	member := out["member"].(obj)
	_, token, _ := strings.Cut(out["link"].(string), "token=")

	if code, in := r.call(phone, "", "GET", "/join?token="+token, nil); code != 200 || in["name"] != "Kinjal" || in["shop"] != "Test Shop" {
		t.Errorf("invite page: %d %v", code, in)
	}
	join := func(token, mobile string) int {
		code, _ := r.call(phone, "", "POST", "/join", obj{"token": token, "mobile": mobile, "password": pass})
		return code
	}
	if code := join(token, "9000000001"); code != 400 {
		t.Errorf("another number used the link: %d", code)
	}
	if code := join("nope", m); code != 400 {
		t.Errorf("a made-up link: %d", code)
	}
	if code, _ := r.call(laptop, "", "POST", "/auth/login", obj{"email": m, "password": pass}); code != 401 {
		t.Errorf("signed in before joining: %d", code)
	}
	// opened twice in the same moment, it works once
	if codes := at(6, func(int) int { return join(token, m) }); count(codes, 200) != 1 {
		t.Errorf("one link opened six times at once: %v", codes)
	}
	// a new link replaces the password and signs the old device out
	kinjal := r.login(m, phone)
	link := owner.ok("POST", "/team/"+member["id"].(string)+"/link", nil)["link"].(string)
	if code, _ := kinjal.do("GET", "/me", nil); code != 401 {
		t.Errorf("still signed in after a password reset: %d", code)
	}
	r.exec(`update staff set invite_expires_at = now() - interval '1 minute' where id=$1`, member["id"])
	_, token, _ = strings.Cut(link, "token=")
	if code := join(token, m); code != 400 {
		t.Errorf("an expired link: %d", code)
	}
}

func TestHelperLogin(t *testing.T) {
	r := newRig(t)
	s := r.shop("scale")
	owner := r.login(s.email, laptop)
	id, packer := owner.hire("packer", nil)
	m := scalar[string](r, `select phone from staff where id=$1`, id)

	// one device, whatever kind
	onPhone := r.login(m, phone)
	if code, out := packer.do("GET", "/me", nil); code != 401 || out["code"] != "signedInElsewhere" {
		t.Errorf("a helper on two devices: %d %v", code, out)
	}
	me := onPhone.ok("GET", "/me", nil)
	if me["role"] != "packer" || fmt.Sprint(me["perms"]) != "[orders]" {
		t.Errorf("me: %v", me)
	}
	// paused, opened again, removed: each counts on the very next click
	owner.ok("POST", "/team/"+id+"/pause", obj{"paused": true})
	if code, out := onPhone.do("GET", "/orders", nil); code != 401 || out["code"] != "loginPaused" {
		t.Errorf("a paused helper: %d %v", code, out)
	}
	if code, out := r.call(phone, "", "POST", "/auth/login", obj{"email": m, "password": pass}); code != 403 || out["code"] != "loginPaused" {
		t.Errorf("a paused helper signing in: %d %v", code, out)
	}
	owner.ok("POST", "/team/"+id+"/pause", obj{"paused": false})
	back := r.login(m, phone)
	back.ok("GET", "/orders", nil)
	// more allowed: counts at once, without signing in again
	owner.ok("PUT", "/team/"+id, obj{"name": "Kinjal", "mobile": m, "role": "custom", "perms": []string{"orders", "customers"}})
	back.ok("GET", "/customers", nil)
	owner.ok("DELETE", "/team/"+id, nil)
	if code, _ := back.do("GET", "/orders", nil); code != 401 {
		t.Errorf("a removed helper: %d", code)
	}
	if code, _ := r.call(phone, "", "POST", "/auth/refresh", obj{"refreshToken": back.refresh}); code != 401 {
		t.Errorf("a removed helper's refresh token: %d", code)
	}
}

// One number can work for several shops: it is asked which.
func TestNumberWithTwoShops(t *testing.T) {
	r := newRig(t)
	a, b := r.shop("starter"), r.shop("starter")
	m := mobile()
	for _, s := range []shopRig{a, b} {
		out := r.login(s.email, laptop).ok("POST", "/team", obj{"name": "CA Mehta", "mobile": m, "role": "accountant"})
		_, token, _ := strings.Cut(out["link"].(string), "token=")
		r.call(laptop, "", "POST", "/join", obj{"token": token, "mobile": m, "password": pass})
	}
	code, out := r.call(laptop, "", "POST", "/auth/login", obj{"email": m, "password": pass})
	choices, _ := out["choose"].([]any)
	if code != 200 || len(choices) != 2 || out["accessToken"] != nil {
		t.Fatalf("no choice offered: %d %v", code, out)
	}
	pick := choices[1].(obj)["id"]
	code, out = r.call(laptop, "", "POST", "/auth/login", obj{"email": m, "password": pass, "pick": pick})
	if code != 200 || out["businessId"] != b.id {
		t.Errorf("picked the second shop: %d %v", code, out)
	}
	if code, _ := r.call(laptop, "", "POST", "/auth/login", obj{"email": m, "password": "Wrong#Pass9", "pick": pick}); code != 401 {
		t.Errorf("a wrong password with a pick: %d", code)
	}
}

func TestSeats(t *testing.T) {
	r := newRig(t)
	add := func(u *user, role string) int {
		code, _ := u.do("POST", "/team", obj{"name": "Someone", "mobile": mobile(), "role": role, "perms": []string{"orders"}})
		return code
	}
	starter := r.login(r.shop("starter").email, laptop)
	if got := []int{add(starter, "packer"), add(starter, "admin"), add(starter, "accountant"), add(starter, "accountant")}; !slices.Equal(got, []int{409, 409, 201, 409}) {
		t.Errorf("starter: %v", got)
	}
	// ten people added at once never pass the plan's four
	s := r.shop("scale")
	owner := r.login(s.email, laptop)
	if codes := at(10, func(int) int { return add(owner, "packer") }); count(codes, 201) != 4 || count(codes, 409) != 6 {
		t.Errorf("ten at once on four seats: %v", codes)
	}
	// moving to a smaller plan pauses the newest, and moving back reopens them
	r.exec(`update subscriptions set plan_id=(select id from plans where code='growth') where business_id=$1`, s.id)
	waiting := func() (n int) {
		for _, m := range owner.ok("GET", "/team", nil)["members"].([]any) {
			if m.(obj)["status"] == "waiting" {
				n++
			}
		}
		return n
	}
	if n := waiting(); n != 2 {
		t.Errorf("growth has 2 helpers of 4: %d waiting", n)
	}
	r.exec(`update subscriptions set plan_id=(select id from plans where code='scale') where business_id=$1`, s.id)
	if n := waiting(); n != 0 {
		t.Errorf("back on scale: %d waiting", n)
	}
}

func TestPermissions(t *testing.T) {
	r := newRig(t)
	s := r.shop("scale")
	owner := r.login(s.email, laptop)
	pid := owner.product("Rose Kurti", 20)
	oid := owner.ok("POST", "/orders", order(pid, "9811122233"))["id"].(string)
	_, packer := owner.hire("packer", obj{"hidePhones": true})
	_, ca := owner.hire("accountant", nil)
	_, admin := owner.hire("admin", nil)
	_, manager := owner.hire("manager", nil)
	_, desk := owner.hire("custom", obj{"perms": []string{"orders", "customers"}})

	for _, c := range []struct {
		who          *user
		name         string
		method, path string
		body         any
		want         int
	}{
		{packer, "packer", "GET", "/orders", nil, 200},
		{packer, "packer", "GET", "/orders/" + oid, nil, 200},
		{packer, "packer", "PATCH", "/orders/" + oid + "/status", obj{"status": "confirmed"}, 200},
		{packer, "packer", "GET", "/customers", nil, 403},
		{packer, "packer", "GET", "/analytics/sales", nil, 403},
		{packer, "packer", "GET", "/reports/monthly", nil, 403},
		{packer, "packer", "GET", "/invoices", nil, 403},
		{packer, "packer", "PUT", "/products/" + pid, obj{"name": "X", "price": 1}, 403},
		{packer, "packer", "PATCH", "/products/" + pid + "/stock", obj{"stockQty": 1}, 403},
		{packer, "packer", "POST", "/orders/" + oid + "/payment/confirm", obj{"approved": true}, 403},
		{packer, "packer", "POST", "/orders/" + oid + "/refunds", obj{"amount": 100}, 403},
		{packer, "packer", "PUT", "/business", obj{"name": "Mine"}, 403},
		{packer, "packer", "PUT", "/business/payments", obj{"upiId": "me@upi"}, 403},
		{packer, "packer", "GET", "/team", nil, 403},
		{packer, "packer", "GET", "/activity", nil, 403},
		{packer, "packer", "GET", "/account/export", nil, 403},
		{packer, "packer", "POST", "/subscription/cancel", nil, 403},
		{manager, "manager", "GET", "/customers", nil, 200},
		{manager, "manager", "GET", "/analytics/sales", nil, 403},
		{manager, "manager", "POST", "/orders/" + oid + "/refunds", obj{"amount": 100}, 403},
		{ca, "accountant", "GET", "/invoices", nil, 200},
		{ca, "accountant", "GET", "/reports/monthly", nil, 200},
		{ca, "accountant", "POST", "/invoices", obj{"orderId": oid}, 403},
		{ca, "accountant", "GET", "/orders", nil, 403},
		{ca, "accountant", "GET", "/orders/" + oid, nil, 200}, // an old invoice is drawn from its order
		{desk, "desk", "GET", "/orders?customer=nonsense", nil, 400},
		{admin, "admin", "PUT", "/business", obj{"city": "Udaipur"}, 200},
		{admin, "admin", "GET", "/activity", nil, 200},
		{admin, "admin", "PUT", "/business/payments", obj{"upiId": "me@upi"}, 403},
		{admin, "admin", "POST", "/account/delete", obj{"password": pass}, 403},
		{admin, "admin", "GET", "/account/export", nil, 403},
		{admin, "admin", "POST", "/team", obj{"name": "Another", "mobile": mobile(), "role": "admin"}, 403},
	} {
		if code, out := c.who.do(c.method, c.path, c.body); code != c.want {
			t.Errorf("%s %s %s: %d %v, want %d", c.name, c.method, c.path, code, out, c.want)
		}
	}

	// what is not theirs is not in the answer either
	if o := packer.ok("GET", "/orders/"+oid, nil); strings.Contains(o["customerPhone"].(string), "1112223") {
		t.Errorf("a hidden number was sent: %v", o["customerPhone"])
	}
	dash := packer.ok("GET", "/dashboard", nil)
	if dash["monthRevenue"] != nil || dash["todayRevenue"] != nil {
		t.Errorf("earnings sent to a packer: %v", dash)
	}
	if owner.ok("GET", "/dashboard", nil)["monthRevenue"] == nil {
		t.Error("the owner lost their earnings")
	}
	for _, p := range packer.ok("GET", "/products", nil)["products"].([]any) {
		if p.(obj)["resellerPrice"] != nil {
			t.Errorf("the reseller price sent to a packer: %v", p)
		}
	}
	for _, c := range desk.ok("GET", "/customers", nil)["customers"].([]any) {
		if c.(obj)["totalSpent"] != nil {
			t.Errorf("a buyer's total sent to someone without sales: %v", c)
		}
	}
	if b := packer.ok("GET", "/business", nil); b["upiId"] != "" || b["email"] != "" || b["ownerName"] != "" {
		t.Errorf("the owner's details sent to a packer: %v", b)
	}
	// another shop's helper cannot reach this order
	other := r.login(r.shop("scale").email, laptop)
	if code, _ := other.do("GET", "/orders/"+oid, nil); code != 404 {
		t.Errorf("another shop read this order: %d", code)
	}
	if code, _ := other.do("GET", "/activity?target="+oid, nil); code != 200 {
		t.Errorf("activity: %d", code)
	}
}

func TestActivity(t *testing.T) {
	r := newRig(t)
	s := r.shop("scale")
	owner := r.login(s.email, laptop)
	pid := owner.product("Blue Saree", 10)
	_, manager := owner.hire("manager", nil)
	name := manager.ok("GET", "/me", nil)["name"]

	id := manager.ok("GET", "/me", nil)["id"].(string)
	owner.ok("PUT", "/team/"+id, obj{"name": name, "role": "custom", "perms": []string{"orders", "catalog", "sales"}})

	oid := manager.ok("POST", "/orders", order(pid, "9811100000"))["id"].(string)
	manager.ok("PATCH", "/orders/"+oid+"/status", obj{"status": "confirmed"})
	manager.do("PATCH", "/orders/"+oid+"/status", obj{"status": "nonsense"}) // refused: no line
	manager.do("GET", "/invoices", nil)                                      // not theirs: no line
	owner.ok("POST", "/orders/"+oid+"/payment/confirm", obj{"approved": true})
	manager.ok("PUT", "/products/"+pid, obj{"name": "Blue Saree", "price": 60000, "resellerPrice": 40000})
	owner.ok("PUT", "/business/payments", obj{"upiId": "ashashop@okaxis"})
	owner.ok("PUT", "/business/settings/checkout", obj{"codFee": obj{"kind": "flat", "value": 5000}})

	lines := owner.ok("GET", "/activity?limit=100", nil)["activity"].([]any)
	find := func(action string) obj {
		for _, l := range lines {
			if l.(obj)["action"] == action {
				return l.(obj)
			}
		}
		t.Errorf("no %s in the log", action)
		return obj{"detail": obj{}}
	}
	if l := find("order.create"); l["actor"] != name || l["targetId"] != oid || !strings.HasPrefix(fmt.Sprint(l["target"]), "CH-") {
		t.Errorf("order.create: %v", l)
	}
	if l := find("order.status"); l["actor"] != name || l["detail"].(obj)["from"] != "new" || l["detail"].(obj)["to"] != "confirmed" {
		t.Errorf("order.status: %v", l)
	}
	if l := find("payment.confirm"); l["actor"] != "Owner" || l["detail"].(obj)["approved"] != true || l["detail"].(obj)["amount"] == nil {
		t.Errorf("payment.confirm: %v", l)
	}
	if l := find("product.update"); fmt.Sprint(l["detail"]) != "map[changes:[map[field:price from:50000 to:60000]]]" {
		t.Errorf("product.update: %v", l["detail"])
	}
	if l := find("settings.payments"); !strings.Contains(fmt.Sprint(l), "from:asha@okaxis to:ashashop@okaxis") {
		t.Errorf("settings.payments: %v", l)
	}
	if l := find("settings.section"); l["target"] != "checkout" || !strings.Contains(fmt.Sprint(l["detail"]), "codFee") {
		t.Errorf("settings.section: %v", l)
	}
	find("login.ok")
	find("team.add")
	if l := find("team.update")["detail"].(obj); fmt.Sprint(l["gained"]) != "[sales]" || !strings.Contains(fmt.Sprint(l["lost"]), "customers") {
		t.Errorf("a change of access does not say which: %v", l)
	}
	statuses := 0
	for _, l := range lines {
		if l.(obj)["action"] == "order.status" {
			statuses++
		}
	}
	if statuses != 1 {
		t.Errorf("%d order.status lines, want 1", statuses)
	}

	// filters, and a second page that neither repeats nor skips
	for q, want := range map[string]string{"kind=catalog": "product.", "kind=money": "payment.", "kind=team": "", "target=" + oid: ""} {
		got := owner.ok("GET", "/activity?"+q, nil)["activity"].([]any)
		if len(got) == 0 || !strings.HasPrefix(got[0].(obj)["action"].(string), want) {
			t.Errorf("activity?%s: %v", q, got)
		}
	}
	page := owner.ok("GET", "/activity?limit=3", nil)["activity"].([]any)
	next := owner.ok("GET", fmt.Sprintf("/activity?limit=3&before=%.0f", page[2].(obj)["id"]), nil)["activity"].([]any)
	if next[0].(obj)["id"] != lines[3].(obj)["id"] {
		t.Errorf("second page starts at %v, want %v", next[0].(obj)["id"], lines[3].(obj)["id"])
	}

	// the order's own history names people to the shop, never to the buyer
	o := owner.ok("GET", "/orders/"+oid, nil)
	if !strings.Contains(fmt.Sprint(o["events"]), fmt.Sprint(name)) {
		t.Errorf("order history: %v", o["events"])
	}
	_, track := r.call(phone, "", "GET", fmt.Sprintf("/p/orders/%s/track?phone=9811100000", o["code"]), nil)
	if s := fmt.Sprint(track); strings.Contains(s, "actor") || strings.Contains(s, fmt.Sprint(name)) {
		t.Errorf("the buyer's page names the team: %v", track)
	}
}

// Several people on the same thing in the same moment.
func TestTogether(t *testing.T) {
	r := newRig(t)
	s := r.shop("scale")
	owner := r.login(s.email, laptop)
	ids := [4]*user{owner}
	for i := range 3 {
		_, ids[i+1] = owner.hire("custom", obj{"perms": []string{"orders", "payments", "catalog", "customers", "offers"}})
	}
	pid := owner.product("Green Dupatta", 50)
	newOrder := func() string {
		r.Helper()
		return owner.ok("POST", "/orders", order(pid, mobile()))["id"].(string)
	}
	events := func(oid, status string) int {
		return scalar[int](r, `select count(*) from order_events where order_id=$1 and status=$2`, oid, status)
	}
	all := func(fn func(u *user) (int, obj)) []int {
		return at(8, func(i int) int { code, _ := fn(ids[i%4]); return code })
	}

	oid := newOrder()
	codes := all(func(u *user) (int, obj) { return u.do("PATCH", "/orders/"+oid+"/status", obj{"status": "confirmed"}) })
	if count(codes, 200) == 0 || count(codes, 200)+count(codes, 409) != 8 || events(oid, "confirmed") != 1 {
		t.Errorf("confirming together: %v, %d events", codes, events(oid, "confirmed"))
	}
	codes = all(func(u *user) (int, obj) {
		return u.do("POST", "/orders/"+oid+"/payment/confirm", obj{"approved": true})
	})
	if count(codes, 200) != 8 || scalar[int](r, `select count(*) from order_events where order_id=$1 and note like '%second payment%'`, oid) != 0 {
		t.Errorf("confirming one payment together: %v, or a false 'paid twice'", codes)
	}
	codes = all(func(u *user) (int, obj) {
		return u.do("POST", "/orders/"+oid+"/ship", obj{"courierName": "Delhivery", "trackingId": "D1"})
	})
	if count(codes, 200) != 1 || count(codes, 409) != 7 || events(oid, "shipped") != 1 {
		t.Errorf("shipping together: %v, %d events", codes, events(oid, "shipped"))
	}
	if code, out := owner.do("POST", "/orders/"+oid+"/ship", obj{"courierName": "X", "trackingId": "2"}); code != 409 || out["code"] != "changed" {
		t.Errorf("shipping again later: %d %v", code, out)
	}

	// cancelling puts the stock back once
	oid = newOrder()
	before := scalar[int](r, `select stock_qty from products where id=$1`, pid)
	all(func(u *user) (int, obj) { return u.do("PATCH", "/orders/"+oid+"/status", obj{"status": "cancelled"}) })
	if after := scalar[int](r, `select stock_qty from products where id=$1`, pid); after != before+1 {
		t.Errorf("cancelled together: stock %d, was %d", after, before)
	}

	// approve against reject: the first stands, whichever it is
	for range 5 {
		oid = newOrder()
		r.exec(`update orders set payment_status='claimed', payment_ref='UTR1' where id=$1`, oid)
		codes = at(2, func(i int) int {
			code, _ := ids[i].do("POST", "/orders/"+oid+"/payment/confirm", obj{"approved": i == 0, "was": "claimed"})
			return code
		})
		status := scalar[string](r, `select payment_status from orders where id=$1`, oid)
		if want := map[string][]int{"paid": {200, 409}, "pending": {409, 200}}[status]; !slices.Equal(codes, want) {
			t.Errorf("approve against reject: %v ended %s", codes, status)
		}
	}

	// the same refund entered by four people is recorded once
	oid = newOrder()
	owner.ok("POST", "/orders/"+oid+"/payment/confirm", obj{"approved": true})
	left := owner.ok("GET", "/orders/"+oid+"/aftersale", nil)["refundable"]
	codes = all(func(u *user) (int, obj) {
		return u.do("POST", "/orders/"+oid+"/refunds", obj{"amount": 10000, "method": "upi", "left": left})
	})
	if n := scalar[int](r, `select count(*) from refunds where order_id=$1`, oid); n != 1 || count(codes, 409) != 7 {
		t.Errorf("one refund entered eight times: %v, %d recorded", codes, n)
	}

	// the same order typed in by several people
	in := order(pid, mobile())
	codes = all(func(u *user) (int, obj) { return u.do("POST", "/orders", in) })
	if count(codes, 201) != 1 || count(codes, 409) != 7 {
		t.Errorf("the same order typed in eight times: %v", codes)
	}
	in["again"] = true
	owner.ok("POST", "/orders", in)

	// an item edited by everyone: one save, seven told who was first
	rev := owner.ok("GET", "/products/"+pid, nil)["rev"]
	codes = all(func(u *user) (int, obj) {
		return u.do("PUT", "/products/"+pid, obj{"name": "Green Dupatta", "price": 45000, "rev": rev})
	})
	if count(codes, 200) != 1 || count(codes, 409) != 7 {
		t.Errorf("one item saved by eight at once: %v", codes)
	}
	if code, out := ids[1].do("PUT", "/products/"+pid, obj{"name": "Old", "price": 1, "rev": rev}); code != 409 || out["code"] != "changed" ||
		!strings.Contains(fmt.Sprint(out["error"]), "changed this while you were editing it") {
		t.Errorf("saving an old copy: %d %v", code, out)
	}
	// a count typed over one that an order has moved
	r.exec(`update products set stock_qty=8 where id=$1`, pid)
	if code, out := owner.do("PATCH", "/products/"+pid+"/stock", obj{"stockQty": 30, "stockWas": 10}); code != 409 || !strings.Contains(fmt.Sprint(out["error"]), "8 left now") {
		t.Errorf("a stale stock count: %d %v", code, out)
	}
	owner.ok("PATCH", "/products/"+pid+"/stock", obj{"stockQty": 30, "stockWas": 8})

	// the last piece, ordered by everyone
	last := owner.product("Last One", 1)
	codes = at(8, func(i int) int { code, _ := ids[i%4].do("POST", "/orders", order(last, mobile())); return code })
	if count(codes, 201) != 1 || scalar[int](r, `select stock_qty from products where id=$1`, last) != 0 {
		t.Errorf("the last piece ordered eight times: %v", codes)
	}

	// settings and coupons
	rev = owner.ok("GET", "/business", nil)["revs"].(obj)["checkout"]
	owner.ok("PUT", "/business/settings/checkout?rev="+rev.(string), obj{"codFee": obj{"kind": "flat", "value": 4000}})
	if code, out := owner.do("PUT", "/business/settings/checkout?rev="+rev.(string), obj{"codFee": obj{"kind": "flat", "value": 1000}}); code != 409 || out["code"] != "changed" {
		t.Errorf("settings saved from an old copy: %d %v", code, out)
	}
	offer := owner.ok("POST", "/offers", obj{"code": "DIWALI", "kind": "percent", "value": 10})
	codes = all(func(u *user) (int, obj) {
		return u.do("PUT", "/offers/"+offer["id"].(string), obj{"code": "DIWALI", "kind": "percent", "value": 15, "active": true, "rev": offer["rev"]})
	})
	if count(codes, 200) != 1 || count(codes, 409) != 7 {
		t.Errorf("one coupon saved by eight at once: %v", codes)
	}

	// the address on screen is not the one on the order any more
	oid = newOrder()
	was := owner.ok("GET", "/orders/"+oid, nil)["address"]
	addr := func(line string) obj {
		return obj{"line": line, "city": "Jaipur", "state": "Rajasthan", "pincode": "302001"}
	}
	codes = at(4, func(i int) int {
		code, _ := ids[i].do("PATCH", "/orders/"+oid+"/address", obj{"address": addr(fmt.Sprintf("%d Lane", i+10)), "was": was})
		return code
	})
	if count(codes, 200) != 1 || count(codes, 409) != 3 {
		t.Errorf("one address changed by four at once: %v", codes)
	}
}

// Buyers and chats with several helpers on them: nobody answers twice, a
// hidden number stays usable without being shown, and an erased buyer is gone
// from the activity log too.
func TestBuyers(t *testing.T) {
	r := newRig(t)
	s := r.shop("scale")
	owner := r.login(s.email, laptop)
	pid := owner.product("Blue Stole", 20)
	perms := obj{"perms": []string{"orders", "chats", "customers"}, "hidePhones": true}
	_, one := owner.hire("custom", perms)
	_, two := owner.hire("custom", perms)
	buyer := mobile()

	chat := scalar[string](r, `insert into conversations (business_id, channel, contact_id, contact_name, last_inbound_at)
		values ($1,'whatsapp',$2,'Meera Buyer',now()) returning id::text`, s.id, "91"+buyer)
	say := func(dir, author, by, body string) string {
		return scalar[string](r, `insert into conversation_messages (conversation_id, direction, body, author, sent_by, created_at)
			values ($1,$2,$3,$4,$5,clock_timestamp()) returning id::text`, chat, dir, body, author, by)
	}
	asked := say("in", "", "", "is this available?")
	replied := say("out", "seller", "Kinjal", "yes, in blue")
	if code, out := one.do("POST", "/conversations/"+chat+"/reply", obj{"text": "yes", "seen": asked}); code != 409 ||
		!strings.HasPrefix(fmt.Sprint(out["error"]), "Kinjal just replied") {
		t.Errorf("a second answer to one question: %d %v", code, out)
	}
	// the newest message was on screen: it goes on to the channel (none is connected here)
	if code, _ := one.do("POST", "/conversations/"+chat+"/reply", obj{"text": "yes", "seen": replied}); code == 409 || code == 403 {
		t.Errorf("an up to date reply was held back: %d", code)
	}

	// a draft confirmed from a login that sees no numbers still gets the real one
	draft := scalar[string](r, `insert into ai_drafts (business_id, conversation, conversation_id, draft) values ($1,'chat',$2,$3::jsonb) returning id::text`,
		s.id, chat, fmt.Sprintf(`{"customerName":"Meera Buyer","phone":"%s","paymentMethod":"prepaid","address":{"line":"2 Lane","city":"Jaipur","state":"Rajasthan","pincode":"302001"},
		"items":[{"name":"Blue Stole","productId":"%s","qty":1,"price":50000}]}`, buyer, pid))
	codes := at(6, func(i int) int {
		u := []*user{one, two}[i%2]
		code, _ := u.do("POST", "/ai/drafts/"+draft+"/confirm", obj{"overrides": obj{"customerName": "Meera Buyer", "phone": buyer[:2] + "••••••" + buyer[8:], "paymentMethod": "prepaid",
			"address": obj{"line": "2 Lane", "city": "Jaipur", "state": "Rajasthan", "pincode": "302001"},
			"items":   []obj{{"name": "Blue Stole", "productId": pid, "qty": 1, "price": 50000}}}})
		return code
	})
	if n := scalar[int](r, `select count(*) from orders o join customers c on c.id=o.customer_id where o.business_id=$1 and c.phone=$2`, s.id, buyer); n != 1 {
		t.Errorf("a draft with a hidden number confirmed by six: %d orders, %v", n, codes)
	}

	// one enquiry, two people
	enq := owner.ok("POST", "/enquiries", obj{"name": "Meera Buyer", "phone": buyer, "about": "Gift wrap for ten"})["id"].(string)
	if code, _ := one.do("PATCH", "/enquiries/"+enq, obj{"status": "contacted", "statusWas": "new"}); code != 200 {
		t.Errorf("updating an enquiry: %d", code)
	}
	if code, out := two.do("PATCH", "/enquiries/"+enq, obj{"status": "lost", "statusWas": "new"}); code != 409 || out["code"] != "changed" {
		t.Errorf("an enquiry changed from an old screen: %d %v", code, out)
	}
	one.ok("PATCH", "/enquiries/"+enq, obj{"sellerNotes": "wants red ribbon", "notesWas": ""})
	if code, _ := two.do("PATCH", "/enquiries/"+enq, obj{"sellerNotes": "call at 5", "notesWas": ""}); code != 409 {
		t.Errorf("notes written over a colleague's: %d", code)
	}
	codes = at(4, func(i int) int {
		code, _ := []*user{one, two}[i%2].do("POST", "/enquiries/"+enq+"/quote", obj{"amount": 90000 + i, "was": 0})
		return code
	})
	if count(codes, 200) > 1 {
		t.Errorf("one enquiry quoted four times at once: %v", codes)
	}

	// their orders by buyer, not by a number the helper cannot see
	id := scalar[string](r, `select id::text from customers where business_id=$1 and phone=$2`, s.id, buyer)
	owner.ok("POST", "/orders", order(pid, mobile()))
	if o := one.ok("GET", "/orders?customer="+id, nil)["orders"].([]any); len(o) != 1 || strings.Contains(fmt.Sprint(o), buyer) {
		t.Errorf("a buyer's orders: %v", o)
	}

	// erased: no name or number of theirs left in the log
	owner.ok("PATCH", "/customers/"+id, obj{"segment": "reseller"})
	if n := scalar[int](r, `select count(*) from activity where business_id=$1 and target like 'Meera%'`, s.id); n == 0 {
		t.Error("nothing named the buyer in the log, so erasing proves nothing")
	}
	if code, _ := one.do("POST", "/customers/"+id+"/erase", nil); code != 403 {
		t.Errorf("a helper erased a buyer: %d", code)
	}
	owner.ok("POST", "/customers/"+id+"/erase", nil)
	if n := scalar[int](r, `select count(*) from activity where business_id=$1 and (target like 'Meera%' or detail::text like '%Meera%' or detail::text like '%'||$2||'%')`, s.id, buyer); n != 0 {
		t.Errorf("%d lines still name an erased buyer", n)
	}
}

// The live feed tells a device it has been replaced, and sends each person
// only what they may see.
func TestLiveFeed(t *testing.T) {
	r := newRig(t)
	s := r.shop("scale")
	owner := r.login(s.email, laptop)
	pid := owner.product("Feed Kurti", 5)
	_, ca := owner.hire("accountant", nil)
	id, packer := owner.hire("packer", obj{"hidePhones": true})
	listen := func(u *user) *bytes.Buffer {
		req, _ := http.NewRequest("GET", r.base+"/events", nil)
		req.Header.Set("Authorization", "Bearer "+u.token)
		req.Header.Set("User-Agent", u.ua)
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		t.Cleanup(cancel)
		res, err := http.DefaultClient.Do(req.WithContext(ctx))
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("feed: %v %v", err, res)
		}
		buf := &bytes.Buffer{}
		var mu sync.Mutex
		go func() {
			b := make([]byte, 4096)
			for {
				n, err := res.Body.Read(b)
				mu.Lock()
				buf.Write(b[:n])
				mu.Unlock()
				if err != nil {
					return
				}
			}
		}()
		return buf
	}
	forOwner, forPacker, forCA := listen(owner), listen(packer), listen(ca)
	time.Sleep(300 * time.Millisecond)
	owner.ok("POST", "/orders", order(pid, "9822233344"))
	owner.ok("POST", "/team/"+id+"/pause", obj{"paused": true})
	time.Sleep(1200 * time.Millisecond)
	if !strings.Contains(forOwner.String(), "9822233344") {
		t.Errorf("the owner heard: %s", forOwner)
	}
	if s := forPacker.String(); !strings.Contains(s, "orderCreated") || strings.Contains(s, "9822233344") || !strings.Contains(s, "accessChanged") {
		t.Errorf("the packer heard: %s", s)
	}
	if strings.Contains(forCA.String(), "orderCreated") {
		t.Errorf("the accountant heard about an order: %s", forCA)
	}
}

// Many people saving the same login from an old screen: each is told so, and
// the queue for the shop's row never waits on a connection it holds itself.
func TestManyStaleTeamEdits(t *testing.T) {
	r := newRig(t)
	s := r.shop("scale")
	owner := r.login(s.email, laptop)
	m := mobile()
	member := owner.ok("POST", "/team", obj{"name": "Kinjal", "mobile": m, "role": "packer"})["member"].(obj)
	id, rev := member["id"].(string), member["rev"]
	owner.ok("PUT", "/team/"+id, obj{"name": "Kinjal S", "mobile": m, "role": "packer", "rev": rev})
	start := time.Now()
	codes := at(60, func(int) int {
		code, _ := owner.do("PUT", "/team/"+id, obj{"name": "Kinjal T", "mobile": m, "role": "packer", "rev": rev})
		return code
	})
	if count(codes, 409) != 60 {
		t.Errorf("60 edits from an old screen: %v", codes)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("they took %v", took)
	}
}

// A stranger adds someone's number to a shop of their own. Signing in there
// must not hand them fresh guesses at the password of the real login.
func TestGuessingThroughAnotherShop(t *testing.T) {
	r := newRig(t)
	victim := r.shop("starter")
	thief := r.login(r.shop("growth").email, laptop)
	out := thief.ok("POST", "/team", obj{"name": "Someone", "mobile": victim.mobile, "role": "packer"})
	_, token, _ := strings.Cut(out["link"].(string), "token=")
	const own = "Thief#Own77"
	r.call(laptop, "", "POST", "/join", obj{"token": token, "mobile": victim.mobile, "password": own})
	try := func(password string) int {
		code, _ := r.call(laptop, "", "POST", "/auth/login", obj{"email": victim.mobile, "password": password})
		return code
	}
	for i := range 12 {
		try(fmt.Sprintf("Guess#%04d", i))
		if code := try(own); code != 200 {
			t.Fatalf("the login in the other shop, round %d: %d", i, code)
		}
	}
	if code := try(pass); code != 429 {
		t.Errorf("12 wrong guesses did not lock the real login: %d", code)
	}
}

// The owner sets the password themself instead of sending a link.
func TestOwnerSetsPassword(t *testing.T) {
	r := newRig(t)
	owner := r.login(r.shop("growth").email, laptop)
	m := mobile()
	add := func(mobile, password string) (int, obj) {
		return owner.do("POST", "/team", obj{"name": "Kinjal", "mobile": mobile, "role": "packer", "password": password})
	}
	for _, bad := range []string{"short", m, strings.Repeat("x", 73)} {
		if code, out := add(m, bad); code != 400 {
			t.Errorf("password %q: %d %v", bad, code, out)
		}
	}
	code, out := add(m, pass)
	if code != 201 || out["link"] != "" || out["member"].(obj)["status"] != "active" {
		t.Fatalf("add with a password: %d %v", code, out)
	}
	id := out["member"].(obj)["id"].(string)
	kinjal := r.login(m, phone)
	kinjal.ok("GET", "/orders", nil)

	// ten wrong tries lock it; a new password from the owner opens it at once
	for range 11 {
		r.call(phone, "", "POST", "/auth/login", obj{"email": m, "password": "Wrong#Pass9"})
	}
	if code, _ := r.call(phone, "", "POST", "/auth/login", obj{"email": m, "password": pass}); code != 429 {
		t.Errorf("after 11 wrong tries: %d", code)
	}
	const next = "Dupatta#Box9"
	if code, out := owner.do("PUT", "/team/"+id+"/password", obj{"password": m}); code != 400 {
		t.Errorf("their number as the new password: %d %v", code, out)
	}
	owner.ok("PUT", "/team/"+id+"/password", obj{"password": next})
	if code, _ := kinjal.do("GET", "/orders", nil); code != 401 {
		t.Errorf("still signed in after the owner set a new password: %d", code)
	}
	for password, want := range map[string]int{pass: 401, next: 200} {
		if code, _ := r.call(phone, "", "POST", "/auth/login", obj{"email": m, "password": password}); code != want {
			t.Errorf("login with %q: %d, want %d", password, code, want)
		}
	}

	// a password set while a link is out kills the link
	out = owner.ok("POST", "/team", obj{"name": "Ravi", "mobile": mobile(), "role": "packer"})
	_, token, _ := strings.Cut(out["link"].(string), "token=")
	owner.ok("PUT", "/team/"+out["member"].(obj)["id"].(string)+"/password", obj{"password": next})
	if code, _ := r.call(laptop, "", "GET", "/join?token="+token, nil); code == 200 {
		t.Error("the old link still opens")
	}

	// the log says who set it, and never what it is
	lines := fmt.Sprint(owner.ok("GET", "/activity", nil)["activity"])
	if !strings.Contains(lines, "team.password") || strings.Contains(lines, next) || strings.Contains(lines, pass) {
		t.Errorf("activity: %s", lines)
	}
}
