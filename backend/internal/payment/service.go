package payment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"carthedge/internal/audit"
	"carthedge/internal/config"
	"carthedge/internal/credits"
	"carthedge/internal/httpx"
	"carthedge/internal/invoice"
	"carthedge/internal/middleware"
	"carthedge/internal/order"
	"carthedge/internal/secure"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// Service moves buyer money straight to the seller's own Razorpay account.
// Platform (subscription) payments use the platform keys from env.
type Service struct {
	pool   *pgxpool.Pool
	rdb    *redis.Client
	orders *order.Service
	cipher *secure.Cipher
	cfg    *config.Config
	log    *slog.Logger
	// subscriptionEvents handles Razorpay autopay webhooks (plan package,
	// which imports this one — hence a hook set at boot)
	subscriptionEvents func(ctx context.Context, event string, body []byte) error
}

// SetSubscriptionEvents routes subscription.* webhooks to billing.
func (s *Service) SetSubscriptionEvents(fn func(ctx context.Context, event string, body []byte) error) {
	s.subscriptionEvents = fn
}

func NewService(pool *pgxpool.Pool, rdb *redis.Client, orders *order.Service, cipher *secure.Cipher, cfg *config.Config, log *slog.Logger) *Service {
	return &Service{pool: pool, rdb: rdb, orders: orders, cipher: cipher, cfg: cfg, log: log}
}

// CheckoutInfo tells the buyer's page how to pay. Two rails, both settling into
// the seller's own account: a Razorpay checkout when the seller has a gateway,
// or a plain UPI collect request when all they have is a VPA — which is the
// common case for a small Instagram seller.
type CheckoutInfo struct {
	Mode            string `json:"mode"` // gateway | upi
	RazorpayOrderID string `json:"razorpayOrderId,omitempty"`
	RazorpayKeyID   string `json:"razorpayKeyId,omitempty"`
	Amount          int    `json:"amount"`
	Currency        string `json:"currency"`
	OrderCode       string `json:"orderCode"`
	BusinessName    string `json:"businessName"`
	Kind            string `json:"kind"`
	UpiID           string `json:"upiId,omitempty"`
	// UpiIntent opens GPay/PhonePe/Paytm with the amount and reference filled in;
	// the same string renders as the QR for anyone paying from another device.
	UpiIntent string `json:"upiIntent,omitempty"`
}

// closedStatuses are orders nobody should be charged for any more.
var closedStatuses = map[string]bool{"cancelled": true, "rto": true, "delivered": true}

// UpiIntent builds the standard NPCI deep link every Indian UPI app accepts.
// Amount is in rupees with two decimals — the one place paise are formatted.
func UpiIntent(vpa, payeeName, orderCode string, paise int) string {
	q := url.Values{
		"pa": {vpa},
		"pn": {payeeName},
		"am": {strconv.FormatFloat(float64(paise)/100, 'f', 2, 64)},
		"cu": {"INR"},
		"tn": {"Order " + orderCode},
		"tr": {orderCode},
	}
	// %20, not Encode's "+": iPhone payment apps show the plus sign as it is
	return "upi://pay?" + strings.ReplaceAll(q.Encode(), "+", "%20")
}

