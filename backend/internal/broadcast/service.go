package broadcast

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"carthedge/internal/alert"
	"carthedge/internal/audit"
	"carthedge/internal/credits"
	"carthedge/internal/customer"
	"carthedge/internal/notify"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var validSegments = map[string]bool{"all": true, "retail": true, "reseller": true, "repeat": true}

// TermsVersion is the broadcast rules a seller accepts before the first send
// (/terms, "Broadcasts"). Changing the rules means a new version, and every
// seller accepts again.
const TermsVersion = "2026-10-04"

// storeLink is what a seller types where their store link goes.
const storeLink = "{{store link}}"

var ErrTermsNeeded = errors.New("accept the broadcast rules before sending")

type Broadcast struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Message     string `json:"message"`
	Segment     string `json:"segment"`
	Status      string `json:"status"`
	ScheduledAt string `json:"scheduledAt,omitempty"`
	CreatedAt   string `json:"createdAt"`
	// how the drop went, buyer by buyer: Sent is accepted by WhatsApp,
	// Delivered the part of it that reached the phone, Queued still to go
	Recipients int `json:"recipients"`
	SentCount  int `json:"sentCount"`
	Delivered  int `json:"delivered"`
	Failed     int `json:"failed"`
	Skipped    int `json:"skipped"`
	// StopReason is why the drop ended early; Reasons why single buyers were missed
	StopReason string   `json:"stopReason,omitempty"`
	Reasons    []Reason `json:"reasons,omitempty"`
}

// Reason is one cause of missed buyers and how many it cost.
type Reason struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// Service sends drops (new collection, festive sales) over WhatsApp to the
// buyers who said yes to offers, immediately or on schedule. Offers are
// marketing, so they leave from the seller's own WhatsApp (notify.Offer);
// until sellers can connect one, drafts are all a seller can make.
type Service struct {
	pool      *pgxpool.Pool
	notify    *notify.Notifier
	customers *customer.Service
	alerts    *alert.Service
	log       *slog.Logger
	baseURL   string
}

func NewService(pool *pgxpool.Pool, n *notify.Notifier, customers *customer.Service, alerts *alert.Service, log *slog.Logger, baseURL string) *Service {
	return &Service{pool: pool, notify: n, customers: customers, alerts: alerts, log: log, baseURL: baseURL}
}

func (s *Service) Create(ctx context.Context, bizID, name, message, segment, scheduledAt string) (*Broadcast, error) {
	name, message = strings.TrimSpace(name), strings.TrimSpace(message)
	if name == "" || message == "" {
		return nil, errors.New("name and message are required")
	}
	if len([]rune(name)) > 80 || len([]rune(message)) > 1000 {
		return nil, errors.New("keep the name under 80 characters and the message under 1,000")
	}
	if segment == "" {
		segment = "all"
	}
	if !validSegments[segment] {
		return nil, errors.New("segment must be all, retail, reseller or repeat")
	}
	status := "draft"
	var schedAt any
	if scheduledAt != "" {
		t, err := time.Parse(time.RFC3339, scheduledAt)
		if err != nil {
			return nil, errors.New("scheduledAt must be RFC3339")
		}
		// a scheduled drop goes out on its own, so it must be able to, and
		// the rules are accepted now
		if err := s.notify.OfferReady(ctx, bizID); err != nil {
			return nil, err
		}
		if err := s.requireTerms(ctx, bizID); err != nil {
			return nil, err
		}
		if until := time.Until(t); until < -time.Minute || until > 366*24*time.Hour {
			return nil, errors.New("pick a time in the future, within a year")
		}
		schedAt = t
		status = "scheduled"
	}
	if err := s.checkLength(ctx, bizID, message); err != nil {
		return nil, err
	}
	var b Broadcast
	err := s.pool.QueryRow(ctx, `insert into broadcasts (business_id, name, message, segment, status, scheduled_at)
		values ($1,$2,$3,$4,$5,$6) returning id, to_char(created_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`,
		bizID, name, message, segment, status, schedAt).Scan(&b.ID, &b.CreatedAt)
	if err != nil {
		return nil, err
	}
	b.Name, b.Message, b.Segment, b.Status, b.ScheduledAt = name, message, segment, status, scheduledAt
	return &b, nil
}

