package plan

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"carthedge/internal/alert"
	"carthedge/internal/credits"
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
	// WhatsAppAddonChats is the buyer chats the own-number add-on brings along
	WhatsAppAddonChats = 50
	// chatHalves is one buyer chat in half-replies: 12 AI replies. An answer
	// sent is 2, reading a chat into a draft or an enquiry 1.
	chatHalves = 24
	// chatDays is how long a chat stays open: past it, or past its replies, the
	// same buyer starts another one
	chatDays = 3
	// draftGrace is how far past the plan's chats (and any pack) the assistant
	// still reads chats into drafts, in percent of the plan: sellers keep
	// getting orders written down while they decide, and the cost stays bounded.
	draftGrace = 20
)

// Pack is a one-time top-up on the plan: buyer chats, or WhatsApp marketing
// messages (broadcasts, cart reminders, back-in-stock alerts).
type Pack struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`  // credits.Chats | credits.Offers
	Qty   int    `json:"qty"`   // chats or messages
	Days  int    `json:"days"`  // valid for
	Price int    `json:"price"` // paise, before GST
	Label string `json:"label"`
}

// packs are priced over ₹0.25 an AI reply at 12 replies a chat, and over
// Meta's marketing rate (≈₹1.02 a message with GST), gateway fee included.
var packs = []Pack{
	{ID: "chats50", Kind: credits.Chats, Qty: 50, Days: 365, Price: 29900, Label: "50 buyer chats"},
	{ID: "chats200", Kind: credits.Chats, Qty: 200, Days: 365, Price: 99900, Label: "200 buyer chats"},
	{ID: "chats500", Kind: credits.Chats, Qty: 500, Days: 365, Price: 244900, Label: "500 buyer chats"},
	{ID: "offers500", Kind: credits.Offers, Qty: 500, Days: 90, Price: 69900, Label: "500 WhatsApp offer messages"},
	{ID: "offers1000", Kind: credits.Offers, Qty: 1000, Days: 90, Price: 129900, Label: "1,000 WhatsApp offer messages"},
}

// Packs are the top-ups on sale: offer messages only while offers can be sent
// (cfg.OffersEnabled).
func (s *Service) Packs() []Pack {
	return slices.DeleteFunc(slices.Clone(packs), func(p Pack) bool { return p.Kind == credits.Offers && !s.cfg.OffersEnabled })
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
		q.Overage, q.OverageOrders, q.PeriodFrom = o.Fee, o.Orders, o.Until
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
	Fee    int       `json:"fee"` // paise, before GST
	Orders int       `json:"orders"`
	Until  time.Time `json:"-"` // the count runs to here
}

// quotaSQL is the orders a period includes over subscriptions s and plans p:
// the seller's own limit while it lasts (a trial, a plan sold before the
// allowances changed), else the plan's.
const quotaSQL = `coalesce(s.order_quota, p.order_quota)`

// chatsSQL is the buyer chats a period includes (0 = no cap): the seller's own
// limit or the plan's, plus what the own-WhatsApp add-on brings.
var chatsSQL = fmt.Sprintf(`(coalesce(s.ai_chats, p.ai_chats) + case when s.wa_addon and not p.capabilities ? 'waManaged'
	and coalesce(s.ai_chats, p.ai_chats) > 0 then %d else 0 end)`, WhatsAppAddonChats)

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
	var quota, perOrderFee, used, pastOrders, pastFee int
	err := db.QueryRow(ctx, `select `+quotaSQL+`, p.per_order_fee, u.until, s.past_over_orders, s.past_over_fee,
		(select count(*) from orders o where o.business_id = s.business_id
			and o.created_at >= s.starts_at and o.created_at < u.until and o.status <> 'cancelled' and o.replacement_of is null)
		from subscriptions s join plans p on p.id = s.plan_id,
		lateral (select case when `+longPeriodSQL+` then least(now(), s.starts_at + interval '30 days') else now() end as until) u
		where s.business_id = $1`,
		bizID).Scan(&quota, &perOrderFee, &o.Until, &pastOrders, &pastFee, &used)
	if err != nil {
		return o, err
	}
	over := max(used-quota, 0)
	o.Orders = over + pastOrders
	o.Fee = over*perOrderFee + pastFee
	return o, nil
}

// RollPeriods gives sellers paid up past their quota month (longPeriodSQL) a
// new one: orders and chats count from zero, and the closed month's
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
			if _, err = tx.Exec(ctx, `update subscriptions set starts_at = $2, chats_used = 0, chats_over = 0,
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

// chatMeter is a period's account of buyer chats.
type chatMeter struct {
	used      int // opened this period, whatever paid for them
	over      int // of those, past the plan and the packs (the draft grace)
	packs     int // bought and still valid
	allowance int // the plan's; 0 = no cap
	startsAt  time.Time
}

