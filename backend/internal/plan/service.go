package plan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"carthedge/internal/alert"
	"carthedge/internal/config"
	"carthedge/internal/credits"
	"carthedge/internal/events"
	"carthedge/internal/httpx"
	"carthedge/internal/middleware"
	"carthedge/internal/notify"
	"carthedge/internal/payment"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

type Service struct {
	pool     *pgxpool.Pool
	rdb      *redis.Client
	cfg      *config.Config
	platform *payment.Client // platform Razorpay account, bills the sellers
	notify   *notify.Notifier
	alerts   *alert.Service
	log      *slog.Logger
	// events tells the seller's open tabs their usage changed (SetEvents)
	events *events.Bus
	// whatsappBlocked says why a seller cannot take a CartHedge-paid WhatsApp
	// number right now (not open on this server, partner slots full); nil = open
	whatsappBlocked func(ctx context.Context, bizID string) error
}

func NewService(pool *pgxpool.Pool, rdb *redis.Client, cfg *config.Config, platform *payment.Client, n *notify.Notifier,
	alerts *alert.Service, log *slog.Logger) *Service {
	return &Service{pool: pool, rdb: rdb, cfg: cfg, platform: platform, notify: n, alerts: alerts, log: log}
}

// SetEvents lets usage changes reach the seller's open tabs live.
func (s *Service) SetEvents(bus *events.Bus) { s.events = bus }

