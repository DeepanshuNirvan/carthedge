// Package alert tells a seller about what needs them — a new order, a return
// request, a buyer cancelling, a reported UPI payment, a chat that needs a
// person — on every channel they keep on: WhatsApp, email and web push.
package alert

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"carthedge/internal/httpx"
	"carthedge/internal/middleware"
	"carthedge/internal/notify"
	"carthedge/internal/shop"
	"carthedge/internal/team"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	pool    *pgxpool.Pool
	notify  *notify.Notifier
	push    *Pusher
	log     *slog.Logger
	baseURL string
}

func New(pool *pgxpool.Pool, n *notify.Notifier, push *Pusher, log *slog.Logger, baseURL string) *Service {
	return &Service{pool: pool, notify: n, push: push, log: log, baseURL: baseURL}
}

// Alert is one thing the owner should hear about.
type Alert struct {
	Kind  string // newOrder | returnRequested | orderCancelled | addressChanged | upiClaim | chatHandoff | test
	Title string // one short line, also the email subject
	Body  string
	Path  string // where it opens in the app, e.g. /app/orders?order=<id>
}

// heardBy is the switch a helper needs to get each alert on their phone. The
// kinds not here (the plan running out, say) go to the owner and admins.
var heardBy = map[string]string{
	"newOrder": "orders", "returnRequested": "orders", "orderCancelled": "orders", "addressChanged": "orders",
	"upiClaim": "payments", "duplicatePayment": "payments",
	"chatHandoff": "chats", "chatQuestion": "chats", "newEnquiry": "chats",
	"waitlist": "customers", "broadcastStopped": "offers",
}

// Seller sends an alert in the background: on the owner's chosen channels, and
// as a phone notification to each helper it concerns.
func (s *Service) Seller(bizID string, a Alert) {
	s.notify.Async("alert:"+a.Kind, func() error {
		ctx := context.Background()
		var phone, email, owner string
		var prefsRaw []byte
		if err := s.pool.QueryRow(ctx, `select phone, email, owner_name, alert_prefs from businesses
			where id=$1 and status='active'`, bizID).Scan(&phone, &email, &owner, &prefsRaw); err != nil {
			return nil // gone or suspended: nobody to tell
		}
		var prefs shop.Alerts
		json.Unmarshal(prefsRaw, &prefs)
		link := s.baseURL + a.Path
		var errs []error
		if prefs.WhatsAppOn() {
			errs = append(errs, s.notify.WhatsApp(phone, notify.SellerAlert(a.Title, a.Body, link)))
		}
		if prefs.EmailOn() && email != "" {
			errs = append(errs, s.notify.Email(email, a.Title, "Hi "+owner+",\n\n"+a.Body+"\n\nOpen it here: "+link+"\n\nCartHedge"))
		}
		s.pushAll(ctx, bizID, a, prefs.PushOn(), "")
		return errors.Join(errs...)
	})
}

// pushAll reaches the devices that turned notifications on: the owner's (when
// they want pushes at all) and those of helpers this alert concerns, each only
// while the login it was turned on in lives. session narrows it to one login's
// device. Dead subscriptions are dropped.
func (s *Service) pushAll(ctx context.Context, bizID string, a Alert, ownerWants bool, session string) int {
	rows, err := s.pool.Query(ctx, `select ps.id, ps.endpoint, ps.p256dh, ps.auth from push_subscriptions ps
		left join staff s on s.id = ps.person `+team.PlanJoin+`
		where ps.business_id=$1 and ($4 = '' or ps.session_id::text = $4)
		and (ps.session_id is null or exists (select 1 from login_sessions l where l.person = ps.person and l.id = ps.session_id))
		and case when s.id is null then $2 else not s.paused and not (`+team.OverSQL+`) and ($4 <> '' or s.role = 'admin' or $3 = any(s.perms)) end`,
		bizID, ownerWants, heardBy[a.Kind], session)
	if err != nil {
		return 0
	}
	type entry struct {
		id  string
		sub Subscription
	}
	var subs []entry
	for rows.Next() {
		var e entry
		if rows.Scan(&e.id, &e.sub.Endpoint, &e.sub.P256dh, &e.sub.Auth) == nil {
			subs = append(subs, e)
		}
	}
	rows.Close()
	payload := pushPayload(a)
	sent := 0
	for _, e := range subs {
		err := s.push.Send(ctx, e.sub, payload)
		switch {
		case errors.Is(err, errGone):
			s.pool.Exec(ctx, `delete from push_subscriptions where id=$1`, e.id)
		case err != nil:
			s.log.Warn("web push failed", "businessId", bizID, "err", err)
		default:
			sent++
		}
	}
	return sent
}

