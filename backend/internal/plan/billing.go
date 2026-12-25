package plan

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"carthedge/internal/alert"
	"carthedge/internal/gst"
	"carthedge/internal/invoice"
	"carthedge/internal/notify"
	"carthedge/internal/payment"

	"github.com/jackc/pgx/v5"
)

// Prices are quoted before GST (paise); checkout adds GST at the billing
// profile's rate once CartHedge is GST-registered.
const (
	WhatsAppAddon = payment.WhatsAppAddon
	// draftGrace is how far past the plan's AI allowance (and any top-up)
	// the assistant still reads chats into drafts, in percent of the plan:
	// sellers keep getting orders written down while they decide, and the
	// cost stays bounded.
	draftGrace = 20
)

// Pack is a one-time top-up: AI replies that never expire, or WhatsApp
// marketing messages (broadcasts, cart reminders, back-in-stock alerts).
type Pack struct {
	Code  string `json:"code"`  // ai | wa
	Qty   int    `json:"qty"`   // replies or messages
	Price int    `json:"price"` // paise, before GST
	Label string `json:"label"`
}

// Packs priced to cover a premium model (≈₹1.30 a reply) and Meta's
// marketing rate (≈₹0.89 a message with forex), gateway fee included.
var Packs = []Pack{
	{Code: "ai", Qty: 500, Price: 89900, Label: "500 AI replies"},
	{Code: "wa", Qty: 1000, Price: 119900, Label: "1,000 WhatsApp offer messages"},
}

func packFor(code string) (Pack, bool) {
	i := slices.IndexFunc(Packs, func(p Pack) bool { return p.Code == code })
	if i < 0 {
		return Pack{}, false
	}
	return Packs[i], true
}

// Quote is what a renewal costs, part by part. Bases are before GST; each
// line is priced with its GST so the lines add up to Total exactly.
type Quote struct {
	PlanCode         string               `json:"planCode"`
	PlanName         string               `json:"planName"`
	Plan             int                  `json:"plan"`
	WhatsApp         int                  `json:"whatsapp"`
	WhatsAppIncluded bool                 `json:"whatsappIncluded"`
	Overage          int                  `json:"overage"`
	OverageOrders    int                  `json:"overageOrders"`
	OverageCapped    bool                 `json:"overageCapped"`
	Subtotal         int                  `json:"subtotal"`
	GSTRate          int                  `json:"gstRate"`
	GST              int                  `json:"gst"`
	Total            int                  `json:"total"`
	Lines            []invoice.ChargeLine `json:"lines"`
	// WhatsAppBlocked says why the add-on cannot be bought right now (no
	// number could be connected after paying); empty when it can
	WhatsAppBlocked string `json:"whatsappBlocked,omitempty"`
	// PeriodFrom is where the overage count stopped: the next period starts here
	PeriodFrom time.Time `json:"periodFrom"`
	// RunsUntil is how long the plan runs once this is paid; CarryDays is what
	// the days left now count for on this plan (payment.CarrySQL)
	RunsUntil time.Time `json:"runsUntil"`
	CarryDays int       `json:"carryDays"`
	// addon is whether the payment turns the WhatsApp add-on on (else off)
	addon bool
}

func (q *Quote) add(desc string, base, rate int) {
	if base <= 0 {
		return
	}
	g := gst.AddTo(base, rate)
	q.Subtotal += base
	q.Total += g
	q.Lines = append(q.Lines, invoice.ChargeLine{Description: desc, Gross: g})
}

