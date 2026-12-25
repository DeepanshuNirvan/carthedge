//go:build integration

package plan

// Billing arithmetic against a real Postgres and Redis: quotes with GST,
// the overage window and its cap, period starts, top-ups, the AI meter
// under parallel load, and the alerts. Skipped unless TEST_DATABASE_URL and
// TEST_REDIS_URL point at throwaway instances:
//
//	TEST_DATABASE_URL=postgres://… TEST_REDIS_URL=redis://… go test -tags integration ./internal/plan/

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"carthedge/internal/alert"
	"carthedge/internal/cache"
	"carthedge/internal/config"
	"carthedge/internal/database"
	"carthedge/internal/notify"
	"carthedge/internal/payment"
	"carthedge/internal/secure"

	"github.com/jackc/pgx/v5"
)

func TestBilling(t *testing.T) {
	dbURL, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if dbURL == "" || redisURL == "" {
		t.Skip("TEST_DATABASE_URL and TEST_REDIS_URL are not set")
	}
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool, err := database.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := database.Migrate(ctx, pool, log); err != nil {
		t.Fatal(err)
	}
	rdb, err := cache.Connect(ctx, redisURL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Env: "development", TrialAIReplies: 200}
	n := notify.New(cfg, log)
	pusher, _ := alert.NewPusher(strings.Repeat("ab", 32), "mailto:test@example.com")
	alerts := alert.New(pool, n, pusher, log, "http://x.test")
	svc := NewService(pool, rdb, cfg, payment.NewClient("", ""), n, alerts, log)

	// GST off, then on, per test
	setGST := func(gstin string) {
		pool.Exec(ctx, `insert into site_settings (key, value) values ('billing', $1::jsonb)
			on conflict (key) do update set value = excluded.value`, `{"gstin":"`+gstin+`","rate":18,"stateCode":"08"}`)
	}
	defer pool.Exec(ctx, `delete from site_settings where key='billing'`)

	newSeller := func(t *testing.T, plan, status string) string {
		t.Helper()
		code := "bill-" + strings.ToLower(secure.Token(6))
		var biz string
		if err := pool.QueryRow(ctx, `insert into businesses (code, name, owner_name, email, email_normalized, phone, password_hash)
			values ($1,'Billing Test','Owner',$1||'@x.test',$1||'@x.test',$2,'x') returning id`, code, "9"+secure.Digits(9)).Scan(&biz); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `insert into subscriptions (business_id, plan_id, status, starts_at, ends_at)
			values ($1, (select id from plans where code=$2), $3, now() - interval '10 days', now() + interval '20 days')`, biz, plan, status); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pool.Exec(ctx, `delete from businesses where id=$1`, biz) })
		return biz
	}
	// orders inserted straight into the table, at a chosen time and status
	addOrders := func(t *testing.T, biz string, count int, at time.Time, status string) {
		t.Helper()
		var cust string
		if err := pool.QueryRow(ctx, `insert into customers (business_id, name, phone) values ($1,'B',$2) returning id`,
			biz, "98"+secure.Digits(8)).Scan(&cust); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `insert into orders (business_id, order_code, customer_id, items, address, status, subtotal, total, payment_method, source, created_at)
			select $1, 'O'||upper(substr(md5(random()::text), 1, 10)), $2, '[]', '{}', $3, 100, 100, 'cod', 'link', coalesce($4, now())
			from generate_series(1, $5)`, biz, cust, status, atOrNow(at), count); err != nil {
			t.Fatal(err)
		}
	}
	paidPayment := func(t *testing.T, biz, kind string, amount int, notes map[string]any) string {
		t.Helper()
		raw, _ := json.Marshal(notes)
		var id string
		if err := pool.QueryRow(ctx, `insert into payments (business_id, kind, razorpay_order_id, amount, status, notes)
			values ($1,$2,$3,$4,'paid',$5::jsonb) returning id`, biz, kind, "order_"+secure.Token(8), amount, string(raw)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	inTx := func(t *testing.T, fn func(tx pgx.Tx) error) {
		t.Helper()
		if err := pgx.BeginFunc(ctx, pool, fn); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("quote: plan before GST, GST added per line only once registered", func(t *testing.T) {
		biz := newSeller(t, "growth", "active")
		setGST("")
		q, err := svc.Quote(ctx, biz, "growth", true)
		if err != nil {
			t.Fatal(err)
		}
		if q.GSTRate != 0 || q.Total != 139900+WhatsAppAddon || q.GST != 0 || len(q.Lines) != 2 {
			t.Fatalf("unregistered quote: %+v", q)
		}
		setGST("08AAAAA0000A1Z2")
		q, _ = svc.Quote(ctx, biz, "growth", true)
		if q.GSTRate != 18 || q.Total != 165082+70682 || q.GST != q.Total-q.Subtotal {
			t.Fatalf("registered quote: %+v", q)
		}
		// Pro carries the number: no add-on line even when asked for
		q, _ = svc.Quote(ctx, biz, "pro", true)
		if !q.WhatsAppIncluded || q.WhatsApp != 0 || len(q.Lines) != 1 {
			t.Fatalf("pro quote: %+v", q)
		}
	})

	t.Run("overage counts this period only, never cancelled orders or replacements, and is capped", func(t *testing.T) {
		setGST("")
		biz := newSeller(t, "starter", "active")
		var startsAt time.Time
		pool.QueryRow(ctx, `select starts_at from subscriptions where business_id=$1`, biz).Scan(&startsAt)
		addOrders(t, biz, 3, startsAt.Add(-time.Hour), "delivered") // last period: not counted
		addOrders(t, biz, 150, startsAt.Add(time.Hour), "delivered")
		addOrders(t, biz, 5, startsAt.Add(time.Hour), "cancelled")
		o, err := svc.Overage(ctx, biz)
		if err != nil || o.Orders != 0 || o.Fee != 0 {
			t.Fatalf("at quota: %+v %v", o, err)
		}
		addOrders(t, biz, 12, startsAt.Add(2*time.Hour), "rto") // refused parcels still cost their messages
		o, _ = svc.Overage(ctx, biz)
		if o.Orders != 12 || o.Fee != 12*200 || o.Capped || o.Cap != 139900-79900 {
			t.Fatalf("12 over: %+v", o)
		}
		// extra orders never cost more than moving up to Growth
		addOrders(t, biz, 400, startsAt.Add(3*time.Hour), "new")
		o, _ = svc.Overage(ctx, biz)
		if !o.Capped || o.Fee != 139900-79900 || o.Orders != 412 {
			t.Fatalf("capped: %+v", o)
		}
		// Pro has nowhere higher to go: no cap
		pro := newSeller(t, "pro", "active")
		pool.QueryRow(ctx, `select starts_at from subscriptions where business_id=$1`, pro).Scan(&startsAt)
		addOrders(t, pro, 2003, startsAt.Add(time.Minute), "new")
		if o, _ := svc.Overage(ctx, pro); o.Cap != 0 || o.Capped || o.Fee != 3*200 {
			t.Fatalf("pro: %+v", o)
		}
	})

	t.Run("a paid renewal starts the period where its overage stopped: every order counted once", func(t *testing.T) {
		setGST("")
		biz := newSeller(t, "starter", "active")
		var startsAt time.Time
		pool.QueryRow(ctx, `select starts_at from subscriptions where business_id=$1`, biz).Scan(&startsAt)
		addOrders(t, biz, 160, startsAt.Add(time.Hour), "new")
		q, err := svc.Quote(ctx, biz, "growth", false)
		if err != nil || q.OverageOrders != 10 {
			t.Fatalf("quote %+v %v", q, err)
		}
		// orders taken while the seller is on the payment page (database clock,
		// as real orders are stamped)
		addOrders(t, biz, 4, time.Time{}, "new")
		pay := paidPayment(t, biz, "subscription", q.Total, map[string]any{"planCode": "growth", "whatsapp": false,
			"periodFrom": q.PeriodFrom, "lines": q.Lines})
		inTx(t, func(tx pgx.Tx) error { return payment.ActivateSubscription(ctx, tx, biz, "growth", pay) })
		sub, _ := svc.Current(ctx, biz)
		if sub.PlanCode != "growth" || sub.Status != "active" || sub.OrdersUsed != 4 {
			t.Fatalf("after renewal: plan %s status %s used %d (want the 4 placed after the quote)", sub.PlanCode, sub.Status, sub.OrdersUsed)
		}
		var lines, total int
		var invTotal int
		pool.QueryRow(ctx, `select jsonb_array_length(data->'lines'), (data->>'total')::int, total from platform_invoices where payment_id=$1`,
			pay).Scan(&lines, &total, &invTotal)
		if lines != 2 || total != q.Total || invTotal != q.Total {
			t.Fatalf("invoice lines %d total %d/%d, want 2 lines totalling %d", lines, total, invTotal, q.Total)
		}
	})

	t.Run("renewal resets AI use, keeps bought replies, switches the add-on as paid", func(t *testing.T) {
		biz := newSeller(t, "growth", "active")
		pool.Exec(ctx, `update subscriptions set ai_used=800, ai_extra=300, ai_over=50, wa_addon=false where business_id=$1`, biz)
		pay := paidPayment(t, biz, "subscription", 100, map[string]any{"planCode": "growth", "whatsapp": true})
		inTx(t, func(tx pgx.Tx) error { return payment.ActivateSubscription(ctx, tx, biz, "growth", pay) })
		var used, extra, over int
		var addon bool
		pool.QueryRow(ctx, `select ai_used, ai_extra, ai_over, wa_addon from subscriptions where business_id=$1`, biz).Scan(&used, &extra, &over, &addon)
		if used != 0 || over != 0 || extra != 300 || !addon {
			t.Fatalf("used %d extra %d over %d addon %v", used, extra, over, addon)
		}
		a, _ := svc.access(ctx, biz)
		svc.invalidate(ctx, biz)
		a, _ = svc.access(ctx, biz)
		if !a.Active || !strings.Contains(strings.Join(a.Capabilities, ","), "waManaged") {
			t.Fatalf("add-on must unlock the own number: %+v", a)
		}
		// an autopay charge says nothing about the add-on: it stays as it was
		pay = paidPayment(t, biz, "subscription", 100, map[string]any{"planCode": "growth", "autopay": true})
		inTx(t, func(tx pgx.Tx) error { return payment.ActivateSubscription(ctx, tx, biz, "growth", pay) })
		pool.QueryRow(ctx, `select wa_addon from subscriptions where business_id=$1`, biz).Scan(&addon)
		if !addon {
			t.Fatal("autopay charge dropped the add-on")
		}
	})

	t.Run("time left is worth what was paid for it, and the quote says so", func(t *testing.T) {
		for _, c := range []struct {
			name, from, status, to string
			addon                  bool
			want                   int // days carried from 300
		}{
			{"same plan keeps every day", "starter", "active", "starter", false, 300},
			{"a dearer plan takes them at its price", "starter", "active", "pro", false, 53},
			{"adding the number is dearer too", "starter", "active", "starter", true, 171},
			{"a cheaper plan never grows them", "pro", "active", "starter", false, 300},
			{"free trial days carry over whole", "pro", "trial", "starter", false, 300},
			{"a trial already over carries nothing", "pro", "expired", "growth", false, 0},
		} {
			biz := newSeller(t, c.from, c.status)
			left := "300 days"
			if c.status == "expired" {
				left = "-2 days"
			}
			pool.Exec(ctx, `update subscriptions set ends_at = now() + $2::text::interval where business_id=$1`, biz, left)
			q, err := svc.Quote(ctx, biz, c.to, c.addon)
			if err != nil || q.CarryDays != c.want {
				t.Fatalf("%s: quote carries %d days, want %d (%v)", c.name, q.CarryDays, c.want, err)
			}
			pay := paidPayment(t, biz, "subscription", q.Total, map[string]any{"planCode": c.to, "whatsapp": c.addon})
			inTx(t, func(tx pgx.Tx) error { return payment.ActivateSubscription(ctx, tx, biz, c.to, pay) })
			var days float64
			var ends time.Time
			pool.QueryRow(ctx, `select extract(epoch from ends_at - now()) / 86400, ends_at from subscriptions where business_id=$1`, biz).Scan(&days, &ends)
			if days < float64(c.want)+29 || days > float64(c.want)+31 || ends.Sub(q.RunsUntil).Abs() > time.Minute {
				t.Fatalf("%s: runs %.1f days, want %d + 30; quoted %s, got %s", c.name, days, c.want, q.RunsUntil, ends)
			}
		}
	})

	t.Run("a long paid period gets its quota every month, and owes each month's extra orders", func(t *testing.T) {
		setGST("")
		biz := newSeller(t, "starter", "active")
		// bought on day one of the trial: 59 days, 31 of them gone
		pool.Exec(ctx, `update subscriptions set starts_at = now() - interval '31 days', ends_at = now() + interval '28 days',
			ai_used = 500, ai_over = 40, ai_extra = 10 where business_id=$1`, biz)
		var startsAt time.Time
		pool.QueryRow(ctx, `select starts_at from subscriptions where business_id=$1`, biz).Scan(&startsAt)
		addOrders(t, biz, 160, startsAt.Add(time.Hour), "new")               // 10 over in the month that ended
		addOrders(t, biz, 7, startsAt.Add(30*24*time.Hour+time.Hour), "new") // the new month
		before, _ := svc.Overage(ctx, biz)
		if n, err := svc.RollPeriods(ctx); err != nil || n < 1 {
			t.Fatalf("rolled %d: %v", n, err)
		}
		sub, _ := svc.Current(ctx, biz)
		if sub.OrdersUsed != 7 || sub.AIRepliesUsed != 0 || sub.AIStopped || sub.AIExtra != 5 || sub.ResetsAt != sub.EndsAt {
			t.Fatalf("after the month ended: %+v", sub)
		}
		if o, _ := svc.Overage(ctx, biz); before.Orders != 10 || o.Orders != 10 || o.Fee != 2000 {
			t.Fatalf("extra orders of the closed month: before %+v, after %+v", before, o)
		}
		if svc.RollPeriods(ctx); func() bool { s2, _ := svc.Current(ctx, biz); return s2.StartsAt != sub.StartsAt }() {
			t.Fatal("rolled twice")
		}
		// paying clears what was owed
		q, _ := svc.Quote(ctx, biz, "starter", false)
		pay := paidPayment(t, biz, "subscription", q.Total, map[string]any{"planCode": "starter", "periodFrom": q.PeriodFrom})
		inTx(t, func(tx pgx.Tx) error { return payment.ActivateSubscription(ctx, tx, biz, "starter", pay) })
		if o, _ := svc.Overage(ctx, biz); q.Overage != 2000 || o.Orders != 0 || o.Fee != 0 {
			t.Fatalf("quoted %d, still owed after paying: %+v", q.Overage, o)
		}
		// an ordinary month, renewed two days early, is left alone
		plain := newSeller(t, "starter", "active")
		pool.Exec(ctx, `update subscriptions set starts_at = now() - interval '31 days', ends_at = now() + interval '1 day', ai_used = 90 where business_id=$1`, plain)
		svc.RollPeriods(ctx)
		if s3, _ := svc.Current(ctx, plain); s3.AIRepliesUsed != 45 {
			t.Fatalf("a 32-day period was split: %+v", s3)
		}
	})

	t.Run("cancelling a trial keeps the trial's AI cap", func(t *testing.T) {
		biz := newSeller(t, "pro", "trial")
		if err := svc.Cancel(ctx, biz); err != nil {
			t.Fatal(err)
		}
		if sub, _ := svc.Current(ctx, biz); sub.AIReplies != 200 {
			t.Fatalf("allowance %d after cancelling a trial", sub.AIReplies)
		}
	})

	t.Run("top-ups add once, and their invoice matches", func(t *testing.T) {
		biz := newSeller(t, "growth", "active")
		pay := paidPayment(t, biz, "topup", 106082, map[string]any{"pack": "ai", "qty": 500,
			"lines": []map[string]any{{"description": "500 AI replies, one-time", "gross": 106082}}})
		inTx(t, func(tx pgx.Tx) error { return payment.ApplyTopup(ctx, tx, biz, pay) })
		pay2 := paidPayment(t, biz, "topup", 141482, map[string]any{"pack": "wa", "qty": 1000})
		inTx(t, func(tx pgx.Tx) error { return payment.ApplyTopup(ctx, tx, biz, pay2) })
		sub, _ := svc.Current(ctx, biz)
		if sub.AIExtra != 500 || sub.WACredits != 1000 {
			t.Fatalf("extra %d credits %d", sub.AIExtra, sub.WACredits)
		}
		var invoices int
		pool.QueryRow(ctx, `select count(*) from platform_invoices where business_id=$1`, biz).Scan(&invoices)
		if invoices != 2 {
			t.Fatalf("%d invoices", invoices)
		}
		// junk notes are refused, nothing added
		bad := paidPayment(t, biz, "topup", 100, map[string]any{"pack": "gold", "qty": 5})
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return payment.ApplyTopup(ctx, tx, biz, bad) }); err == nil {
			t.Fatal("unknown pack applied")
		}
		bad = paidPayment(t, biz, "topup", 100, map[string]any{"pack": "ai", "qty": -500})
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return payment.ApplyTopup(ctx, tx, biz, bad) }); err == nil {
			t.Fatal("negative top-up applied")
		}
	})

	t.Run("AI meter: plan first, then top-up, then a bounded draft grace; exact under parallel load", func(t *testing.T) {
		biz := newSeller(t, "starter", "active")                                           // 250 replies = 500 halves
		pool.Exec(ctx, `update subscriptions set ai_extra = 20 where business_id=$1`, biz) // 10 bought replies
		var wg sync.WaitGroup
		for i := 0; i < 240; i++ { // 240 answers in parallel = 480 halves
			wg.Add(1)
			go func() { defer wg.Done(); svc.ChargeAI(ctx, biz, 2) }()
		}
		wg.Wait()
		sub, _ := svc.Current(ctx, biz)
		if sub.AIRepliesUsed != 240 || sub.AIExtra != 10 || sub.AIStopped || !svc.AIReply(ctx, biz) {
			t.Fatalf("after 240: used %d extra %d stopped %v", sub.AIRepliesUsed, sub.AIExtra, sub.AIStopped)
		}
		for i := 0; i < 20; i++ { // 10 more from the plan, then the 10 bought
			svc.ChargeAI(ctx, biz, 2)
		}
		sub, _ = svc.Current(ctx, biz)
		if sub.AIRepliesUsed != 260 || sub.AIExtra != 0 || !sub.AIStopped || sub.AIDraftsStopped || svc.AIReply(ctx, biz) {
			t.Fatalf("spent: used %d extra %d stopped %v drafts %v", sub.AIRepliesUsed, sub.AIExtra, sub.AIStopped, sub.AIDraftsStopped)
		}
		// drafts go on for 20% of the plan (100 halves), then stop too
		if !svc.AIDraft(ctx, biz) {
			t.Fatal("drafts stopped with the replies")
		}
		for i := 0; i < 100; i++ {
			svc.ChargeAI(ctx, biz, 1)
		}
		if svc.AIDraft(ctx, biz) {
			t.Fatal("draft grace is unbounded")
		}
		var over int
		pool.QueryRow(ctx, `select ai_over from subscriptions where business_id=$1`, biz).Scan(&over)
		if over != 100 {
			t.Fatalf("over %d", over)
		}
		// buying replies turns everything back on, and is spent before grace grows
		pool.Exec(ctx, `update subscriptions set ai_extra = ai_extra + 1000 where business_id=$1`, biz)
		if !svc.AIReply(ctx, biz) || !svc.AIDraft(ctx, biz) {
			t.Fatal("top-up did not turn the assistant back on")
		}
		svc.ChargeAI(ctx, biz, 2)
		pool.QueryRow(ctx, `select ai_over from subscriptions where business_id=$1`, biz).Scan(&over)
		if sub, _ = svc.Current(ctx, biz); over != 100 || sub.AIExtra != 499 {
			t.Fatalf("after top-up: over %d extra %d", over, sub.AIExtra)
		}
	})

	t.Run("trial is capped at the trial allowance, whatever the trial plan allows", func(t *testing.T) {
		biz := newSeller(t, "pro", "trial")
		sub, _ := svc.Current(ctx, biz)
		if sub.AIReplies != 200 {
			t.Fatalf("trial allowance %d", sub.AIReplies)
		}
		pool.Exec(ctx, `update subscriptions set ai_used = 400 where business_id=$1`, biz)
		if svc.AIReply(ctx, biz) {
			t.Fatal("trial ran past its cap")
		}
	})

	t.Run("checkout refuses while autopay renews, and refuses a WhatsApp add-on nobody could connect", func(t *testing.T) {
		biz := newSeller(t, "starter", "active")
		pool.Exec(ctx, `update subscriptions set autopay='active' where business_id=$1`, biz)
		if _, err := svc.Checkout(ctx, biz, "growth", false); err == nil || !strings.Contains(err.Error(), "autopay") {
			t.Fatalf("autopay on: %v", err)
		}
		pool.Exec(ctx, `update subscriptions set autopay='' where business_id=$1`, biz)
		svc.SetWhatsAppCheck(func(context.Context, string) error { return errFull })
		defer svc.SetWhatsAppCheck(nil)
		if _, err := svc.Checkout(ctx, biz, "growth", true); err == nil || err.Error() != "full" {
			t.Fatalf("slots full: %v", err)
		}
		// the quote says so before the seller reaches the payment
		if q, _ := svc.Quote(ctx, biz, "growth", true); q == nil || q.WhatsAppBlocked != "full" {
			t.Fatalf("quote did not carry the block: %+v", q)
		}
		if q, _ := svc.Quote(ctx, biz, "growth", false); q == nil || q.WhatsAppBlocked != "" {
			t.Fatal("block shown without the add-on")
		}
		// a top-up for a lapsed plan is refused; WhatsApp messages need Growth
		if _, err := svc.TopupCheckout(ctx, biz, "wa"); err == nil {
			t.Fatal("starter bought offer messages")
		}
		if _, err := svc.TopupCheckout(ctx, biz, "nope"); err == nil {
			t.Fatal("unknown pack sold")
		}
		pool.Exec(ctx, `update subscriptions set status='expired', ends_at=now() - interval '1 day' where business_id=$1`, biz)
		svc.invalidate(ctx, biz)
		if _, err := svc.TopupCheckout(ctx, biz, "ai"); err == nil || !strings.Contains(err.Error(), "renew") {
			t.Fatalf("lapsed top-up: %v", err)
		}
	})

	t.Run("quota alerts fire once per period at 80% and 100%", func(t *testing.T) {
		biz := newSeller(t, "starter", "active")
		var startsAt time.Time
		pool.QueryRow(ctx, `select starts_at from subscriptions where business_id=$1`, biz).Scan(&startsAt)
		key := func(kind string) string { return "usageAlert:" + biz + ":" + kind + ":" + itoa(startsAt.Unix()) }
		addOrders(t, biz, 119, startsAt.Add(time.Minute), "new")
		svc.UsageAlerts(ctx)
		if n, _ := rdb.Exists(ctx, key("orders80")).Result(); n != 0 {
			t.Fatal("alerted below 80%")
		}
		addOrders(t, biz, 1, startsAt.Add(time.Minute), "new")
		svc.UsageAlerts(ctx)
		if n, _ := rdb.Exists(ctx, key("orders80")).Result(); n != 1 {
			t.Fatal("no 80% alert")
		}
		addOrders(t, biz, 30, startsAt.Add(time.Minute), "new")
		svc.UsageAlerts(ctx)
		if n, _ := rdb.Exists(ctx, key("orders100")).Result(); n != 1 {
			t.Fatal("no 100% alert")
		}
	})
}

// atOrNow lets a zero time mean the database's now().
func atOrNow(at time.Time) any {
	if at.IsZero() {
		return nil
	}
	return at
}

var errFull = &blockedErr{}

type blockedErr struct{}

func (*blockedErr) Error() string { return "full" }

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