// stopped: no chats left, so the assistant answers nobody new.
func (m chatMeter) stopped() bool {
	return m.allowance > 0 && m.used >= m.allowance && m.packs == 0
}

// draftsStopped: the draft grace is spent too.
func (m chatMeter) draftsStopped() bool {
	return m.stopped() && m.over >= m.allowance*draftGrace/100
}

func (s *Service) meter(ctx context.Context, q invoice.Querier, bizID, lock string) (chatMeter, error) {
	var m chatMeter
	err := q.QueryRow(ctx, `select s.chats_used, s.chats_over, `+credits.LeftSQL(credits.Chats)+`, `+chatsSQL+`, s.starts_at
		from subscriptions s join plans p on p.id = s.plan_id where s.business_id = $1`+lock, bizID).Scan(
		&m.used, &m.over, &m.packs, &m.allowance, &m.startsAt)
	return m, err
}

// openChatSQL: this conversation's paid-for chat still has replies in it.
var openChatSQL = fmt.Sprintf(`coalesce(ai_chat_at > now() - interval '%d days' and ai_steps < %d, false)`, chatDays, chatHalves)

// chatOpen says whether AI work on convID ("" = the seller's own desk tools and
// practice chats) falls inside a chat that is already counted.
func (s *Service) chatOpen(ctx context.Context, bizID, convID string) bool {
	var open bool
	if convID == "" {
		s.pool.QueryRow(ctx, `select desk_steps between 1 and $2 - 1 from subscriptions where business_id = $1`, bizID, chatHalves).Scan(&open)
	} else {
		s.pool.QueryRow(ctx, `select `+openChatSQL+` from conversations where id = $1`, convID).Scan(&open)
	}
	return open
}

// AIReply says whether the assistant may answer this buyer on its own. When
// the plan's chats and the packs run out it finishes the chats already open and
// starts no new ones (they still become drafts for a while, see AIDraft), and
// the seller is told once.
func (s *Service) AIReply(ctx context.Context, bizID, convID string) bool {
	m, err := s.meter(ctx, s.pool, bizID, "")
	if err != nil {
		return true // the plan gate already decided access; a lookup blip must not mute the shop
	}
	if !m.stopped() || s.chatOpen(ctx, bizID, convID) {
		return true
	}
	s.usageAlert(ctx, bizID, "aiOut", m.startsAt, alert.Alert{Kind: "aiAllowance",
		Title: "Your AI chats for this period are used up",
		Body: "The assistant has stopped answering new buyers on its own. Chats still turn into order drafts on the AI desk for now. " +
			"Add a chat pack or upgrade your plan to keep it answering.",
		Path: "/app/billing#topup"})
	return false
}

// AIDraft says whether the assistant may still read a chat into a draft or an
// enquiry: past the plan and packs it keeps going for another draftGrace
// percent of the plan, then stops too.
func (s *Service) AIDraft(ctx context.Context, bizID, convID string) bool {
	m, err := s.meter(ctx, s.pool, bizID, "")
	if err != nil {
		return true
	}
	if !m.draftsStopped() || s.chatOpen(ctx, bizID, convID) {
		return true
	}
	s.usageAlert(ctx, bizID, "aiDraftsOut", m.startsAt, alert.Alert{Kind: "aiAllowance",
		Title: "AI drafts are paused until you add chats",
		Body:  "Buyer chats still arrive in your inbox, but the assistant no longer reads them into order drafts. Add a chat pack or upgrade to turn it back on.",
		Path:  "/app/billing#topup"})
	return false
}