// quote prices a month of planCode for this seller: the plan (or their
// negotiated price), the WhatsApp add-on when asked for and not included,
// and, withOverage, the orders taken above the current quota.
func (s *Service) quote(ctx context.Context, bizID, planCode string, whatsapp, withOverage bool) (*Quote, error) {
	price, name, err := s.renewalPrice(ctx, bizID, planCode)
	if err != nil {
		return nil, err
	}
	var caps []string
	var custom, addonNow bool
	if err := s.pool.QueryRow(ctx, `select (select coalesce(capabilities, '[]'::jsonb) from plans where code=$2),
		s.custom_price is not null and s.plan_id = (select id from plans where code=$2), s.wa_addon
		from subscriptions s where s.business_id=$1`, bizID, planCode).Scan(&caps, &custom, &addonNow); err != nil {
		return nil, s.tryAgain("quote", err)
	}
	rate := invoice.PlatformGSTRate(ctx, s.pool)
	q := &Quote{PlanCode: planCode, PlanName: name, Plan: price, GSTRate: rate}
	q.WhatsAppIncluded = slices.Contains(caps, "waManaged")
	q.addon = whatsapp && !q.WhatsAppIncluded
	if q.addon && !(custom && addonNow) { // a negotiated price covers an add-on the seller already had
		q.WhatsApp = WhatsAppAddon
	}
	if q.addon && !addonNow && s.whatsappBlocked != nil {
		if err := s.whatsappBlocked(ctx, bizID); err != nil {
			q.WhatsAppBlocked = err.Error()
		}
	}
	if err := s.pool.QueryRow(ctx, `select now() + c.d + interval '30 days', round(extract(epoch from c.d) / 86400)::int
		from subscriptions s join plans o on o.id = s.plan_id join plans n on n.code = $2,
		lateral (select `+payment.CarrySQL+` as d) c where s.business_id = $1`, bizID, planCode, q.addon).Scan(&q.RunsUntil, &q.CarryDays); err != nil {
		return nil, s.tryAgain("quote", err)
	}
	q.add("CartHedge "+name+" plan, 30 days", q.Plan, rate)
	q.add("Own WhatsApp number, 30 days", q.WhatsApp, rate)
	q.PeriodFrom = time.Now()
	if withOverage {
		o, err := s.Overage(ctx, bizID)
		if err != nil {
			return nil, s.tryAgain("overage", err)
		}
		q.Overage, q.OverageOrders, q.OverageCapped, q.PeriodFrom = o.Fee, o.Orders, o.Capped, o.Until
		q.add(fmt.Sprintf("%d orders above the plan quota", o.Orders), q.Overage, rate)
	}
	q.GST = q.Total - q.Subtotal
	if q.Lines == nil {
		q.Lines = []invoice.ChargeLine{}
	}
	return q, nil
}

// OverageInfo is the orders taken above the plan quota since the last renewal.
type OverageInfo struct {
	Fee    int `json:"fee"` // paise, before GST
	Orders int `json:"orders"`
	// Cap is the most one month's overage can cost (0 = no cap): the gap to
	// the next plan up, so extra orders never cost more than upgrading
	Cap    int       `json:"cap"`
	Capped bool      `json:"capped"`
	Until  time.Time `json:"-"` // the count runs to here
}

// longPeriodSQL is a subscription paid up at least a week past its quota
// month: RollPeriods closes the month and starts another. Under a week, the
// running quota lasts to the end.
const longPeriodSQL = `s.ends_at >= s.starts_at + interval '37 days'`

// Overage prices the orders taken above the plan quota in the current month
// and in any month RollPeriods closed since the last renewal. Billed at
// renewal, so seller cost scales with seller success.
func (s *Service) Overage(ctx context.Context, bizID string) (OverageInfo, error) {
	return s.overage(ctx, s.pool, bizID)
}

func (s *Service) overage(ctx context.Context, db invoice.Querier, bizID string) (OverageInfo, error) {
	var o OverageInfo
	var quota, perOrderFee, used, price, pastOrders, pastFee int
	var next *int
	err := db.QueryRow(ctx, `select p.order_quota, p.per_order_fee, coalesce(s.custom_price, p.price_monthly),
		(select min(n.price_monthly) from plans n where n.active and not n.is_custom and n.price_monthly > p.price_monthly),
		u.until, s.past_over_orders, s.past_over_fee,
		(select count(*) from orders o where o.business_id = s.business_id
			and o.created_at >= s.starts_at and o.created_at < u.until and o.status <> 'cancelled' and o.replacement_of is null)
		from subscriptions s join plans p on p.id = s.plan_id,
		lateral (select case when `+longPeriodSQL+` then least(now(), s.starts_at + interval '30 days') else now() end as until) u
		where s.business_id = $1`,
		bizID).Scan(&quota, &perOrderFee, &price, &next, &o.Until, &pastOrders, &pastFee, &used)
	if err != nil {
		return o, err
	}
	o.Orders = max(used-quota, 0)
	o.Fee = o.Orders * perOrderFee
	if next != nil {
		o.Cap = max(*next-price, 0)
		if o.Fee > o.Cap {
			o.Fee, o.Capped = o.Cap, true
		}
	}
	o.Orders += pastOrders
	o.Fee += pastFee
	return o, nil
}