// pushPayload is what the service worker shows. A notification replaces an older
// one with the same tag, so the tag is the thing itself, not its kind: two new
// orders stay two notifications, the same chat asking again stays one.
func pushPayload(a Alert) []byte {
	b, _ := json.Marshal(map[string]string{"title": a.Title, "body": a.Body, "url": a.Path, "tag": a.Path + " " + a.Title})
	return b
}

// PushKey hands the browser the VAPID public key to subscribe with.
func (s *Service) PushKey(w http.ResponseWriter, r *http.Request) {
	httpx.OK(w, httpx.M{"publicKey": s.push.PublicKey()})
}

// Subscribe stores this browser's push subscription for the seller. The same
// browser signed in to another store moves over rather than alerting both.
func (s *Service) Subscribe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Endpoint string `json:"endpoint"`
		Keys     struct {
			P256dh string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	if !ValidEndpoint(in.Endpoint) || in.Keys.P256dh == "" || in.Keys.Auth == "" {
		httpx.Err(w, http.StatusBadRequest, "this browser's push subscription is not supported")
		return
	}
	bizID := middleware.BusinessID(r.Context())
	p := middleware.Who(r.Context())
	var session any
	if p.SessionID != "" {
		session = p.SessionID
	}
	// ones left by logins that have ended do not count against the limit
	var count int
	s.pool.QueryRow(r.Context(), `with gone as (delete from push_subscriptions ps where business_id=$1 and session_id is not null
			and not exists (select 1 from login_sessions l where l.person = ps.person and l.id = ps.session_id) returning id)
		select count(*) from push_subscriptions where business_id=$1 and endpoint<>$2 and id not in (select id from gone)`,
		bizID, in.Endpoint).Scan(&count)
	if count >= 40 {
		httpx.Err(w, http.StatusBadRequest, "notifications are on for 40 devices already. Turn one off first")
		return
	}
	if _, err := s.pool.Exec(r.Context(), `insert into push_subscriptions (business_id, endpoint, p256dh, auth, person, session_id)
		values ($1,$2,$3,$4,$5,$6) on conflict (endpoint) do update set business_id=excluded.business_id,
		p256dh=excluded.p256dh, auth=excluded.auth, person=excluded.person, session_id=excluded.session_id`,
		bizID, in.Endpoint, in.Keys.P256dh, in.Keys.Auth, p.ID(bizID), session); err != nil {
		httpx.Err(w, http.StatusInternalServerError, "could not save the subscription")
		return
	}
	httpx.Created(w, httpx.M{"ok": true})
}

func (s *Service) Unsubscribe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	s.pool.Exec(r.Context(), `delete from push_subscriptions where business_id=$1 and endpoint=$2`,
		middleware.BusinessID(r.Context()), in.Endpoint)
	httpx.OK(w, httpx.M{"ok": true})
}

// Test sends a sample notification to the caller, so they see it work. A login
// from before team logins has no name of its own, so it reaches the owner's
// devices.
func (s *Service) Test(w http.ResponseWriter, r *http.Request) {
	sent := s.pushAll(r.Context(), middleware.BusinessID(r.Context()), Alert{Kind: "test",
		Title: "Notifications are on", Body: "New orders, returns and chats that need you will show up here.", Path: "/app/orders"},
		true, middleware.Who(r.Context()).SessionID)
	httpx.OK(w, httpx.M{"sent": sent})
}