func (s *Service) List(ctx context.Context, bizID string, limit, offset int) ([]Broadcast, error) {
	// ponytail: counted live per page of 20; keep totals on the row if single
	// drops ever pass a hundred thousand buyers
	rows, err := s.pool.Query(ctx, `with page as (select * from broadcasts where business_id=$1
			order by created_at desc limit $2 offset $3),
		tally as (select r.broadcast_id, r.status, r.reason, count(*) n from broadcast_recipients r
			join page on page.id = r.broadcast_id group by 1, 2, 3)
		select b.id, b.name, b.message, b.segment, b.status,
		coalesce(to_char(b.scheduled_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
		to_char(b.created_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), b.stop_reason,
		coalesce(sum(t.n), 0)::int, coalesce(sum(t.n) filter (where t.status in ('sent','delivered')), b.sent_count)::int,
		coalesce(sum(t.n) filter (where t.status = 'delivered'), 0)::int, coalesce(sum(t.n) filter (where t.status = 'failed'), 0)::int,
		coalesce(sum(t.n) filter (where t.status = 'skipped'), 0)::int,
		coalesce(jsonb_agg(jsonb_build_object('reason', t.reason, 'count', t.n) order by t.n desc) filter (where t.reason <> ''), '[]')
		from page b left join tally t on t.broadcast_id = b.id
		group by b.id, b.name, b.message, b.segment, b.status, b.scheduled_at, b.created_at, b.stop_reason, b.sent_count
		order by b.created_at desc`, bizID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Broadcast
	for rows.Next() {
		var b Broadcast
		var reasons []byte
		if err := rows.Scan(&b.ID, &b.Name, &b.Message, &b.Segment, &b.Status, &b.ScheduledAt, &b.CreatedAt, &b.StopReason,
			&b.Recipients, &b.SentCount, &b.Delivered, &b.Failed, &b.Skipped, &reasons); err != nil {
			return nil, err
		}
		json.Unmarshal(reasons, &b.Reasons)
		out = append(out, b)
	}
	return out, rows.Err()
}

// Send dispatches a draft/scheduled broadcast now.
func (s *Service) Send(ctx context.Context, bizID, id string) error {
	if err := s.notify.OfferReady(ctx, bizID); err != nil {
		return err
	}
	if err := s.requireTerms(ctx, bizID); err != nil {
		return err
	}
	var name, segment, message string
	err := s.pool.QueryRow(ctx, `select name, segment, message from broadcasts where id=$1 and business_id=$2 and status in ('draft','scheduled')`,
		id, bizID).Scan(&name, &segment, &message)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("broadcast not found or already sent")
	}
	if err != nil {
		return err
	}
	// a draft saved before this limit existed
	if err := s.checkLength(ctx, bizID, message); err != nil {
		return err
	}
	var anyone bool
	if err := s.pool.QueryRow(ctx, `select exists(select 1 from customers where `+segmentFilter(segment)+`)`, bizID).Scan(&anyone); err != nil {
		return err
	}
	if !anyone {
		return errors.New("no one in this audience has said yes to offers yet")
	}
	ct, err := s.pool.Exec(ctx, `update broadcasts set status='sending', updated_at=now()
		where id=$1 and business_id=$2 and status in ('draft','scheduled')`, id, bizID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return errors.New("broadcast not found or already sent")
	}
	audit.Target(ctx, id, name)
	go s.dispatch(id, bizID)
	return nil
}

func (s *Service) Delete(ctx context.Context, bizID, id string) error {
	var name string
	err := s.pool.QueryRow(ctx, `delete from broadcasts where id=$1 and business_id=$2 and status in ('draft','scheduled')
		returning name`, id, bizID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("broadcast not found or already sent")
	}
	audit.Target(ctx, id, name)
	return err
}