// RollPeriods gives sellers paid up past their quota month (longPeriodSQL) a
// new one: orders and AI replies count from zero, and the closed month's
// overage is kept for the next renewal. Run by the jobs ticker.
func (s *Service) RollPeriods(ctx context.Context) (int, error) {
	const due = `s.status in ('trial','active','cancelled') and s.starts_at + interval '30 days' <= now() and ` + longPeriodSQL
	rows, err := s.pool.Query(ctx, `select s.business_id from subscriptions s where `+due)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	rolled := 0
	for _, bizID := range ids {
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			// the row lock keeps a payment or an AI charge out until the month is closed
			var one int
			err := tx.QueryRow(ctx, `select 1 from subscriptions s where s.business_id = $1 and `+due+` for update`, bizID).Scan(&one)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // renewed meanwhile
			}
			if err != nil {
				return err
			}
			o, err := s.overage(ctx, tx, bizID)
			if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `update subscriptions set starts_at = $2, ai_used = 0, ai_over = 0,
				past_over_orders = $3, past_over_fee = $4, updated_at = now() where business_id = $1`, bizID, o.Until, o.Orders, o.Fee); err == nil {
				rolled++
			}
			return err
		})
		if err != nil {
			s.log.Error("quota month not rolled over", "businessId", bizID, "err", err)
		}
	}
	return rolled, nil
}

// aiAllowance is the AI replies a period includes for this plan and status
// (0 = no cap): the trial is capped whatever the trial plan allows.
func (s *Service) aiAllowance(planReplies int, status string) int {
	if status == "trial" && s.cfg.TrialAIReplies > 0 {
		if planReplies == 0 {
			return s.cfg.TrialAIReplies
		}
		return min(planReplies, s.cfg.TrialAIReplies)
	}
	return planReplies
}

// aiMeter is a period's AI account, in half-replies: an answer sent costs 2,
// reading a chat into a draft or an enquiry costs 1.
type aiMeter struct {
	used, extra, over int
	allowance         int // replies; 0 = no cap
	startsAt          time.Time
}

// left is what may still be spent before the plan and top-ups run out.
func (m aiMeter) left() int {
	return max(0, 2*m.allowance-m.used) + m.extra
}

// spend books h half-replies: first from the plan, then from top-ups, and
// whatever is left past both counts as grace.
func (m aiMeter) spend(h int) aiMeter {
	fromPlan := min(h, max(0, 2*m.allowance-m.used))
	fromExtra := min(h-fromPlan, m.extra)
	m.used += h
	m.extra -= fromExtra
	m.over += h - fromPlan - fromExtra
	return m
}

func (s *Service) meter(ctx context.Context, q invoice.Querier, bizID, lock string) (aiMeter, error) {
	var m aiMeter
	var planReplies int
	var status string
	err := q.QueryRow(ctx, `select s.ai_used, s.ai_extra, s.ai_over, p.ai_replies, s.status, s.starts_at
		from subscriptions s join plans p on p.id = s.plan_id where s.business_id = $1`+lock, bizID).Scan(
		&m.used, &m.extra, &m.over, &planReplies, &status, &m.startsAt)
	m.allowance = s.aiAllowance(planReplies, status)
	return m, err
}

