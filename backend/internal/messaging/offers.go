package messaging

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"carthedge/internal/notify"
)

// Offers (broadcasts, cart reminders, back-in-stock notes) leave from the
// seller's own WhatsApp number through the partner, as one MARKETING
// template that Meta approves once per WhatsApp account. Each message spends
// one prepaid offer credit (Billing → top-ups): Meta bills CartHedge about
// ₹0.86 + GST for every marketing message, so they cannot ride on the plan.
const (
	offerTemplate = "carthedgeoffer1" // YCloud names: lowercase letters and digits
	offerLang     = "en"
	// Meta refuses templates that start or end on a variable, so the shop's
	// message sits between fixed words
	offerBody = "Hello! {{1}} has something new for you:\n\n{{2}}\n\nThank you for shopping with us."
	// a parameter may not carry newlines or long runs of spaces, and the
	// whole body stays under Meta's 1,024 characters
	maxOfferText = 880
	// how often a template still in review is asked about again
	templateRecheck = 2 * time.Minute
)

var offerExample = []string{"Ritu Kurtis", "New festive kurtis are live, flat 20% off till Sunday. Shop: https://carthedge.in/s/RITU"}

type offerLine struct{ wabaID, phone, template string }

// offerLine is the seller's CartHedge-paid WhatsApp number, if they have one
// their plan still covers.
func (s *Service) offerLine(ctx context.Context, bizID string) (offerLine, error) {
	var l offerLine
	err := s.pool.QueryRow(ctx, `select waba_id, phone, offer_template from channel_connections
		where business_id=$1 and channel='whatsapp' and status='connected' and billing='partner'`, bizID).Scan(&l.wabaID, &l.phone, &l.template)
	if err != nil || l.wabaID == "" || l.phone == "" || !s.can(ctx, bizID, "waManaged") {
		return l, notify.ErrNoOwnWhatsApp
	}
	return l, nil
}

// offerTemplateReady makes sure the seller's offer template exists and is
// approved: submitted on first need, then its review is checked at most every
// templateRecheck. The answer is kept on the connection.
func (s *Service) offerTemplateReady(ctx context.Context, bizID string, l offerLine) error {
	if l.template == "APPROVED" {
		return nil
	}
	if last, ok := s.templateChecked.Load(bizID); ok && time.Since(last.(time.Time)) < templateRecheck {
		return templateErr(l.template)
	}
	s.templateChecked.Store(bizID, time.Now())
	status, found, err := s.client.partnerTemplate(ctx, l.wabaID, offerTemplate, offerLang)
	if err == nil && !found {
		status, err = s.client.createPartnerTemplate(ctx, l.wabaID, offerTemplate, offerLang, offerBody, offerExample)
		if status == "" && err == nil {
			status = "PENDING"
		}
	}
	if err != nil {
		s.log.Error("offer template check failed", "businessId", bizID, "err", err)
		return notify.ErrOfferTemplateWait
	}
	s.pool.Exec(ctx, `update channel_connections set offer_template=$2 where business_id=$1 and channel='whatsapp'`, bizID, status)
	return templateErr(status)
}

// SetOfferAccount records the WhatsApp account a seller just connected and,
// when it is a new one, submits its offer template for review at once, so
// it is approved by the time the first broadcast goes out.
func (s *Service) SetOfferAccount(bizID, wabaID string) {
	ctx := context.Background()
	if wabaID == "" {
		return
	}
	s.pool.Exec(ctx, `update channel_connections set offer_template = case when waba_id = $2 then offer_template else '' end,
		waba_id = $2 where business_id=$1 and channel='whatsapp'`, bizID, wabaID)
	s.templateChecked.Delete(bizID)
	go func() {
		if l, err := s.offerLine(ctx, bizID); err == nil {
			s.offerTemplateReady(ctx, bizID, l)
		}
	}()
}

func templateErr(status string) error {
	switch status {
	case "APPROVED":
		return nil
	case "", "PENDING", "IN_APPEAL":
		return notify.ErrOfferTemplateWait
	}
	return notify.ErrOfferTemplateOff
}

// OfferReady says why this seller cannot send offers now; nil = they can.
func (s *Service) OfferReady(ctx context.Context, bizID string) error {
	l, err := s.offerLine(ctx, bizID)
	if err != nil {
		return err
	}
	if err := s.offerTemplateReady(ctx, bizID, l); err != nil {
		return err
	}
	var credits int
	s.pool.QueryRow(ctx, `select wa_credits from subscriptions where business_id=$1`, bizID).Scan(&credits)
	if credits <= 0 {
		return notify.ErrNoOfferCredits
	}
	return nil
}

// Offer sends one marketing message from the seller's own number. The credit
// is taken first, so parallel sends cannot overspend, and given back when the
// partner refuses the message.
func (s *Service) Offer(ctx context.Context, bizID, phone, text string) error {
	l, err := s.offerLine(ctx, bizID)
	if err != nil {
		return err
	}
	if err := s.offerTemplateReady(ctx, bizID, l); err != nil {
		return err
	}
	ct, err := s.pool.Exec(ctx, `update subscriptions set wa_credits = wa_credits - 1 where business_id=$1 and wa_credits > 0`, bizID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return notify.ErrNoOfferCredits
	}
	var store string
	s.pool.QueryRow(ctx, `select name from businesses where id=$1`, bizID).Scan(&store)
	err = s.client.sendPartnerTemplate(ctx, l.phone, phone, offerTemplate, offerLang, []string{offerParam(store, 60), offerParam(text, maxOfferText)})
	if err != nil {
		s.pool.Exec(context.WithoutCancel(ctx), `update subscriptions set wa_credits = wa_credits + 1 where business_id=$1`, bizID)
		if errors.Is(err, errPartner) {
			s.log.Warn("offer not sent", "businessId", bizID, "err", err)
			return errors.New("WhatsApp did not accept this offer message")
		}
		return err
	}
	return nil
}

// offerParam fits text into one template parameter: line breaks and runs of
// spaces become single spaces, and it is cut to max characters.
func offerParam(text string, max int) string {
	text = strings.Join(strings.FieldsFunc(text, unicode.IsSpace), " ")
	if r := []rune(text); len(r) > max {
		text = string(r[:max-1]) + "…"
	}
	if text == "" {
		return "-"
	}
	return text
}
