package plan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"carthedge/internal/gst"
	"carthedge/internal/httpx"
	"carthedge/internal/invoice"
	"carthedge/internal/notify"
	"carthedge/internal/payment"

	"github.com/jackc/pgx/v5"
)

// Autopay renews the plan through a Razorpay subscription (a card or UPI
// AutoPay mandate) instead of a manual checkout every month. Razorpay charges
// on its schedule; each charge arrives as a webhook (or the first one through
// the checkout verify) and extends the plan exactly like a manual payment.

// renewalPrice is what one month of a plan costs this seller before GST:
// the list price, or the negotiated price of a custom plan assigned to them.
func (s *Service) renewalPrice(ctx context.Context, bizID, planCode string) (price int, name string, err error) {
	var planID string
	var isCustom bool
	err = s.pool.QueryRow(ctx, `select id, price_monthly, is_custom, name from plans where code = $1 and active`, planCode).Scan(&planID, &price, &isCustom, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", errors.New("plan not found")
	}
	if err != nil {
		return 0, "", s.tryAgain("plan lookup", err)
	}
	// a negotiated price belongs to the plan it was set on: renewing that plan
	// charges it (what Billing shows). A custom plan is renewable only by the
	// business it was assigned to.
	var customPrice *int
	var current string
	s.pool.QueryRow(ctx, `select custom_price, plan_id::text from subscriptions where business_id = $1`,
		bizID).Scan(&customPrice, &current)
	if isCustom && current != planID {
		return 0, "", errors.New("custom plans are set up by CartHedge. Request one from this page")
	}
	if current == planID && customPrice != nil {
		price = *customPrice
	}
	return price, name, nil
}

// razorpayPlan finds or makes the Razorpay plan for a price; two instances
// racing both end up on the stored one.
func (s *Service) razorpayPlan(ctx context.Context, planCode, name string, amount int) (string, error) {
	var id string
	if s.pool.QueryRow(ctx, `select razorpay_plan_id from razorpay_plans where plan_code=$1 and amount=$2`, planCode, amount).Scan(&id) == nil {
		return id, nil
	}
	id, err := s.platform.CreatePlan(ctx, "CartHedge "+name, amount)
	if err != nil {
		return "", err
	}
	s.pool.Exec(ctx, `insert into razorpay_plans (plan_code, amount, razorpay_plan_id) values ($1,$2,$3) on conflict do nothing`,
		planCode, amount, id)
	err = s.pool.QueryRow(ctx, `select razorpay_plan_id from razorpay_plans where plan_code=$1 and amount=$2`, planCode, amount).Scan(&id)
	return id, err
}

// StartAutopay creates the mandate. While a paid period is running, the
// first charge waits for it to end; a lapsed plan is charged now.
func (s *Service) StartAutopay(ctx context.Context, bizID, planCode string) (httpx.M, error) {
	if !s.platform.Configured() {
		return nil, errors.New("online payments are not set up yet")
	}
	var status, autopay, oldSub string
	var endsAt time.Time
	var addon bool
	if err := s.pool.QueryRow(ctx, `select status, ends_at, autopay, razorpay_subscription_id, wa_addon from subscriptions where business_id=$1`,
		bizID).Scan(&status, &endsAt, &autopay, &oldSub, &addon); err != nil {
		return nil, errors.New("no subscription found")
	}
	// the mandate renews the plan as the seller has it now, add-on and GST
	// included; overage rides on each charge as a Razorpay add-on
	q, err := s.quote(ctx, bizID, planCode, addon, false)
	if err != nil {
		return nil, err
	}
	if q.Total <= 0 {
		return nil, errors.New("this plan has nothing to charge")
	}
	name := q.PlanName
	if q.WhatsApp > 0 {
		name += " + WhatsApp"
	}
	if autopay == "active" {
		return nil, errors.New("autopay is already on. Turn it off first to switch plans")
	}
	// an abandoned attempt, or one that stopped charging and could start again
	if oldSub != "" && (autopay == "pending" || autopay == "halted") {
		s.platform.CancelSubscription(ctx, oldSub, false)
	}
	rzpPlan, err := s.razorpayPlan(ctx, planCode, name, q.Total)
	if err != nil {
		s.log.Error("razorpay plan create failed", "err", err)
		return nil, errors.New("could not start autopay, try again")
	}
	var startAt int64
	if slices.Contains([]string{"trial", "active", "cancelled"}, status) && endsAt.After(time.Now().Add(10*time.Minute)) {
		startAt = endsAt.Unix()
	}
	subID, err := s.platform.CreateSubscription(ctx, rzpPlan, startAt, map[string]string{"businessId": bizID, "planCode": planCode})
	if err != nil {
		s.log.Error("razorpay subscription create failed", "err", err)
		return nil, errors.New("could not start autopay, try again")
	}
	ct, err := s.pool.Exec(ctx, `update subscriptions set razorpay_subscription_id=$2, autopay='pending', autopay_plan=$3,
		updated_at=now() where business_id=$1 and razorpay_subscription_id=$4`, bizID, subID, planCode, oldSub)
	if err != nil || ct.RowsAffected() == 0 {
		// two tabs at once: a mandate we do not hold could be approved, and
		// would then charge the seller every month for nothing
		s.platform.CancelSubscription(ctx, subID, false)
		if err != nil {
			return nil, s.tryAgain("autopay record", err)
		}
		return nil, errors.New("autopay is already being set up in another window. Finish it there, or try again")
	}
	out := httpx.M{"mode": "subscription", "subscriptionId": subID, "razorpayKeyId": s.platform.KeyID(),
		"amount": q.Total, "planCode": planCode, "quote": q, "businessName": "CartHedge", "orderCode": "Autopay", "kind": "subscription"}
	if startAt > 0 {
		out["firstChargeAt"] = endsAt.UTC().Format(time.RFC3339)
	}
	return out, nil
}

