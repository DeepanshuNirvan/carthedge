package messaging

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	"carthedge/internal/customer"
	"carthedge/internal/httpx"
	"carthedge/internal/notify"

	"github.com/jackc/pgx/v5"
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
	offerBody = "Hello! A message from {{1}}:\n\n{{2}}\n\nReply STOP to stop these messages."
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
// message is refused, now or in a later report (see OfferReport).
func (s *Service) Offer(ctx context.Context, o notify.Offer) error {
	// the ledger keeps ten-digit Indian mobiles; WhatsApp needs the country
	// code, and without it the same digits are somebody abroad
	mobile, ok := httpx.NormalizePhone(o.Phone)
	if !ok {
		return errors.New("Not a mobile number WhatsApp can reach")
	}
	l, err := s.offerLine(ctx, o.BusinessID)
	if err != nil {
		return err
	}
	if err := s.offerTemplateReady(ctx, o.BusinessID, l); err != nil {
		return err
	}
	var store string
	err = s.pool.QueryRow(ctx, `update subscriptions s set wa_credits = wa_credits - 1 from businesses b
		where b.id = s.business_id and s.business_id=$1 and s.wa_credits > 0 returning b.name`, o.BusinessID).Scan(&store)
	if errors.Is(err, pgx.ErrNoRows) {
		return notify.ErrNoOfferCredits
	}
	if err != nil {
		return err
	}
	params := []string{offerParam(store, 60), offerParam(o.Text, notify.MaxOfferText)}
	var wamid string
	for wait := time.Second; ; wait *= 2 {
		wamid, err = s.client.sendPartnerTemplate(ctx, l.phone, "91"+mobile, offerTemplate, offerLang, params)
		// asked to slow down: the message did not go, so it is safe to repeat
		if r := (*refusal)(nil); !errors.As(err, &r) || (r.http != http.StatusTooManyRequests && r.code != "130429") || wait > 8*time.Second {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
	ctx = context.WithoutCancel(ctx)
	if err != nil {
		s.refundOffer(ctx, o.BusinessID)
		s.log.Warn("offer not sent", "businessId", o.BusinessID, "err", err)
		return s.offerRefused(ctx, o.BusinessID, o.Phone, err)
	}
	// one statement: a report can arrive the moment the row exists
	_, err = s.pool.Exec(ctx, `with m as (insert into offer_messages (wamid, business_id, phone, broadcast_id, customer_id)
			values ($1,$2,$3,nullif($4,'')::uuid,nullif($5,'')::uuid) on conflict do nothing)
		update broadcast_recipients set status='sent' where broadcast_id=nullif($4,'')::uuid and customer_id=nullif($5,'')::uuid`,
		wamid, o.BusinessID, o.Phone, o.BroadcastID, o.CustomerID)
	if err != nil {
		s.log.Error("sent offer not recorded", "businessId", o.BusinessID, "wamid", wamid, "err", err)
	}
	return nil // it is on its way, recorded or not: never report it as failed
}

func (s *Service) refundOffer(ctx context.Context, bizID string) {
	if _, err := s.pool.Exec(ctx, `update subscriptions set wa_credits = wa_credits + 1 where business_id=$1`, bizID); err != nil {
		s.log.Error("offer credit not given back", "businessId", bizID, "err", err)
	}
}

// offerRefused turns a refusal into the seller's words, and acts on the ones
// that say something lasting: a buyer who stopped offers inside WhatsApp, a
// template Meta paused, a partner balance that ran out.
func (s *Service) offerRefused(ctx context.Context, bizID, phone string, err error) error {
	r := (*refusal)(nil)
	if !errors.As(err, &r) {
		return errors.New("WhatsApp could not be reached for this message")
	}
	switch r.code {
	case "131050":
		if p, ok := httpx.NormalizePhone(phone); ok {
			customer.RecordConsent(ctx, s.pool, customer.Consent{BusinessID: bizID, Phone: p, OptIn: false,
				Source: customer.SourceWhatsApp, Wording: "Turned off offers from this business in WhatsApp"})
		}
		return errors.New("Buyer turned off offers from you in WhatsApp")
	case "131049", "130472":
		return errors.New("WhatsApp held it back: this buyer already gets many offers")
	case "131026", "131021":
		return errors.New("Not on WhatsApp, or cannot receive messages")
	case "131047":
		return errors.New("WhatsApp blocked it: the buyer has not messaged you recently")
	case "131048", "80007", "131064":
		return notify.ErrOfferLimit
	case "132001", "132015", "132016", "132007":
		// the approval we remember is out of date: ask Meta again next time
		s.pool.Exec(ctx, `update channel_connections set offer_template='' where business_id=$1 and channel='whatsapp'`, bizID)
		return notify.ErrOfferTemplateOff
	}
	if r.http == http.StatusPaymentRequired || r.http == http.StatusUnauthorized || r.http == http.StatusForbidden ||
		strings.Contains(strings.ToLower(r.code+r.msg), "balance") || r.code == "131042" {
		if last, ok := swapTime(&s.offersPaused); !ok || time.Since(last) > time.Hour {
			s.alertAdmin("WhatsApp offers are failing: check the YCloud balance", "Sellers' messages are being refused: "+r.Error())
		}
		return notify.ErrOfferPaused
	}
	if r.code != "" {
		return errors.New("WhatsApp did not accept it (code " + clipReason(r.code) + ")")
	}
	return errors.New("WhatsApp did not accept it")
}

func clipReason(code string) string {
	if r := []rune(code); len(r) > 40 {
		return string(r[:40])
	}
	return code
}

// OfferReport books what became of an accepted offer. WhatsApp can turn a
// message down minutes after taking it: the credit goes back, once, and the
// drop it belonged to shows why.
func (s *Service) offerReport(ctx context.Context, rep partnerReport) {
	if rep.Status != "failed" && rep.Status != "delivered" && rep.Status != "read" {
		return
	}
	var bizID, phone string
	var broadcastID, customerID *string
	for try := 0; ; try++ {
		err := s.pool.QueryRow(ctx, `delete from offer_messages where wamid=$1
			returning business_id, phone, broadcast_id::text, customer_id::text`, rep.Wamid).Scan(&bizID, &phone, &broadcastID, &customerID)
		if err == nil {
			break
		}
		// not an offer, already booked, or a report that beat our own record of
		// the send: only a failure is worth a short second look
		if !errors.Is(err, pgx.ErrNoRows) || rep.Status != "failed" || try == 3 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
	status, reason := "delivered", ""
	if rep.Status == "failed" {
		s.refundOffer(ctx, bizID)
		status, reason = "failed", s.offerRefused(ctx, bizID, phone, &refusal{code: rep.Code, msg: rep.Message}).Error()
	}
	if broadcastID != nil && customerID != nil {
		s.pool.Exec(ctx, `update broadcast_recipients set status=$3, reason=$4 where broadcast_id=$1 and customer_id=$2`,
			*broadcastID, *customerID, status, reason)
	}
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

// swapTime stamps now and returns the stamp before it.
func swapTime(m *sync.Map) (time.Time, bool) {
	prev, ok := m.Swap("at", time.Now())
	if !ok {
		return time.Time{}, false
	}
	return prev.(time.Time), true
}
