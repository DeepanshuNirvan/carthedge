package middleware

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"carthedge/internal/httpx"
)

// Perms are the switches an owner can give a helper: the one vocabulary for
// what a login may reach. Routes name them, the Team page shows them.
var Perms = []string{"orders", "payments", "catalog", "chats", "customers", "sales", "invoices", "offers"}

// What a route can ask for besides a switch.
const (
	Anyone    = "anyone" // every login of the shop
	AdminOnly = "admin"  // the owner and their admins
)

// Person is who sent a seller request: the owner, or someone they gave a login.
type Person struct {
	StaffID    string   `json:"id,omitempty"` // empty = the owner
	Name       string   `json:"name"`
	Role       string   `json:"role"` // owner | admin | manager | packer | chat | accountant | custom
	Perms      []string `json:"perms"`
	HidePhones bool     `json:"hidePhones"`
	// the login this request came with; empty for one from before team logins
	SessionID string `json:"-"`
	Slot      string `json:"-"`
}

// OwnerName is what the owner is called in the activity log and on orders.
const OwnerName = "Owner"

func owner(sessionID, slot string) *Person {
	return &Person{Name: OwnerName, Role: "owner", Perms: Perms, SessionID: sessionID, Slot: slot}
}

func (p *Person) Owner() bool { return p.StaffID == "" }

// Admin is the owner or an admin they made: no switch is closed to them.
func (p *Person) Admin() bool { return p.Owner() || p.Role == "admin" }

func (p *Person) Can(perm string) bool { return p.Admin() || slices.Contains(p.Perms, perm) }

// ID names the person in login_sessions and push_subscriptions, where the
// owner goes by the business itself.
func (p *Person) ID(bizID string) string {
	if p.Owner() {
		return bizID
	}
	return p.StaffID
}

// allowed says whether this person may use a route that asks for one of need;
// a route that asks for nothing is the owner's alone.
func (p *Person) allowed(method string, need []string) bool {
	if p.Owner() || slices.Contains(need, Anyone) {
		return true
	}
	if p.Role == "admin" {
		return len(need) > 0
	}
	// the accountant's login looks, it never changes the shop's records
	if p.Role == "accountant" && method != http.MethodGet && method != http.MethodHead {
		return false
	}
	return slices.ContainsFunc(need, func(perm string) bool { return slices.Contains(p.Perms, perm) })
}

// Who is the person behind a seller request; nil for buyers, jobs and webhooks.
func Who(ctx context.Context) *Person {
	p, _ := ctx.Value(personKey).(*Person)
	return p
}

// Actor names that person for an order's history: "" when it was no seller.
func Actor(ctx context.Context) string {
	if p := Who(ctx); p != nil {
		return p.Name
	}
	return ""
}

// SignedOut is a login that no longer works, and why: the app shows Msg on the
// login screen it falls back to.
type SignedOut struct{ Code, Msg string }

func (e SignedOut) Error() string { return e.Msg }

// DeviceSlot is which of the owner's two logins a device takes: phone or
// computer. An iPad calls itself a Mac, so the app says so itself in X-Device.
func DeviceSlot(r *http.Request) string {
	ua := r.UserAgent()
	if r.Header.Get("X-Device") == "phone" || strings.Contains(ua, "Mobi") || strings.Contains(ua, "Android") || strings.Contains(ua, "iPad") {
		return "phone"
	}
	return "computer"
}

// SessionCheck looks a login up: the person as they are now (their switches may
// have changed since they signed in), or SignedOut. Any other error means the
// lookup itself failed.
type SessionCheck func(ctx context.Context, bizID, staffID, sessionID, slot string) (*Person, error)

// Recheck looks the request's login up again, for the live stream, which
// outlasts the check made when it opened.
func Recheck(ctx context.Context) (*Person, error) {
	fn, _ := ctx.Value(recheckKey).(func() (*Person, error))
	if fn == nil {
		return Who(ctx), nil
	}
	return fn()
}

// refuse answers a request whose login did not check out. Only a real answer
// signs anyone out: a database that does not reply is a 503 the app retries.
func refuse(w http.ResponseWriter, err error) {
	var out SignedOut
	if errors.As(err, &out) {
		httpx.JSON(w, http.StatusUnauthorized, httpx.M{"error": out.Msg, "code": out.Code})
		return
	}
	httpx.JSON(w, http.StatusServiceUnavailable, httpx.M{"error": "we could not check your login just now, try again in a moment"})
}

// Allow opens a route to the owner and to logins with one of need. With no
// need it is the owner's alone, so a route nobody thought about stays closed.
func Allow(need ...string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := Who(r.Context())
			if p == nil || !p.allowed(r.Method, need) {
				httpx.JSON(w, http.StatusForbidden, httpx.M{
					"error": "your login does not include this. Ask the shop owner", "code": "notAllowed"})
				return
			}
			next.ServeHTTP(p.hide(w), r)
		})
	}
}

// Device names the browser and system behind a request in a few words
// ("Chrome on Android"), for the activity log and the list of devices.
func Device(ua string) string {
	pick := func(names ...[2]string) string {
		for _, n := range names {
			if strings.Contains(ua, n[0]) {
				return n[1]
			}
		}
		return ""
	}
	// order matters: Edge and Samsung also say Chrome, everything says Safari
	browser := pick([2]string{"Instagram", "Instagram"}, [2]string{"Edg", "Edge"}, [2]string{"OPR/", "Opera"},
		[2]string{"SamsungBrowser", "Samsung Internet"}, [2]string{"Firefox", "Firefox"}, [2]string{"FxiOS", "Firefox"},
		[2]string{"CriOS", "Chrome"}, [2]string{"Chrome", "Chrome"}, [2]string{"Safari", "Safari"})
	system := pick([2]string{"iPhone", "iPhone"}, [2]string{"iPad", "iPad"}, [2]string{"Android", "Android"},
		[2]string{"Windows", "Windows"}, [2]string{"Mac OS", "Mac"}, [2]string{"CrOS", "Chromebook"}, [2]string{"Linux", "Linux"})
	switch {
	case browser == "" && system == "":
		return "Unknown device"
	case browser == "" || system == "":
		return browser + system
	}
	return browser + " on " + system
}