// VerifyAutopay confirms the mandate from the checkout callback. When the
// first month was charged right there, it is booked now instead of waiting
// for the webhook (the payment id keeps the two from double-counting).
func (s *Service) VerifyAutopay(ctx context.Context, bizID, paymentID, subID, signature string) error {
	if !payment.VerifySubscriptionSignature(paymentID, subID, signature, s.cfg.RazorpayKeySecret) {
		return errors.New("payment signature verification failed")
	}
	var planCode string
	if err := s.pool.QueryRow(ctx, `update subscriptions set autopay='active', updated_at=now()
		where business_id=$1 and razorpay_subscription_id=$2 and autopay <> 'cancelled' returning autopay_plan`, bizID, subID).Scan(&planCode); err != nil {
		return errors.New("autopay not found")
	}
	var addon bool
	s.pool.QueryRow(ctx, `select wa_addon from subscriptions where business_id=$1`, bizID).Scan(&addon)
	q, err := s.quote(ctx, bizID, planCode, addon, false)
	if err != nil {
		return err
	}
	if p, err := s.platform.FetchPayment(ctx, paymentID); err == nil && p.Status == "captured" && p.Amount >= q.Total {
		return s.recordCharge(ctx, bizID, planCode, p.ID, p.OrderID, p.Amount)
	}
	s.invalidate(ctx, bizID)
	return nil
}