// SetWhatsAppCheck lets checkout refuse the WhatsApp add-on when no number
// could be connected after paying for it.
func (s *Service) SetWhatsAppCheck(fn func(ctx context.Context, bizID string) error) {
	s.whatsappBlocked = fn
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

type Plan struct {
	ID           string   `json:"id"`
	Code         string   `json:"code"`
	Name         string   `json:"name"`
	PriceMonthly int      `json:"priceMonthly"`
	OrderQuota   int      `json:"orderQuota"`
	PerOrderFee  int      `json:"perOrderFee"`
	Features     []string `json:"features"`
	Capabilities []string `json:"capabilities"`
	IsCustom     bool     `json:"isCustom"`
	AIChats      int      `json:"aiChats"` // buyer chats a period; 0 = no cap
	// logins the plan includes: admins count the owner, a CA's is free on top
	AdminSeats int `json:"adminSeats"`
	StaffSeats int `json:"staffSeats"`
}

type Subscription struct {
	PlanCode string `json:"planCode"`
	PlanName string `json:"planName"`
	Status   string `json:"status"`
	// PriceMonthly is the plan's price before GST (a negotiated one when set)
	PriceMonthly int      `json:"priceMonthly"`
	OrderQuota   int      `json:"orderQuota"`
	PerOrderFee  int      `json:"perOrderFee"`
	StartsAt     string   `json:"startsAt"`
	EndsAt       string   `json:"endsAt"`
	ResetsAt     string   `json:"resetsAt"`     // when the counts start again
	Capabilities []string `json:"capabilities"` // what the UI may show unlocked
	// OrdersUsed counts orders since StartsAt, the period overage is billed on
	OrdersUsed int `json:"ordersUsed"`
	// AIChats is the buyer chats this period includes (0 = no cap), the
	// add-on's included; AIChatsUsed what the period used; AIChatsExtra the
	// bought ones still left
	AIChats      int `json:"aiChats"`
	AIChatsUsed  int `json:"aiChatsUsed"`
	AIChatsExtra int `json:"aiChatsExtra"`
	// AIStopped: no chats left, so the assistant answers nobody new;
	// AIDraftsStopped: the draft grace is spent too
	AIStopped       bool `json:"aiStopped"`
	AIDraftsStopped bool `json:"aiDraftsStopped"`
	// WhatsAppAddon is the own-number add-on billed with the plan;
	// WhatsAppIncluded when the plan carries it anyway
	WhatsAppAddon    bool `json:"whatsappAddon"`
	WhatsAppIncluded bool `json:"whatsappIncluded"`
	WACredits        int  `json:"waCredits"`
	// Autopay is the Razorpay mandate: "" (never) | pending | active | halted | cancelled
	Autopay     string `json:"autopay"`
	AutopayPlan string `json:"autopayPlan,omitempty"`
}

func (s *Service) List(ctx context.Context) ([]Plan, error) {
	rows, err := s.pool.Query(ctx, `select id, code, name, price_monthly, order_quota, per_order_fee,
		features, capabilities, is_custom, ai_chats, admin_seats, staff_seats
		from plans where active and not is_custom order by price_monthly`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var plans []Plan
	for rows.Next() {
		var p Plan
		var features, caps []byte
		if err := rows.Scan(&p.ID, &p.Code, &p.Name, &p.PriceMonthly, &p.OrderQuota, &p.PerOrderFee,
			&features, &caps, &p.IsCustom, &p.AIChats, &p.AdminSeats, &p.StaffSeats); err != nil {
			return nil, err
		}
		json.Unmarshal(features, &p.Features)
		json.Unmarshal(caps, &p.Capabilities)
		// the first plan up with offers says so, once they can be sent
		if s.cfg.OffersEnabled && slices.Contains(p.Capabilities, "broadcasts") &&
			!slices.ContainsFunc(plans, func(o Plan) bool { return slices.Contains(o.Capabilities, "broadcasts") }) {
			p.Features = append(p.Features, "Broadcasts, cart reminders and back-in-stock alerts from your own WhatsApp number")
		}
		plans = append(plans, p)
	}
	return plans, rows.Err()
}

func (s *Service) Current(ctx context.Context, bizID string) (*Subscription, error) {
	var sub Subscription
	var startsAt, endsAt, resetsAt time.Time
	var customPrice *int
	var caps []byte
	var live bool
	var m chatMeter
	err := s.pool.QueryRow(ctx, `select p.code, p.name, s.status, p.price_monthly, s.custom_price, `+quotaSQL+`, p.per_order_fee, s.starts_at, s.ends_at,
		case when `+longPeriodSQL+` then s.starts_at + interval '30 days' else s.ends_at end,
		`+capsSQL+`, p.capabilities ? 'waManaged', s.wa_addon, `+credits.LeftSQL(credits.Offers)+`, s.autopay, s.autopay_plan,
		(select count(*) from orders o where o.business_id = s.business_id
			and o.created_at >= s.starts_at and o.status <> 'cancelled' and o.replacement_of is null),
		`+chatsSQL+`, s.chats_used, `+credits.LeftSQL(credits.Chats)+`, s.chats_over, `+LiveSQL+`
		from subscriptions s join plans p on p.id = s.plan_id where s.business_id = $1`, bizID).Scan(
		&sub.PlanCode, &sub.PlanName, &sub.Status, &sub.PriceMonthly, &customPrice, &sub.OrderQuota, &sub.PerOrderFee, &startsAt, &endsAt, &resetsAt,
		&caps, &sub.WhatsAppIncluded, &sub.WhatsAppAddon, &sub.WACredits, &sub.Autopay, &sub.AutopayPlan, &sub.OrdersUsed,
		&m.allowance, &m.used, &m.packs, &m.over, &live)
	if err != nil {
		return nil, err
	}
	json.Unmarshal(caps, &sub.Capabilities)
	if sub.Capabilities == nil {
		sub.Capabilities = []string{}
	}
	if customPrice != nil {
		sub.PriceMonthly = *customPrice
	}
	sub.AIChats, sub.AIChatsUsed, sub.AIChatsExtra = m.allowance, m.used, m.packs
	sub.AIStopped, sub.AIDraftsStopped = m.stopped(), m.draftsStopped()
	if sub.Status != "expired" && !live {
		sub.Status = "expired"
	}
	sub.StartsAt = startsAt.Format(time.RFC3339)
	sub.EndsAt = endsAt.Format(time.RFC3339)
	sub.ResetsAt = resetsAt.Format(time.RFC3339)
	return &sub, nil
}

// capsSQL is a subscription's capabilities over subscriptions s and plans p:
// the plan's, plus the own-WhatsApp number when bought as an add-on.
const capsSQL = `case when s.wa_addon and not p.capabilities ? 'waManaged'
	then p.capabilities || '["waManaged"]'::jsonb else p.capabilities end`

// LiveSQL is "the plan still runs" over subscriptions s. An autopay seller
// keeps three days past ends_at: Razorpay bills on the calendar month (our
// period is 30 days) and can charge hours late, so the store must not pause,
// nor the seller be told the plan ended, while that charge is on its way.
const LiveSQL = `(s.ends_at > now() or s.autopay = 'active' and s.ends_at > now() - interval '3 days')`

// Checkout creates a platform Razorpay order for one month of the given plan,
// the WhatsApp add-on when asked for, and any per-order fees the seller ran
// up above their current quota, each with GST. While autopay is on the plan
// renews by itself: a second, manual renewal would charge the month twice.
func (s *Service) Checkout(ctx context.Context, bizID, planCode string, whatsapp bool) (httpx.M, error) {
	var autopay string
	if err := s.pool.QueryRow(ctx, `select autopay from subscriptions where business_id=$1`, bizID).Scan(&autopay); err != nil {
		return nil, errors.New("no subscription found")
	}
	if autopay == "active" {
		return nil, errors.New("autopay renews your plan by itself. Turn it off first to change plan or add-ons")
	}
	q, err := s.quote(ctx, bizID, planCode, whatsapp, true)
	if err != nil {
		return nil, err
	}
	if q.WhatsAppBlocked != "" {
		return nil, errors.New(q.WhatsAppBlocked)
	}
	if q.Total <= 0 {
		return nil, errors.New("this plan has nothing to charge")
	}
	rzpOrderID, err := s.platform.CreateOrder(ctx, q.Total, "sub-"+bizID[:8], map[string]string{
		"businessId": bizID, "planCode": planCode, "kind": "subscription",
	})
	if err != nil {
		return nil, s.tryAgain("razorpay order", err)
	}
	notes := jsonOf(map[string]any{"planCode": planCode, "whatsapp": q.addon, "periodFrom": q.PeriodFrom, "lines": q.Lines})
	if _, err := s.pool.Exec(ctx, `insert into payments (business_id, kind, razorpay_order_id, amount, notes)
		values ($1, 'subscription', $2, $3, $4::jsonb)`, bizID, rzpOrderID, q.Total, notes); err != nil {
		return nil, s.tryAgain("payment record", err)
	}
	// same shape the buyer checkout returns, so one Razorpay hook drives both
	return httpx.M{"mode": "gateway", "razorpayOrderId": rzpOrderID, "razorpayKeyId": s.platform.KeyID(),
		"amount": q.Total, "planAmount": q.Plan, "overageAmount": q.Overage, "overageOrders": q.OverageOrders,
		"currency": "INR", "planCode": planCode, "businessName": "CartHedge", "orderCode": "Subscription",
		"kind": "subscription", "quote": q}, nil
}

// Quote is the renewal price a seller would pay now, for Billing to show
// before they pay.
func (s *Service) Quote(ctx context.Context, bizID, planCode string, whatsapp bool) (*Quote, error) {
	return s.quote(ctx, bizID, planCode, whatsapp, true)
}

// tryAgain logs an infrastructure failure and gives the seller a plain
// message: database and gateway errors carry hosts and payloads.
func (s *Service) tryAgain(step string, err error) error {
	s.log.Error("billing step failed", "step", step, "err", err)
	return errors.New("could not start the payment just now. Try again in a moment")
}

// VerifyCheckout confirms a Razorpay payment for a plan or a top-up and
// applies it: a plan activates or extends, a top-up adds what it bought.
func (s *Service) VerifyCheckout(ctx context.Context, bizID, rzpOrderID, rzpPaymentID, signature string) error {
	if !payment.VerifySignature(rzpOrderID, rzpPaymentID, signature, s.cfg.RazorpayKeySecret) {
		return errors.New("payment signature verification failed")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// pending → paid exactly once: a replayed verify, or one landing after the
	// webhook already settled this payment, must not buy another 30 days
	var kind, planCode, paymentID string
	err = tx.QueryRow(ctx, `update payments set status='paid', razorpay_payment_id=$2, updated_at=now()
		where razorpay_order_id=$1 and business_id=$3 and kind in ('subscription','topup') and status<>'paid'
		returning kind, coalesce(notes->>'planCode', ''), id`, rzpOrderID, rzpPaymentID, bizID).Scan(&kind, &planCode, &paymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		var exists bool
		tx.QueryRow(ctx, `select exists(select 1 from payments where razorpay_order_id=$1 and business_id=$2
			and kind in ('subscription','topup'))`, rzpOrderID, bizID).Scan(&exists)
		if !exists {
			return errors.New("payment record not found")
		}
		return nil // already settled
	}
	if err != nil {
		return err
	}
	if kind == "topup" {
		err = payment.ApplyTopup(ctx, tx, bizID, paymentID)
	} else {
		err = payment.ActivateSubscription(ctx, tx, bizID, planCode, paymentID)
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.invalidate(ctx, bizID)
	if kind == "topup" {
		return nil
	}
	// a mandate that was waiting for approval or had stopped charging would
	// bill again on top of what was just paid by hand: stop it, the seller
	// can set autopay up again on the plan they now have
	var autopay string
	s.pool.QueryRow(ctx, `select autopay from subscriptions where business_id=$1`, bizID).Scan(&autopay)
	if autopay == "pending" || autopay == "halted" {
		s.CancelAutopay(ctx, bizID)
	}
	return nil
}

// Cancel stops renewal: access runs to the end of the paid period, and any
// autopay mandate is cancelled so nothing is charged again.
func (s *Service) Cancel(ctx context.Context, bizID string) error {
	if err := s.CancelAutopay(ctx, bizID); err != nil {
		return err
	}
	// a trial has nothing to renew and stays a trial, with a trial's caps
	_, err := s.pool.Exec(ctx, `update subscriptions set status='cancelled', updated_at=now() where business_id=$1 and status='active'`, bizID)
	s.invalidate(ctx, bizID)
	return err
}

// CustomRequest records a custom-plan enquiry for the admin panel and
// notifies the platform team by email when configured.
func (s *Service) CustomRequest(ctx context.Context, bizID, message string, expectedOrders int) error {
	var name, email string
	if err := s.pool.QueryRow(ctx, `select name, email from businesses where id=$1`, bizID).Scan(&name, &email); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `insert into plan_requests (business_id, message, expected_orders)
		values ($1, $2, $3)`, bizID, message, expectedOrders); err != nil {
		return err
	}
	if to := s.cfg.AdminEmail; to != "" {
		s.notify.Async("customPlan", func() error {
			return s.notify.Email(to, "Custom plan request: "+name,
				fmt.Sprintf("Business: %s (%s)\nExpected orders/month: %d\n\n%s", name, email, expectedOrders, message))
		})
	}
	return nil
}

// Access is what every seller request needs to know about the plan: whether it
// still runs, and which paid features it may reach.
type Access struct {
	Active bool `json:"active"`
	// Suspended is the admin's switch, told apart from a lapsed plan so the
	// seller is not sent to a paywall that payment cannot clear
	Suspended bool `json:"suspended"`
	// Deleted is a seller-closed account inside its restore window
	Deleted      bool     `json:"deleted"`
	Capabilities []string `json:"capabilities"`
}

// access loads the subscription gate and plan entitlements in one round trip;
// cached 2 minutes and dropped wherever the subscription changes.
// It returns an error rather than a zero Access when the lookup itself fails.
// Collapsing "the database did not answer" into Active:false told a paying
// seller their subscription had expired during a brief outage, and told their
// buyers the shop was closed — a billing accusation caused by our own downtime.
// Callers decide: the gate answers 503, the boolean helpers stay conservative.
func (s *Service) access(ctx context.Context, bizID string) (Access, error) {
	key := "sub:" + bizID
	var a Access
	if raw, err := s.rdb.Get(ctx, key).Bytes(); err == nil && json.Unmarshal(raw, &a) == nil {
		return a, nil
	}
	var caps []byte
	err := s.pool.QueryRow(ctx, `select
		b.status = 'active' and s.status in ('trial','active','cancelled') and `+LiveSQL+`,
		b.status not in ('active','deleted'), b.status = 'deleted', `+capsSQL+`
		from subscriptions s join businesses b on b.id = s.business_id
		join plans p on p.id = s.plan_id where s.business_id = $1`, bizID).Scan(&a.Active, &a.Suspended, &a.Deleted, &caps)
	if errors.Is(err, pgx.ErrNoRows) {
		// genuinely no subscription row — that IS inactive, not a fault
		return Access{}, nil
	}
	if err != nil {
		return Access{}, err
	}
	json.Unmarshal(caps, &a.Capabilities)
	if raw, err := json.Marshal(a); err == nil {
		s.rdb.Set(ctx, key, raw, 2*time.Minute)
	}
	return a, nil
}

// IsActive reports whether the business can take orders. A lookup failure is
// reported as not-active because these callers have no way to say "unknown" —
// but it is logged, so an outage shows up as our fault and not as a wave of
// mysteriously paused storefronts.
func (s *Service) IsActive(ctx context.Context, bizID string) bool {
	a, err := s.access(ctx, bizID)
	if err != nil {
		slog.Error("subscription lookup failed; treating store as paused", "businessId", bizID, "err", err)
		return false
	}
	return a.Active
}

// HasFeature reports whether the plan includes a capability; used on buyer
// routes, which carry no seller context to read it from.
func (s *Service) HasFeature(ctx context.Context, bizID, feature string) bool {
	a, err := s.access(ctx, bizID)
	if err != nil {
		slog.Error("capability lookup failed", "businessId", bizID, "feature", feature, "err", err)
		return false
	}
	return a.Active && slices.Contains(a.Capabilities, feature)
}

func (s *Service) invalidate(ctx context.Context, bizID string) {
	s.rdb.Del(ctx, "sub:"+bizID)
}

// RequireActive blocks seller APIs once the trial/subscription lapses, and
// carries the plan's capabilities forward for the per-feature gates.
func (s *Service) RequireActive(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		bizID := middleware.BusinessID(ctx)
		a, err := s.access(ctx, bizID)
		if err != nil {
			// Our fault, not a billing problem. Saying "subscription expired"
			// here accuses a paying seller of not paying and sends them to the
			// billing page during what is actually our outage.
			slog.Error("subscription gate lookup failed", "businessId", bizID, "err", err)
			httpx.JSON(w, http.StatusServiceUnavailable, httpx.M{
				"error": "we could not check your plan just now, try again in a moment",
				"code":  "planCheckUnavailable",
			})
			return
		}
		if a.Suspended {
			httpx.JSON(w, http.StatusForbidden, httpx.M{"error": "account suspended, contact support", "code": "accountSuspended"})
			return
		}
		if a.Deleted {
			httpx.JSON(w, http.StatusForbidden, httpx.M{"error": "this account is scheduled for deletion", "code": "accountDeleted"})
			return
		}
		if !a.Active {
			httpx.JSON(w, http.StatusPaymentRequired, httpx.M{"error": "subscription expired", "code": "subscriptionExpired"})
			return
		}
		next.ServeHTTP(w, r.WithContext(middleware.WithFeatures(ctx, a.Capabilities)))
	})
}