// AIReply says whether the assistant may still answer buyers on its own this
// period. When the plan and top-ups run out it stops (chats still become
// drafts for a while, see AIDraft) and the seller is told once.
func (s *Service) AIReply(ctx context.Context, bizID string) bool {
	m, err := s.meter(ctx, s.pool, bizID, "")
	if err != nil {
		return true // the plan gate already decided access; a lookup blip must not mute the shop
	}
	if m.allowance == 0 || m.left() > 0 {
		return true
	}
	s.usageAlert(ctx, bizID, "aiOut", m.startsAt, alert.Alert{Kind: "aiAllowance",
		Title: "Your AI replies for this period are used up",
		Body: "The assistant has stopped answering buyers on its own. Chats still turn into order drafts on the AI desk for now. " +
			"Add 500 AI replies or upgrade your plan to keep it answering.",
		Path: "/app/billing"})
	return false
}

// AIDraft says whether the assistant may still read a chat into a draft or
// an enquiry: past the allowance and top-ups it keeps going for another
// draftGrace percent of the plan, then stops too.
func (s *Service) AIDraft(ctx context.Context, bizID string) bool {
	m, err := s.meter(ctx, s.pool, bizID, "")
	if err != nil {
		return true
	}
	if m.allowance == 0 || m.left() > 0 || m.over < 2*m.allowance*draftGrace/100 {
		return true
	}
	s.usageAlert(ctx, bizID, "aiDraftsOut", m.startsAt, alert.Alert{Kind: "aiAllowance",
		Title: "AI drafts are paused until you add replies",
		Body:  "Buyer chats still arrive in your inbox, but the assistant no longer reads them into order drafts. Add 500 AI replies or upgrade to turn it back on.",
		Path:  "/app/billing"})
	return false
}

// ChargeAI books AI work against the seller's period, in half-replies (an
// answer sent 2, a chat read into a draft 1). The row lock keeps parallel
// chats from spending the same top-up twice.
func (s *Service) ChargeAI(ctx context.Context, bizID string, halves int) {
	if halves <= 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		m, err := s.meter(ctx, tx, bizID, " for update of s")
		if err != nil {
			return err
		}
		after := m.spend(halves)
		if m.allowance == 0 {
			after = aiMeter{used: m.used + halves, extra: m.extra, over: m.over}
		}
		if _, err := tx.Exec(ctx, `update subscriptions set ai_used=$2, ai_extra=$3, ai_over=$4 where business_id=$1`,
			bizID, after.used, after.extra, after.over); err != nil {
			return err
		}
		// four-fifths of the plan gone, with nothing bought on top: a heads-up
		// before the assistant stops
		if m.allowance > 0 && after.extra == 0 && m.used*5 < 2*m.allowance*4 && after.used*5 >= 2*m.allowance*4 {
			s.usageAlert(ctx, bizID, "ai80", m.startsAt, alert.Alert{Kind: "aiAllowance",
				Title: "80% of your AI replies are used",
				Body: fmt.Sprintf("%d of %d AI replies used this period. Add 500 AI replies or upgrade before the assistant stops answering on its own.",
					after.used/2, m.allowance),
				Path: "/app/billing"})
		}
		return nil
	})
	if err != nil {
		s.log.Error("ai usage not charged", "businessId", bizID, "halves", halves, "err", err)
		return
	}
	if s.events != nil {
		s.events.Publish(ctx, bizID, "usageChanged", map[string]any{"ai": true})
	}
}

// usageAlert tells the seller once per billing period per kind.
func (s *Service) usageAlert(ctx context.Context, bizID, kind string, period time.Time, a alert.Alert) {
	if s.alerts == nil {
		return
	}
	key := fmt.Sprintf("usageAlert:%s:%s:%d", bizID, kind, period.Unix())
	if first, err := s.rdb.SetNX(ctx, key, 1, 45*24*time.Hour).Result(); err != nil || !first {
		return
	}
	s.alerts.Seller(bizID, a)
}