// ChargeAI books AI work, in half-replies (an answer sent 2, a chat read into a
// draft 1), on the buyer's open chat. Only when none is open does it start one
// and spend a chat: the plan's first, then the pack that ends soonest, then the
// draft grace. The row locks keep parallel turns from spending one twice.
func (s *Service) ChargeAI(ctx context.Context, bizID, convID string, halves int) {
	if halves <= 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	opened := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// right-hand sides read the row as it was, so both columns agree
		var err error
		if convID == "" {
			err = tx.QueryRow(ctx, `with was as (select desk_steps between 1 and $3 - 1 as open from subscriptions where business_id = $1 for update)
				update subscriptions set desk_steps = case when was.open then desk_steps + $2 else $2 end
				from was where business_id = $1 returning not was.open`, bizID, halves, chatHalves).Scan(&opened)
		} else {
			err = tx.QueryRow(ctx, `with was as (select `+openChatSQL+` as open from conversations where id = $1 for update)
				update conversations set ai_steps = case when was.open then ai_steps + $2 else $2 end,
					ai_chat_at = case when was.open then ai_chat_at else now() end
				from was where id = $1 returning not was.open`, convID, halves).Scan(&opened)
		}
		if err != nil || !opened {
			return err
		}
		m, err := s.meter(ctx, tx, bizID, " for update of s")
		if err != nil {
			return err
		}
		over := 0
		if m.allowance > 0 && m.used >= m.allowance {
			lot, err := credits.Take(ctx, tx, bizID, credits.Chats)
			if err != nil {
				return err
			}
			if lot == "" {
				over = 1
			}
		}
		if _, err := tx.Exec(ctx, `update subscriptions set chats_used = chats_used + 1, chats_over = chats_over + $2
			where business_id = $1`, bizID, over); err != nil {
			return err
		}
		// four-fifths of the plan gone, with nothing bought on top: a heads-up
		// before the assistant stops
		if m.allowance > 0 && m.packs == 0 && m.used*5 < m.allowance*4 && (m.used+1)*5 >= m.allowance*4 {
			s.usageAlert(ctx, bizID, "ai80", m.startsAt, alert.Alert{Kind: "aiAllowance",
				Title: "80% of your AI chats are used",
				Body: fmt.Sprintf("%d of %d buyer chats used this period. Add a chat pack or upgrade before the assistant stops answering new buyers.",
					m.used+1, m.allowance),
				Path: "/app/billing#topup"})
		}
		return nil
	})
	if err != nil {
		s.log.Error("ai usage not charged", "businessId", bizID, "conversationId", convID, "halves", halves, "err", err)
		return
	}
	if opened && s.events != nil {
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
	rows, err := s.pool.Query(ctx, `select s.business_id, s.starts_at, `+quotaSQL+`, p.per_order_fee,
		(select count(*) from orders o where o.business_id = s.business_id
			and o.created_at >= s.starts_at and o.status <> 'cancelled' and o.replacement_of is null)
		from subscriptions s join plans p on p.id = s.plan_id join businesses b on b.id = s.business_id
		where b.status = 'active' and s.status in ('trial','active','cancelled') and `+quotaSQL+` > 0 and `+LiveSQL)
	if err != nil {
		return 0, err
	}
	type due struct {
		bizID           string
		startsAt        time.Time
		quota, fee, use int
	}
	var list []due
	for rows.Next() {
		var d due
		if rows.Scan(&d.bizID, &d.startsAt, &d.quota, &d.fee, &d.use) == nil && d.use*5 >= d.quota*4 {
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
			extra = " Orders above the quota cost " + notify.Rupees(d.fee) + each + ", added to your next renewal."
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
// running: a lapsed store renews first. Offer messages also need a paid plan
// with offers in it and the seller's own WhatsApp number to send them from.
func (s *Service) TopupCheckout(ctx context.Context, bizID, packID string) (map[string]any, error) {
	onSale := s.Packs()
	i := slices.IndexFunc(onSale, func(p Pack) bool { return p.ID == packID })
	if i < 0 {
		return nil, errors.New("pick a pack from the list")
	}
	pack := onSale[i]
	a, err := s.access(ctx, bizID)
	if err != nil {
		return nil, s.tryAgain("plan check", err)
	}
	if !a.Active {
		return nil, errors.New("renew your plan first, then add a pack")
	}
	if pack.Kind == credits.Offers {
		var status string
		if err := s.pool.QueryRow(ctx, `select status from subscriptions where business_id=$1`, bizID).Scan(&status); err != nil {
			return nil, s.tryAgain("plan check", err)
		}
		switch {
		case status == "trial":
			return nil, errors.New("offer messages start with a paid plan. Pick one first, then add a pack")
		case !slices.Contains(a.Capabilities, "broadcasts"):
			return nil, errors.New("WhatsApp offer messages come with Growth, Scale and Pro")
		case !slices.Contains(a.Capabilities, "waManaged"):
			return nil, errors.New("offer messages leave from your own WhatsApp number. Add it to your plan first")
		}
	}
	rate := invoice.PlatformGSTRate(ctx, s.pool)
	q := Quote{GSTRate: rate}
	q.add(pack.Label+", one-time", pack.Price, rate)
	q.GST = q.Total - q.Subtotal
	rzpOrderID, err := s.platform.CreateOrder(ctx, q.Total, "topup-"+bizID[:8], map[string]string{
		"businessId": bizID, "pack": pack.ID, "kind": "topup",
	})
	if err != nil {
		return nil, s.tryAgain("razorpay order", err)
	}
	if _, err := s.pool.Exec(ctx, `insert into payments (business_id, kind, razorpay_order_id, amount, notes)
		values ($1, 'topup', $2, $3, $4::jsonb)`, bizID, rzpOrderID, q.Total,
		jsonOf(map[string]any{"pack": pack.Kind, "qty": pack.Qty, "days": pack.Days, "lines": q.Lines})); err != nil {
		return nil, s.tryAgain("payment record", err)
	}
	return map[string]any{"mode": "gateway", "razorpayOrderId": rzpOrderID, "razorpayKeyId": s.platform.KeyID(),
		"amount": q.Total, "currency": "INR", "businessName": "CartHedge", "orderCode": pack.Label,
		"kind": "topup", "quote": q}, nil
}