// recordCharge books one autopay charge and extends the plan, once per
// Razorpay payment however many times it is reported. The charge is the
// mandate's month plus any overage add-on, so its invoice lines are the
// plan as quoted and the rest as overage (with no extra orders, the mandate
// was made at an older, higher price: one plan line). The new period starts
// where the overage add-on stopped counting, so no order is billed twice or never.
func (s *Service) recordCharge(ctx context.Context, bizID, planCode, rzpPaymentID, rzpOrderID string, amount int) error {
	var addon bool
	var periodFrom *time.Time
	s.pool.QueryRow(ctx, `select wa_addon, case when overage_billed_at >= starts_at then overage_billed_at end
		from subscriptions where business_id=$1`, bizID).Scan(&addon, &periodFrom)
	meta := map[string]any{"planCode": planCode, "autopay": true}
	if periodFrom != nil {
		meta["periodFrom"] = *periodFrom
	}
	if q, err := s.quote(ctx, bizID, planCode, addon, false); err == nil && amount >= q.Total {
		lines := q.Lines
		if extra := amount - q.Total; extra > 0 {
			if o, err := s.Overage(ctx, bizID); err == nil && o.Fee == 0 {
				lines = nil
			} else {
				lines = append(lines, invoice.ChargeLine{Description: "Orders above the plan quota", Gross: extra})
			}
		}
		meta["lines"] = lines
	} else if err == nil {
		// a mandate made at an older price: booked as paid, the gap flagged
		s.log.Warn("autopay charge below the current price", "businessId", bizID, "amount", amount, "price", q.Total)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id string
	err = tx.QueryRow(ctx, `insert into payments (business_id, kind, razorpay_order_id, razorpay_payment_id, amount, status, notes)
		values ($1, 'subscription', $2, $3, $4, 'paid', $5::jsonb)
		on conflict (razorpay_payment_id) where razorpay_payment_id <> '' do nothing returning id`,
		bizID, rzpOrderID, rzpPaymentID, amount, jsonOf(meta)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // already booked
	}
	if err != nil {
		return err
	}
	if err := payment.ActivateSubscription(ctx, tx, bizID, planCode, id); err != nil {
		return err
	}
	// a charge reported after the seller turned autopay off is booked, no more
	if _, err := tx.Exec(ctx, `update subscriptions set autopay='active' where business_id=$1 and autopay <> 'cancelled'`, bizID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.invalidate(ctx, bizID)
	return nil
}

// CancelAutopay stops future charges; the period already paid runs out as
// normal. Safe to call when autopay is off.
func (s *Service) CancelAutopay(ctx context.Context, bizID string) error {
	var subID, autopay string
	if err := s.pool.QueryRow(ctx, `select razorpay_subscription_id, autopay from subscriptions where business_id=$1`,
		bizID).Scan(&subID, &autopay); err != nil || subID == "" || (autopay != "active" && autopay != "pending" && autopay != "halted") {
		return nil
	}
	if err := s.platform.CancelSubscription(ctx, subID, false); err != nil {
		s.log.Error("razorpay subscription cancel failed", "businessId", bizID, "err", err)
		return errors.New("could not turn off autopay just now, try again")
	}
	_, err := s.pool.Exec(ctx, `update subscriptions set autopay='cancelled', updated_at=now() where business_id=$1 and razorpay_subscription_id=$2`,
		bizID, subID)
	return err
}

// HandleRazorpayEvent is the platform webhook for subscription.* events.
// The business comes from our own row for that subscription, never from the
// payload's notes.
func (s *Service) HandleRazorpayEvent(ctx context.Context, event string, body []byte) error {
	var e struct {
		Payload struct {
			Subscription struct {
				Entity struct {
					ID string `json:"id"`
				} `json:"entity"`
			} `json:"subscription"`
			Payment struct {
				Entity payment.Payment `json:"entity"`
			} `json:"payment"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(body, &e); err != nil {
		return nil
	}
	subID := e.Payload.Subscription.Entity.ID
	var bizID, planCode, email, owner string
	err := s.pool.QueryRow(ctx, `select s.business_id, s.autopay_plan, b.email, b.owner_name from subscriptions s
		join businesses b on b.id = s.business_id where s.razorpay_subscription_id=$1 and $1 <> ''`, subID).Scan(&bizID, &planCode, &email, &owner)
	if errors.Is(err, pgx.ErrNoRows) {
		if event == "subscription.charged" {
			s.log.Error("charge on a mandate no seller holds: check it in Razorpay", "subscriptionId", subID)
		}
		return nil // not ours, or replaced by a newer mandate
	}
	if err != nil {
		return err
	}
	tell := func(subject, line string) {
		s.notify.Async("autopay", func() error {
			return s.notify.Email(email, subject, fmt.Sprintf("Hi %s,\n\n%s\nBilling: %s/app/billing\n\nCartHedge", owner, line, s.cfg.PublicBaseURL))
		})
	}
	setAutopay := func(state string) error {
		// webhooks arrive late and out of order: a cancelled mandate stays cancelled
		_, err := s.pool.Exec(ctx, `update subscriptions set autopay=$2, updated_at=now() where razorpay_subscription_id=$1 and autopay <> 'cancelled'`, subID, state)
		s.invalidate(ctx, bizID)
		return err
	}
	switch event {
	case "subscription.charged":
		p := e.Payload.Payment.Entity
		if p.ID == "" || p.Amount <= 0 {
			return nil
		}
		return s.recordCharge(ctx, bizID, planCode, p.ID, p.OrderID, p.Amount)
	case "subscription.authenticated", "subscription.activated", "subscription.resumed":
		return setAutopay("active")
	case "subscription.pending":
		tell("Your CartHedge autopay payment failed", "Razorpay could not charge your plan renewal and will retry. Check your card or UPI mandate.")
	case "subscription.halted":
		tell("CartHedge autopay has stopped", "Renewal charges kept failing, so autopay is paused. Renew from Billing to keep your store running.")
		return setAutopay("halted")
	case "subscription.cancelled", "subscription.completed":
		return setAutopay("cancelled")
	}
	return nil
}

// BillOverage adds orders above the plan quota to an autopay mandate's next
// charge, once per period, in its last three days — what a manual renewal
// would have charged anyway. Three, because Razorpay charges by the calendar
// month: in February that is two days before our 30 are over.
func (s *Service) BillOverage(ctx context.Context) (int, error) {
	rows, err := s.pool.Query(ctx, `update subscriptions set overage_billed_at=now()
		where autopay='active' and ends_at between now() and now() + interval '3 days'
		and (overage_billed_at is null or overage_billed_at < starts_at)
		returning business_id, razorpay_subscription_id`)
	if err != nil {
		return 0, err
	}
	type due struct{ bizID, subID string }
	var list []due
	for rows.Next() {
		var d due
		if rows.Scan(&d.bizID, &d.subID) == nil {
			list = append(list, d)
		}
	}
	rows.Close()
	billed := 0
	rate := invoice.PlatformGSTRate(ctx, s.pool)
	for _, d := range list {
		o, err := s.Overage(ctx, d.bizID)
		if err != nil {
			// not counted: the next tick tries again while the window lasts
			s.pool.Exec(ctx, `update subscriptions set overage_billed_at=null where business_id=$1`, d.bizID)
			continue
		}
		// the count stops here; the next period starts from the same instant
		s.pool.Exec(ctx, `update subscriptions set overage_billed_at=$2 where business_id=$1`, d.bizID, o.Until)
		if o.Fee <= 0 {
			continue
		}
		fee := gst.AddTo(o.Fee, rate)
		if err := s.platform.AddAddon(ctx, d.subID, fmt.Sprintf("%d orders above the plan quota", o.Orders), fee); err != nil {
			s.log.Error("overage addon failed", "businessId", d.bizID, "fee", notify.Rupees(fee), "err", err)
			// not billed after all: the next tick tries again while the window lasts
			s.pool.Exec(ctx, `update subscriptions set overage_billed_at=null where business_id=$1`, d.bizID)
			continue
		}
		billed++
	}
	return billed, nil
}