// UsageAlerts warns sellers nearing or past their order quota, once per
// period at 80% and at 100%. Run by the jobs ticker.
// ponytail: one counted scan over live plans; batch by business once there
// are tens of thousands of sellers.
func (s *Service) UsageAlerts(ctx context.Context) (int, error) {
	rows, err := s.pool.Query(ctx, `select s.business_id, s.starts_at, p.order_quota, p.per_order_fee,
		exists(select 1 from plans n where n.active and not n.is_custom and n.price_monthly > p.price_monthly),
		(select count(*) from orders o where o.business_id = s.business_id
			and o.created_at >= s.starts_at and o.status <> 'cancelled' and o.replacement_of is null)
		from subscriptions s join plans p on p.id = s.plan_id join businesses b on b.id = s.business_id
		where b.status = 'active' and s.status in ('trial','active','cancelled') and p.order_quota > 0 and `+LiveSQL)
	if err != nil {
		return 0, err
	}
	type due struct {
		bizID           string
		startsAt        time.Time
		quota, fee, use int
		capped          bool
	}
	var list []due
	for rows.Next() {
		var d due
		if rows.Scan(&d.bizID, &d.startsAt, &d.quota, &d.fee, &d.capped, &d.use) == nil && d.use*5 >= d.quota*4 {
			list = append(list, d)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	each := " each"
	if invoice.PlatformGSTRate(ctx, s.pool) > 0 {
		each = " + GST each"
	}
	sent := 0
	for _, d := range list {
		extra := ""
		if d.fee > 0 {
			extra = " Orders above the quota cost " + notify.Rupees(d.fee) + each + ", added to your next renewal"
			if d.capped {
				extra += ", and never more than moving up a plan"
			}
			extra += "."
		}
		kind, a := "orders80", alert.Alert{Kind: "orderQuota",
			Title: "80% of your plan's orders are used",
			Body:  fmt.Sprintf("%d of %d orders this period.%s", d.use, d.quota, extra),
			Path:  "/app/billing"}
		if d.use >= d.quota {
			kind, a.Title = "orders100", "Your plan's order quota is used up"
			a.Body = fmt.Sprintf("%d of %d orders this period. Your store keeps taking orders.%s", d.use, d.quota, extra)
		}
		s.usageAlert(ctx, d.bizID, kind, d.startsAt, a)
		sent++
	}
	return sent, nil
}

// TopupCheckout starts a one-time payment for a pack. The plan must be
// running: a lapsed store renews first.
func (s *Service) TopupCheckout(ctx context.Context, bizID, code string) (map[string]any, error) {
	pack, ok := packFor(code)
	if !ok {
		return nil, errors.New("pick a top-up from the list")
	}
	a, err := s.access(ctx, bizID)
	if err != nil {
		return nil, s.tryAgain("plan check", err)
	}
	if !a.Active {
		return nil, errors.New("renew your plan first, then add a top-up")
	}
	if pack.Code == "wa" && !slices.ContainsFunc([]string{"broadcasts", "recovery", "waitlist"},
		func(c string) bool { return slices.Contains(a.Capabilities, c) }) {
		return nil, errors.New("WhatsApp offer messages come with Growth and Pro")
	}
	rate := invoice.PlatformGSTRate(ctx, s.pool)
	q := Quote{GSTRate: rate}
	q.add(pack.Label+", one-time", pack.Price, rate)
	q.GST = q.Total - q.Subtotal
	rzpOrderID, err := s.platform.CreateOrder(ctx, q.Total, "topup-"+bizID[:8], map[string]string{
		"businessId": bizID, "pack": pack.Code, "kind": "topup",
	})
	if err != nil {
		return nil, s.tryAgain("razorpay order", err)
	}
	if _, err := s.pool.Exec(ctx, `insert into payments (business_id, kind, razorpay_order_id, amount, notes)
		values ($1, 'topup', $2, $3, $4::jsonb)`, bizID, rzpOrderID, q.Total,
		jsonOf(map[string]any{"pack": pack.Code, "qty": pack.Qty, "lines": q.Lines})); err != nil {
		return nil, s.tryAgain("payment record", err)
	}
	return map[string]any{"mode": "gateway", "razorpayOrderId": rzpOrderID, "razorpayKeyId": s.platform.KeyID(),
		"amount": q.Total, "currency": "INR", "businessName": "CartHedge", "orderCode": pack.Label,
		"kind": "topup", "quote": q}, nil
}