// Audience is who a broadcast can reach: buyers who said yes to offers, per
// segment, beside everyone in the ledger, whether the rules are accepted, and
// whether offers can go out at all yet.
type Audience struct {
	Customers       int            `json:"customers"`
	OptedIn         map[string]int `json:"optedIn"`
	TermsVersion    string         `json:"termsVersion"`
	TermsAcceptedAt string         `json:"termsAcceptedAt,omitempty"`
	CanSend         bool           `json:"canSend"`
	// Blocker says why this seller cannot send yet (no own WhatsApp number,
	// offer template in review, no messages left); empty when they can
	Blocker string `json:"blocker,omitempty"`
	// Credits is the WhatsApp offer messages the seller has left
	Credits int `json:"credits"`
	// MaxMessage is the longest message, store link filled in, that still
	// leaves room for the stop link at its foot
	MaxMessage int `json:"maxMessage"`
}

func (s *Service) Audience(ctx context.Context, bizID string) (*Audience, error) {
	var all, yes, retail, reseller, repeat int
	err := s.pool.QueryRow(ctx, `select count(*),
		count(*) filter (where marketing_opt_in),
		count(*) filter (where marketing_opt_in and segment = 'retail'),
		count(*) filter (where marketing_opt_in and segment = 'reseller'),
		count(*) filter (where marketing_opt_in and orders_count > 1)
		from customers where business_id=$1 and phone not like 'erased-%'`, bizID).Scan(&all, &yes, &retail, &reseller, &repeat)
	if err != nil {
		return nil, err
	}
	a := &Audience{Customers: all, TermsVersion: TermsVersion,
		OptedIn: map[string]int{"all": yes, "retail": retail, "reseller": reseller, "repeat": repeat}}
	a.Credits, _ = credits.Left(ctx, s.pool, bizID, credits.Offers)
	if err := s.notify.OfferReady(ctx, bizID); err != nil {
		a.Blocker = err.Error()
	} else {
		a.CanSend = true
	}
	if a.MaxMessage, _, err = s.room(ctx, bizID); err != nil {
		return nil, err
	}
	a.TermsAcceptedAt, err = s.termsAcceptedAt(ctx, bizID)
	return a, err
}

// AcceptTerms records the seller accepting the current broadcast rules.
func (s *Service) AcceptTerms(ctx context.Context, bizID string, proof customer.Proof) error {
	_, err := s.pool.Exec(ctx, `insert into terms_acceptances (business_id, document, version, ip, user_agent)
		values ($1,'broadcasts',$2,$3,$4)`, bizID, TermsVersion, proof.IP, proof.UserAgent)
	return err
}

func (s *Service) termsAcceptedAt(ctx context.Context, bizID string) (string, error) {
	var at string
	err := s.pool.QueryRow(ctx, `select to_char(max(accepted_at), 'YYYY-MM-DD"T"HH24:MI:SS"Z"') from terms_acceptances
		where business_id=$1 and document='broadcasts' and version=$2 having count(*) > 0`, bizID, TermsVersion).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return at, err
}

func (s *Service) requireTerms(ctx context.Context, bizID string) error {
	at, err := s.termsAcceptedAt(ctx, bizID)
	if err != nil {
		return err
	}
	if at == "" {
		return ErrTermsNeeded
	}
	return nil
}

// stalled is how long a sending drop may go without a sign of life before
// another run takes it over (a deploy or crash stopped the first).
const stalled = 2 * time.Minute