// BuyerCheckout starts a payment for either the full amount or the COD token.
func (s *Service) BuyerCheckout(ctx context.Context, orderCode, kind string) (*CheckoutInfo, error) {
	if kind != "order" && kind != "token" {
		return nil, errors.New("kind must be order or token")
	}
	var orderID, bizID, bizName, keyID, secretEnc, upiID, paymentMethod, paymentStatus, status string
	var total, tokenAmount int
	err := s.pool.QueryRow(ctx, `select o.id, o.business_id, b.name, b.razorpay_key_id, b.razorpay_key_secret,
		b.upi_id, o.payment_method, o.payment_status, o.status, o.total, o.token_amount
		from orders o join businesses b on b.id = o.business_id where o.order_code = $1`, orderCode).Scan(
		&orderID, &bizID, &bizName, &keyID, &secretEnc, &upiID, &paymentMethod, &paymentStatus, &status, &total, &tokenAmount)
	if err != nil {
		return nil, errors.New("order not found")
	}
	if paymentStatus == "paid" || paymentStatus == "token_paid" {
		return nil, errors.New("order is already paid")
	}
	// a buyer back on the page after paying (the in-app browser closed before
	// the callback) must find the payment, not be charged a second time
	if n, _ := s.SettlePending(ctx, orderID); n > 0 {
		return nil, errors.New("order is already paid")
	}
	if paymentStatus == "refunded" {
		status = "refunded" // the money went back: nothing to pay again
	}
	if closedStatuses[status] || status == "refunded" {
		return nil, errors.New("this order is " + status + " and can no longer be paid")
	}
	amount := total
	// a COD bill carries the COD fee and is settled at the door; online it
	// takes only its token
	if kind == "order" && paymentMethod == "cod" {
		return nil, errors.New("this is a cash on delivery order. Pay when it arrives")
	}
	if kind == "token" {
		if paymentMethod != "cod" || tokenAmount <= 0 {
			return nil, errors.New("token payment is not applicable to this order")
		}
		amount = tokenAmount
	}

	secret, decErr := s.cipher.Decrypt(secretEnc)
	if decErr != nil || keyID == "" || secret == "" {
		if upiID == "" {
			return nil, errors.New("seller has not enabled online payments")
		}
		return &CheckoutInfo{Mode: "upi", Amount: amount, Currency: "INR", OrderCode: orderCode,
			BusinessName: bizName, Kind: kind, UpiID: upiID,
			UpiIntent: UpiIntent(upiID, bizName, orderCode, amount)}, nil
	}

	client := NewClient(keyID, secret)
	rzpOrderID, err := client.CreateOrder(ctx, amount, orderCode, map[string]string{"orderCode": orderCode, "kind": kind})
	if err != nil {
		s.log.Error("razorpay create failed", "orderCode", orderCode, "err", err)
		return nil, errors.New("could not start payment, try again")
	}
	notes, _ := json.Marshal(map[string]string{"orderCode": orderCode})
	if _, err := s.pool.Exec(ctx, `insert into payments (business_id, order_id, kind, razorpay_order_id, amount, notes)
		values ($1,$2,$3,$4,$5,$6::jsonb)`, bizID, orderID, kind, rzpOrderID, amount, string(notes)); err != nil {
		return nil, err
	}
	return &CheckoutInfo{Mode: "gateway", RazorpayOrderID: rzpOrderID, RazorpayKeyID: keyID, Amount: amount,
		Currency: "INR", OrderCode: orderCode, BusinessName: bizName, Kind: kind}, nil
}