// StartScheduler fires due scheduled broadcasts once a minute and takes up
// drops a restart left half sent.
func (s *Service) StartScheduler(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			s.runDue(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *Service) runDue(ctx context.Context) {
	if !s.notify.OffersOn() {
		return // nothing can be scheduled until offers can go out
	}
	rows, err := s.pool.Query(ctx, `update broadcasts set status='sending', updated_at=now()
		where (status='scheduled' and scheduled_at <= now())
		or (status='sending' and updated_at < now() - make_interval(secs => $1)) returning id, business_id`, stalled.Seconds())
	if err != nil {
		s.log.Error("due broadcasts not read", "err", err)
		return
	}
	type due struct{ id, bizID string }
	var dues []due
	for rows.Next() {
		var d due
		if rows.Scan(&d.id, &d.bizID) == nil {
			dues = append(dues, d)
		}
	}
	rows.Close()
	for _, d := range dues {
		go s.dispatch(d.id, d.bizID)
	}
	// WhatsApp reports on a message within a day; a month-old one never will be
	s.pool.Exec(ctx, `delete from offer_messages where created_at < now() - interval '30 days'`)
}

// segmentFilter narrows the ledger to a broadcast's audience. Only buyers who
// said yes are ever in it.
func segmentFilter(segment string) string {
	where := "business_id = $1 and marketing_opt_in"
	switch segment {
	case "retail":
		where += " and segment = 'retail'"
	case "reseller":
		where += " and segment = 'reseller'"
	case "repeat":
		where += " and orders_count > 1"
	}
	return where
}

// compose is the WhatsApp text one buyer gets: the seller's message with the
// store link filled in, and their own stop link at the foot. Every marketing
// message carries a way out.
func compose(message, store, storeURL, stopURL string) string {
	body := strings.ReplaceAll(message, storeLink, storeURL)
	return body + "\n\nNo more offers from " + store + "? Tap " + stopURL
}

// room is how many characters a seller's own message may take once the store
// link is filled in, and that link: WhatsApp's limit less the stop line.
func (s *Service) room(ctx context.Context, bizID string) (chars int, storeURL string, err error) {
	var store, code string
	if err := s.pool.QueryRow(ctx, `select name, code from businesses where id=$1`, bizID).Scan(&store, &code); err != nil {
		return 0, "", err
	}
	// every stop token has the same length, whoever it is for
	foot := compose("", store, "", s.stopURL("00000000-0000-0000-0000-000000000000"))
	return notify.MaxOfferText - len([]rune(foot)), s.baseURL + "/s/" + code, nil
}

func (s *Service) stopURL(customerID string) string {
	return s.baseURL + "/unsubscribe/" + s.customers.UnsubscribeToken(customerID)
}

func (s *Service) checkLength(ctx context.Context, bizID, message string) error {
	chars, storeURL, err := s.room(ctx, bizID)
	if err != nil {
		return err
	}
	if over := len([]rune(strings.ReplaceAll(message, storeLink, storeURL))) - chars; over > 0 {
		return fmt.Errorf("make the message %d characters shorter: with your store link it can be up to %d, so the stop link always fits", over, chars)
	}
	return nil
}

// sendWorkers is how many messages of one drop are in flight at a time. Kept
// under WhatsApp's 20 a second for numbers still on the Business app.
const sendWorkers = 8

// dispatch sends a drop to every queued buyer. It can be run again on the
// same drop after a crash: buyers already tried are never tried twice.
func (s *Service) dispatch(id, bizID string) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer func() {
		if rec := recover(); rec != nil {
			s.log.Error("broadcast panic", "id", id, "err", rec)
		}
	}()
	var name, message, segment, store string
	if err := s.pool.QueryRow(ctx, `select b.name, b.message, b.segment, z.name from broadcasts b
		join businesses z on z.id = b.business_id where b.id=$1`, id).Scan(&name, &message, &segment, &store); err != nil {
		s.log.Error("broadcast not loaded", "id", id, "err", err)
		return // still 'sending': the scheduler comes back to it
	}
	_, storeURL, err := s.room(ctx, bizID)
	if err != nil {
		return
	}
	// a buyer who was mid-send when the last run died may have it already
	s.pool.Exec(ctx, `update broadcast_recipients set status='failed', reason='Interrupted while sending. Not repeated, so no one gets it twice'
		where broadcast_id=$1 and status='sending'`, id)
	if _, err := s.pool.Exec(ctx, `insert into broadcast_recipients (broadcast_id, customer_id)
		select $2, id from customers where `+segmentFilter(segment)+`
		and not exists (select 1 from broadcast_recipients where broadcast_id=$2) on conflict do nothing`, bizID, id); err != nil {
		s.log.Error("broadcast not queued", "id", id, "err", err)
		return
	}
	go func() { // the sign of life runDue looks for
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(stalled / 4):
				s.pool.Exec(ctx, `update broadcasts set updated_at=now() where id=$1 and status='sending'`, id)
			}
		}
	}()

	var stop atomic.Pointer[error]
	var wg sync.WaitGroup
	for range sendWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for stop.Load() == nil {
				more, err := s.sendNext(ctx, id, bizID, message, store, storeURL)
				if err != nil {
					stop.CompareAndSwap(nil, &err)
				}
				if !more {
					return
				}
			}
		}()
	}
	wg.Wait()

	reason := ""
	if err := stop.Load(); err != nil && errors.Is(*err, errQueue) {
		return // our database, not their drop: the scheduler picks it up again
	} else if err != nil {
		reason = (*err).Error()
		s.pool.Exec(ctx, `update broadcast_recipients set status='skipped', reason=$2 where broadcast_id=$1 and status='queued'`, id, reason)
	}
	var sent, missed int
	if err := s.pool.QueryRow(ctx, `with t as (select count(*) filter (where status in ('sent','delivered')) ok,
			count(*) filter (where status in ('failed','skipped')) missed from broadcast_recipients where broadcast_id=$1)
		update broadcasts b set status = case when t.ok = 0 and t.missed > 0 then 'failed' else 'sent' end,
		sent_count=t.ok, stop_reason=$2, updated_at=now() from t where b.id=$1 returning t.ok, t.missed`, id, reason).Scan(&sent, &missed); err != nil {
		s.log.Error("broadcast result not saved", "id", id, "err", err)
		return
	}
	s.log.Info("broadcast finished", "id", id, "sent", sent, "missed", missed, "stop", reason)
	if reason != "" && s.alerts != nil {
		s.alerts.Seller(bizID, alert.Alert{Kind: "broadcastStopped", Title: "Broadcast stopped: " + name,
			Body: fmt.Sprintf("%d sent, %d not sent. %s.", sent, missed, reason), Path: "/app/broadcasts"})
	}
}

var errQueue = errors.New("broadcast queue unavailable")

// sendNext takes one queued buyer and sends them the drop. more is false when
// the queue is empty; err is set when nothing further can go out.
func (s *Service) sendNext(ctx context.Context, id, bizID, message, store, storeURL string) (more bool, err error) {
	var customerID, phone string
	var optedIn bool
	dbErr := s.pool.QueryRow(ctx, `update broadcast_recipients r set status='sending' from customers c
		where c.id = r.customer_id and r.broadcast_id=$1 and r.customer_id = (select customer_id from broadcast_recipients
			where broadcast_id=$1 and status='queued' limit 1 for update skip locked)
		returning r.customer_id, c.phone, c.marketing_opt_in`, id).Scan(&customerID, &phone, &optedIn)
	if errors.Is(dbErr, pgx.ErrNoRows) {
		return false, nil
	}
	if dbErr != nil {
		s.log.Error("broadcast queue not read", "id", id, "err", dbErr)
		return false, errQueue
	}
	mark := func(status, reason string) {
		s.pool.Exec(ctx, `update broadcast_recipients set status=$3, reason=$4 where broadcast_id=$1 and customer_id=$2 and status='sending'`,
			id, customerID, status, reason)
	}
	if !optedIn { // said STOP after the drop began
		mark("skipped", "Stopped offers before their turn")
		return true, nil
	}
	err = s.notify.Offer(ctx, notify.Offer{BusinessID: bizID, Phone: phone, BroadcastID: id, CustomerID: customerID,
		Text: compose(message, store, storeURL, s.stopURL(customerID))})
	switch {
	case err == nil:
		mark("sent", "") // the sender records it too; this covers one that does not
		return true, nil
	case notify.OfferStops(err):
		mark("skipped", err.Error())
		return false, err
	}
	mark("failed", err.Error())
	return true, nil
}