// ClaimUpiPayment records the reference (UTR) a buyer got from their UPI app.
// Nothing is marked paid here — a claim is a buyer assertion, and the seller
// confirms it against their own bank alert from the order card.
func (s *Service) ClaimUpiPayment(ctx context.Context, orderCode, ref string) error {
	ref = strings.ToUpper(strings.TrimSpace(ref))
	if len(ref) < 6 || len(ref) > 40 {
		return errors.New("enter the UPI reference / UTR number from your payment app")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// one bank transfer pays one order: a reference already on another of this
	// seller's orders is a copy, and the seller would see two matching claims.
	// The lock makes two claims sent at the same moment take turns.
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtext('upi:' || $1))`, ref); err != nil {
		return err
	}
	var used bool
	if err := tx.QueryRow(ctx, `select exists(select 1 from orders o join orders me on me.business_id = o.business_id
		where me.order_code = $1 and o.order_code <> $1 and o.payment_ref = $2)`, orderCode, ref).Scan(&used); err != nil {
		return err
	}
	if used {
		return errors.New("this UPI reference is already used on another order. Enter the reference of this payment")
	}
	var orderID, bizID string
	err = tx.QueryRow(ctx, `update orders set payment_ref=$2, payment_status='claimed', updated_at=now()
		where order_code=$1 and payment_status in ('pending','failed','claimed')
		and (payment_method = 'prepaid' or token_amount > 0)
		and status not in ('cancelled','rto','delivered')
		returning id, business_id`, orderCode, ref).Scan(&orderID, &bizID)
	if err != nil {
		return errors.New("order not found, already paid, or no longer open")
	}
	if _, err := tx.Exec(ctx, `insert into order_events (order_id, status, note) values ($1,'payment',$2)`,
		orderID, "UPI payment reported by the buyer, reference "+ref); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	return s.orders.NotifyUpiClaim(ctx, bizID, orderID, ref)
}

// ConfirmUpiPayment is the seller's verdict on a claimed UPI transfer. Only a
// claim can be settled this way — a gateway payment proves itself with a
// signature, and nothing else may be talked into "paid" from the order card.
// was, when given, is the payment status on their screen: a colleague's verdict
// since then is shown to them, not overturned unseen.
func (s *Service) ConfirmUpiPayment(ctx context.Context, bizID, orderID string, approved bool, was string) error {
	var status, method, code, ref string
	var amount int
	var owed bool // an open order with something to pay before delivery
	if err := s.pool.QueryRow(ctx, `select payment_status, payment_method, order_code, payment_ref,
		case when payment_method='cod' then token_amount else total end, status in ('new','confirmed','packed','shipped')
		and (payment_method='prepaid' or token_amount > 0) from orders where id=$1 and business_id=$2`,
		orderID, bizID).Scan(&status, &method, &code, &ref, &amount, &owed); err != nil {
		return errors.New("order not found")
	}
	audit.Target(ctx, orderID, code)
	audit.Note(ctx, "approved", approved)
	audit.Note(ctx, "amount", amount)
	audit.Note(ctx, "reference", ref)
	if status == "paid" || status == "token_paid" {
		if !approved {
			return httpx.Changed("this payment is already confirmed. If the money did not come, record a refund or cancel the order")
		}
		audit.Skip(ctx)
		return nil // already settled, by this route or the gateway
	}
	if was == "claimed" && status == "pending" {
		return order.ErrPaymentMoved
	}
	// money that reached the seller outside CartHedge (cash, a bank transfer,
	// UPI the buyer never reported) is theirs to record too
	if status != "claimed" && !(approved && owed) {
		return errors.New("no reported payment to verify on this order")
	}
	if !approved {
		ct, err := s.pool.Exec(ctx, `update orders set payment_status='pending', payment_ref='', updated_at=now()
			where id=$1 and business_id=$2 and payment_status='claimed'`, orderID, bizID)
		if err != nil {
			return err
		}
		if ct.RowsAffected() == 0 {
			return httpx.Changed("someone in your team just settled this payment. Look at the order again")
		}
		s.pool.Exec(ctx, `insert into order_events (order_id, status, note, actor)
			values ($1,'payment','the seller could not find this UPI payment',$2)`, orderID, middleware.Actor(ctx))
		s.orders.PublishOrder(ctx, bizID, orderID, "orderUpdated")
		return nil
	}
	// a COD order paying by UPI can only ever be paying its confirmation token
	kind := "order"
	if method == "cod" {
		kind = "token"
	}
	return s.orders.MarkPaidByHand(ctx, orderID, kind, status)
}

// VerifyBuyer validates the checkout signature against the seller's secret
// and marks the order paid.
func (s *Service) VerifyBuyer(ctx context.Context, rzpOrderID, rzpPaymentID, signature string) error {
	var paymentID, orderID, kind, status, secretEnc string
	err := s.pool.QueryRow(ctx, `select p.id, p.order_id, p.kind, p.status, b.razorpay_key_secret
		from payments p join businesses b on b.id = p.business_id
		where p.razorpay_order_id = $1 and p.kind in ('order','token')`, rzpOrderID).Scan(
		&paymentID, &orderID, &kind, &status, &secretEnc)
	if err != nil {
		return errors.New("payment not found")
	}
	if status == "paid" {
		return nil
	}
	secret, err := s.cipher.Decrypt(secretEnc)
	if err != nil {
		return errors.New("payment verification unavailable")
	}
	if !VerifySignature(rzpOrderID, rzpPaymentID, signature, secret) {
		s.pool.Exec(ctx, `update payments set status='failed', updated_at=now() where id=$1 and status<>'paid'`, paymentID)
		return errors.New("payment signature verification failed")
	}
	// Flip pending→paid atomically: if a racing webhook already settled it,
	// RowsAffected is 0 and we skip MarkPaid so the buyer is not messaged twice.
	ct, err := s.pool.Exec(ctx, `update payments set status='paid', razorpay_payment_id=$2, updated_at=now()
		where id=$1 and status<>'paid'`, paymentID, rzpPaymentID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return nil
	}
	return s.orders.MarkPaid(ctx, orderID, kind)
}

// SettlePending asks Razorpay about buyer checkouts that never reported back —
// the Instagram or WhatsApp browser closed between paying and the callback —
// and books every captured one exactly as VerifyBuyer would. Buyer money lands
// in the seller's own account, whose webhooks never reach the platform, so
// this is the only safety net for those payments. orderID "" sweeps the
// recent ones, least recently checked first; otherwise only that order's.
// The error reports a payment that could not be checked, so nothing is
// treated as unpaid on a guess.
func (s *Service) SettlePending(ctx context.Context, orderID string) (int, error) {
	rows, err := s.pool.Query(ctx, `select p.id, p.order_id, p.kind, p.razorpay_order_id, p.amount,
		b.razorpay_key_id, b.razorpay_key_secret
		from payments p join businesses b on b.id = p.business_id
		where p.kind in ('order','token') and p.status <> 'paid' and p.razorpay_order_id <> ''
		and p.order_id is not null and b.razorpay_key_id <> ''
		and ($1 = '' and p.created_at between now() - interval '3 days' and now() - interval '2 minutes'
			or p.order_id::text = $1)
		order by p.updated_at limit 100`, orderID)
	if err != nil {
		return 0, err
	}
	type open struct {
		id, orderID, kind, rzpOrderID, keyID, secretEnc string
		amount                                          int
	}
	var list []open
	for rows.Next() {
		var o open
		if rows.Scan(&o.id, &o.orderID, &o.kind, &o.rzpOrderID, &o.amount, &o.keyID, &o.secretEnc) == nil {
			list = append(list, o)
		}
	}
	rows.Close()
	settled := 0
	var unchecked error
	for _, o := range list {
		secret, err := s.cipher.Decrypt(o.secretEnc)
		if err != nil || secret == "" {
			unchecked = errors.New("seller keys unreadable")
			continue
		}
		attempts, err := NewClient(o.keyID, secret).OrderPayments(ctx, o.rzpOrderID)
		if err != nil {
			s.log.Warn("razorpay payment lookup failed", "razorpayOrderId", o.rzpOrderID, "err", err)
			unchecked = err
			continue
		}
		// checked: the next sweep starts with the rows it has not looked at
		s.pool.Exec(ctx, `update payments set updated_at=now() where id=$1 and status<>'paid'`, o.id)
		for _, a := range attempts {
			if a.Status != "captured" || a.Amount < o.amount {
				continue
			}
			ct, err := s.pool.Exec(ctx, `update payments set status='paid', razorpay_payment_id=$2, updated_at=now()
				where id=$1 and status<>'paid'`, o.id, a.ID)
			if err != nil || ct.RowsAffected() == 0 {
				break
			}
			if err := s.orders.MarkPaid(ctx, o.orderID, o.kind); err != nil {
				s.log.Error("settle markPaid failed", "orderId", o.orderID, "err", err)
			}
			settled++
			break
		}
	}
	return settled, unchecked
}

// unpaidAfter is how long an online-payment order may wait for its money
// before it is cancelled and its pieces go back on sale.
const unpaidAfter = 48 * time.Hour

// ExpireUnpaid cancels online-payment orders nobody paid for, so abandoned
// checkouts stop holding stock. Only sellers with a Razorpay gateway: there
// Razorpay is asked first and is the final word. A seller paid by plain UPI
// checks their own bank, so those orders stay for them to decide.
func (s *Service) ExpireUnpaid(ctx context.Context) (int, error) {
	rows, err := s.pool.Query(ctx, `select o.id, o.business_id from orders o join businesses b on b.id = o.business_id
		where o.status='new' and o.payment_method='prepaid' and o.payment_status in ('pending','failed')
		and o.source <> 'manual' and o.replacement_of is null and b.razorpay_key_id <> ''
		and o.created_at < now() - make_interval(secs => $1)
		order by o.created_at limit 50`, unpaidAfter.Seconds())
	if err != nil {
		return 0, err
	}
	type due struct{ id, bizID string }
	var list []due
	for rows.Next() {
		var d due
		if rows.Scan(&d.id, &d.bizID) == nil {
			list = append(list, d)
		}
	}
	rows.Close()
	cancelled := 0
	for _, d := range list {
		// paid after all: booked here instead of cancelled; and when Razorpay
		// could not be asked, nothing is cancelled on a guess
		if n, err := s.SettlePending(ctx, d.id); n > 0 || err != nil {
			continue
		}
		if _, err := s.orders.SetStatus(ctx, d.bizID, d.id, "cancelled", "payment not completed within 48 hours"); err == nil {
			cancelled++
		}
	}
	return cancelled, nil
}

// ConfirmUpi is the seller's authed verdict on a buyer-claimed UPI transfer.
func (s *Service) ConfirmUpi(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Approved bool   `json:"approved"`
		Was      string `json:"was"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	if err := s.ConfirmUpiPayment(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id"), in.Approved, in.Was); err != nil {
		httpx.ErrOrInternal(w, http.StatusBadRequest, err)
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}

// Webhook handles Razorpay events on the platform account and acts as a
// safety net for missed client-side verifications. Idempotent per event id.
func (s *Service) Webhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, "unreadable body")
		return
	}
	if s.cfg.RazorpayWebhookSecret == "" ||
		!VerifyWebhook(body, r.Header.Get("X-Razorpay-Signature"), s.cfg.RazorpayWebhookSecret) {
		httpx.Err(w, http.StatusUnauthorized, "bad signature")
		return
	}
	var event struct {
		Event   string `json:"event"`
		Payload struct {
			Payment struct {
				Entity struct {
					ID      string `json:"id"`
					OrderID string `json:"order_id"`
				} `json:"entity"`
			} `json:"payment"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(body, &event); err != nil {
		httpx.OK(w, httpx.M{"ok": true})
		return
	}
	if strings.HasPrefix(event.Event, "subscription.") && s.subscriptionEvents != nil {
		if err := s.subscriptionEvents(r.Context(), event.Event, body); err != nil {
			s.log.Error("subscription webhook failed", "event", event.Event, "err", err)
			httpx.Err(w, http.StatusInternalServerError, "retry")
			return
		}
		httpx.OK(w, httpx.M{"ok": true})
		return
	}
	if event.Event != "payment.captured" {
		httpx.OK(w, httpx.M{"ok": true})
		return
	}
	ctx := r.Context()
	entity := event.Payload.Payment.Entity
	var paymentID, kind, bizID string
	var orderID *string
	var notes []byte
	if err := s.pool.QueryRow(ctx, `select id, kind, business_id, order_id, notes from payments
		where razorpay_order_id = $1`, entity.OrderID).Scan(&paymentID, &kind, &bizID, &orderID, &notes); err != nil {
		httpx.OK(w, httpx.M{"ok": true}) // not one of ours
		return
	}
	// the pending → paid flip is the idempotency guard: a retry, or a client
	// verify that got here first, finds nothing to flip. Anything that fails
	// before commit answers 500 so Razorpay retries it.
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, "retry")
		return
	}
	defer tx.Rollback(ctx)
	ct, err := tx.Exec(ctx, `update payments set status='paid', razorpay_payment_id=$2, updated_at=now()
		where id=$1 and status<>'paid'`, paymentID, entity.ID)
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, "retry")
		return
	}
	if ct.RowsAffected() == 0 {
		httpx.OK(w, httpx.M{"ok": true})
		return
	}
	switch kind {
	case "subscription":
		var meta struct {
			PlanCode string `json:"planCode"`
		}
		json.Unmarshal(notes, &meta)
		if err := ActivateSubscription(ctx, tx, bizID, meta.PlanCode, paymentID); err != nil {
			s.log.Error("webhook subscription activate failed", "businessId", bizID, "err", err)
			httpx.Err(w, http.StatusInternalServerError, "retry")
			return
		}
	case "topup":
		if err := ApplyTopup(ctx, tx, bizID, paymentID); err != nil {
			s.log.Error("webhook top-up failed", "businessId", bizID, "err", err)
			httpx.Err(w, http.StatusInternalServerError, "retry")
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.Err(w, http.StatusInternalServerError, "retry")
		return
	}
	switch {
	case kind == "subscription" || kind == "topup":
		s.rdb.Del(ctx, "sub:"+bizID)
	case orderID != nil:
		if err := s.orders.MarkPaid(ctx, *orderID, kind); err != nil {
			s.log.Error("webhook markPaid failed", "orderId", *orderID, "err", err)
		}
	}
	httpx.OK(w, httpx.M{"ok": true})
}

// WhatsAppAddon is the seller's own WhatsApp number on Starter and Growth, a
// month: CartHedge pays Meta (through YCloud) for its replies and updates. It
// brings plan.WhatsAppAddonChats more chats. Scale and Pro include the number
// (capability waManaged). Paise, before GST.
const WhatsAppAddon = 69900

// CarrySQL is the time left that a payment adds its 30 days to, over the
// subscription s, its plan o and the plan n being paid for ($3 is the WhatsApp
// add-on, null keeps it as it is). Free trial days carry over whole. Paid days
// are worth what was paid for them: a dearer plan takes them at its own price,
// or months of Starter and one Pro payment would be months of Pro. They never
// grow, so a cheaper plan keeps the day count.
var CarrySQL = fmt.Sprintf(`greatest(s.ends_at - now(), interval '0') * case when s.status = 'trial' then 1 else least(1,
	(coalesce(s.custom_price, o.price_monthly)
		+ case when s.wa_addon and not o.capabilities ? 'waManaged' then %[1]d else 0 end)::float8
	/ nullif(case when o.id = n.id then coalesce(s.custom_price, n.price_monthly) else n.price_monthly end
		+ case when coalesce($3::boolean, s.wa_addon) and not n.capabilities ? 'waManaged' then %[1]d else 0 end, 0)) end`, WhatsAppAddon)

// ActivateSubscription switches the plan, starts a fresh usage period and
// adds 30 days to the time still left (see CarrySQL). A negotiated price only
// survives renewing the same plan.
//
// The period starts where the payment's overage count stopped (notes
// "periodFrom"), so every order lands in exactly one period: counted in the
// overage just paid, or in the new period, never both and never neither. AI
// use starts again at zero; bought packs carry over. A trial's caps and an older
// plan's allowance (order_quota, ai_chats) end here. The WhatsApp add-on
// follows the payment ("whatsapp") when it says, and stays as it was when not.
//
// Shared by the client verify, the webhook and autopay charges, inside the
// transaction that flips the payment to paid; it also issues CartHedge's GST
// invoice for that payment.
func ActivateSubscription(ctx context.Context, tx pgx.Tx, bizID, planCode, paymentID string) error {
	var raw []byte
	if err := tx.QueryRow(ctx, `select notes from payments where id=$1`, paymentID).Scan(&raw); err != nil {
		return err
	}
	var notes struct {
		PeriodFrom *time.Time `json:"periodFrom"`
		WhatsApp   *bool      `json:"whatsapp"`
	}
	json.Unmarshal(raw, &notes)
	ct, err := tx.Exec(ctx, `update subscriptions s set
		plan_id = n.id,
		custom_price = case when o.id = n.id then s.custom_price end,
		status = 'active',
		starts_at = greatest(s.starts_at, least(now(), coalesce($4, now()))),
		ends_at = now() + `+CarrySQL+` + interval '30 days',
		chats_used = 0, chats_over = 0, order_quota = null, ai_chats = null, past_over_orders = 0, past_over_fee = 0,
		wa_addon = coalesce($3, s.wa_addon),
		updated_at = now()
		from plans o, plans n
		where s.business_id = $1 and o.id = s.plan_id and n.code = $2`, bizID, planCode, notes.WhatsApp, notes.PeriodFrom)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return errors.New("subscription not found")
	}
	return invoice.IssuePlatformInvoice(ctx, tx, paymentID)
}

// ApplyTopup books the pack a paid top-up bought (notes "pack": chats | offers,
// "qty", "days" it lasts) and invoices it, inside the transaction that flips
// the payment to paid.
func ApplyTopup(ctx context.Context, tx pgx.Tx, bizID, paymentID string) error {
	var raw []byte
	if err := tx.QueryRow(ctx, `select notes from payments where id=$1 and kind='topup'`, paymentID).Scan(&raw); err != nil {
		return err
	}
	var notes struct {
		Pack string `json:"pack"`
		Qty  int    `json:"qty"`
		Days int    `json:"days"`
	}
	json.Unmarshal(raw, &notes)
	if notes.Qty <= 0 {
		return errors.New("top-up has nothing to add")
	}
	switch notes.Pack {
	case credits.Chats, credits.Offers:
	case "ai": // started before chats were counted: 8 AI replies are one chat, and never end
		notes.Pack, notes.Qty = credits.Chats, (notes.Qty+7)/8
	case "wa":
		notes.Pack = credits.Offers
	default:
		return errors.New("unknown top-up")
	}
	if err := credits.Add(ctx, tx, bizID, notes.Pack, notes.Qty, notes.Days, paymentID); err != nil {
		return err
	}
	return invoice.IssuePlatformInvoice(ctx, tx, paymentID)
}
