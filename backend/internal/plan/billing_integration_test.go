//go:build integration

package plan

// Billing arithmetic against a real Postgres and Redis: quotes with GST,
// the overage window, period starts, packs, the chat meter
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
	"carthedge/internal/credits"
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
	cfg := &config.Config{Env: "development", OffersEnabled: true}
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
	addPack := func(biz, kind string, qty int, ends any) {
		pool.Exec(ctx, `insert into credit_lots (business_id, kind, qty, left_qty, expires_at) values ($1,$2,$3,$3,$4)`, biz, kind, qty, ends)
	}
	newChat := func(biz string) (id string) {
		pool.QueryRow(ctx, `insert into conversations (business_id, channel, contact_id) values ($1,'instagram',$2) returning id`, biz, secure.Token(8)).Scan(&id)
		return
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
		if q.GSTRate != 0 || q.Total != 149900+WhatsAppAddon || q.GST != 0 || len(q.Lines) != 2 {
			t.Fatalf("unregistered quote: %+v", q)
		}
		setGST("08AAAAA0000A1Z2")
		q, _ = svc.Quote(ctx, biz, "growth", true)
		if q.GSTRate != 18 || q.Total != 176882+82482 || q.GST != q.Total-q.Subtotal {
			t.Fatalf("registered quote: %+v", q)
		}
		// Scale and Pro carry the number: no add-on line even when asked for
		q, _ = svc.Quote(ctx, biz, "pro", true)
		if !q.WhatsAppIncluded || q.WhatsApp != 0 || len(q.Lines) != 1 {
			t.Fatalf("pro quote: %+v", q)
		}
		q, _ = svc.Quote(ctx, biz, "scale", true)
		if !q.WhatsAppIncluded || q.WhatsApp != 0 || q.Total != 353882 {
			t.Fatalf("scale quote: %+v", q)
		}
	})

	t.Run("overage counts this period only, never cancelled orders or replacements, and is a flat fee", func(t *testing.T) {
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
		if o.Orders != 12 || o.Fee != 12*200 {
			t.Fatalf("12 over: %+v", o)
		}
		addOrders(t, biz, 400, startsAt.Add(3*time.Hour), "new")
		if o, _ = svc.Overage(ctx, biz); o.Orders != 412 || o.Fee != 412*200 {
			t.Fatalf("412 over: %+v", o)
		}
		// a plan sold with more orders keeps them until its next payment
		pool.Exec(ctx, `update subscriptions set order_quota = 600 where business_id=$1`, biz)
		if o, _ = svc.Overage(ctx, biz); o.Orders != 0 {
			t.Fatalf("own quota ignored: %+v", o)
		}
		pay := paidPayment(t, biz, "subscription", 100, map[string]any{"planCode": "starter"})
		inTx(t, func(tx pgx.Tx) error { return payment.ActivateSubscription(ctx, tx, biz, "starter", pay) })
		if sub, _ := svc.Current(ctx, biz); sub.OrderQuota != 150 {
			t.Fatalf("own quota outlived the renewal: %d", sub.OrderQuota)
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

	t.Run("renewal resets chats, keeps bought ones, switches the add-on as paid", func(t *testing.T) {
		biz := newSeller(t, "growth", "active")
		pool.Exec(ctx, `update subscriptions set chats_used=80, chats_over=5, ai_chats=40, wa_addon=false where business_id=$1`, biz)
		addPack(biz, credits.Chats, 30, nil)
		pay := paidPayment(t, biz, "subscription", 100, map[string]any{"planCode": "growth", "whatsapp": true})
		inTx(t, func(tx pgx.Tx) error { return payment.ActivateSubscription(ctx, tx, biz, "growth", pay) })
		var over int
		var addon bool
		pool.QueryRow(ctx, `select chats_over, wa_addon from subscriptions where business_id=$1`, biz).Scan(&over, &addon)
		// Growth's 300 and the add-on's 50
		if sub, _ := svc.Current(ctx, biz); sub.AIChatsUsed != 0 || over != 0 || sub.AIChatsExtra != 30 || !addon || sub.AIChats != 350 {
			t.Fatalf("over %d addon %v: %+v", over, addon, sub)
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
			{"adding the number is dearer too", "starter", "active", "starter", true, 160},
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
			chats_used = 120, chats_over = 4 where business_id=$1`, biz)
		addPack(biz, credits.Chats, 5, nil)
		var startsAt time.Time
		pool.QueryRow(ctx, `select starts_at from subscriptions where business_id=$1`, biz).Scan(&startsAt)
		addOrders(t, biz, 160, startsAt.Add(time.Hour), "new")               // 10 over in the month that ended
		addOrders(t, biz, 7, startsAt.Add(30*24*time.Hour+time.Hour), "new") // the new month
		before, _ := svc.Overage(ctx, biz)
		if n, err := svc.RollPeriods(ctx); err != nil || n < 1 {
			t.Fatalf("rolled %d: %v", n, err)
		}
		sub, _ := svc.Current(ctx, biz)
		if sub.OrdersUsed != 7 || sub.AIChatsUsed != 0 || sub.AIStopped || sub.AIChatsExtra != 5 || sub.ResetsAt != sub.EndsAt {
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
		pool.Exec(ctx, `update subscriptions set starts_at = now() - interval '31 days', ends_at = now() + interval '1 day', chats_used = 45 where business_id=$1`, plain)
		svc.RollPeriods(ctx)
		if s3, _ := svc.Current(ctx, plain); s3.AIChatsUsed != 45 {
			t.Fatalf("a 32-day period was split: %+v", s3)
		}
	})

	t.Run("cancelling a trial keeps the trial's caps", func(t *testing.T) {
		biz := newSeller(t, "scale", "trial")
		pool.Exec(ctx, `update subscriptions set order_quota = 50, ai_chats = 40 where business_id=$1`, biz)
		if err := svc.Cancel(ctx, biz); err != nil {
			t.Fatal(err)
		}
		if sub, _ := svc.Current(ctx, biz); sub.AIChats != 40 || sub.OrderQuota != 50 {
			t.Fatalf("after cancelling a trial: %+v", sub)
		}
	})

	t.Run("packs add once, with their end date, and their invoice matches", func(t *testing.T) {
		biz := newSeller(t, "growth", "active")
		buy := func(notes map[string]any) error {
			pay := paidPayment(t, biz, "topup", 35282, notes)
			return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return payment.ApplyTopup(ctx, tx, biz, pay) })
		}
		for _, n := range []map[string]any{
			{"pack": "chats", "qty": 50, "days": 365, "lines": []map[string]any{{"description": "50 buyer chats, one-time", "gross": 35282}}},
			{"pack": "offers", "qty": 500, "days": 90},
			// paid on a page opened before chats were counted: 500 replies are 63 chats
			{"pack": "ai", "qty": 500},
		} {
			if err := buy(n); err != nil {
				t.Fatal(n, err)
			}
		}
		sub, _ := svc.Current(ctx, biz)
		if sub.AIChatsExtra != 113 || sub.WACredits != 500 {
			t.Fatalf("chats %d messages %d", sub.AIChatsExtra, sub.WACredits)
		}
		var days []int
		pool.QueryRow(ctx, `select array_agg(coalesce(round(extract(epoch from expires_at - now()) / 86400), 0)::int order by qty) from credit_lots where business_id=$1`, biz).Scan(&days)
		if len(days) != 3 || days[0] != 365 || days[1] != 0 || days[2] != 90 {
			t.Fatalf("pack days %v", days)
		}
		var invoices int
		pool.QueryRow(ctx, `select count(*) from platform_invoices where business_id=$1`, biz).Scan(&invoices)
		if invoices != 3 {
			t.Fatalf("%d invoices", invoices)
		}
		// junk notes are refused, nothing added
		if buy(map[string]any{"pack": "gold", "qty": 5}) == nil || buy(map[string]any{"pack": "chats", "qty": -500}) == nil {
			t.Fatal("junk pack applied")
		}
		// an ended pack is worth nothing, and the one that ends first goes first
		pool.Exec(ctx, `update credit_lots set expires_at = now() - interval '1 minute' where business_id=$1 and qty=50`, biz)
		if n, _ := credits.Left(ctx, pool, biz, credits.Chats); n != 63 {
			t.Fatalf("%d chats left after a pack ended", n)
		}
		addPack(biz, credits.Chats, 1, time.Now().Add(time.Hour))
		if lot, _ := credits.Take(ctx, pool, biz, credits.Chats); lot == "" {
			t.Fatal("nothing taken")
		}
		if n, _ := credits.Left(ctx, pool, biz, credits.Chats); n != 63 {
			t.Fatal("the pack that ends first was not spent first")
		}
	})

	t.Run("a chat is 12 replies in 3 days; only opening one is charged", func(t *testing.T) {
		biz := newSeller(t, "starter", "active")
		used := func() int { sub, _ := svc.Current(ctx, biz); return sub.AIChatsUsed }
		chat := newChat(biz)
		for i := range 12 {
			if svc.ChargeAI(ctx, biz, chat, 2); used() != 1 {
				t.Fatalf("reply %d: %d chats", i+1, used())
			}
		}
		if svc.ChargeAI(ctx, biz, chat, 2); used() != 2 {
			t.Fatalf("the 13th reply opens a second chat: %d", used())
		}
		pool.Exec(ctx, `update conversations set ai_chat_at = now() - interval '73 hours' where id=$1`, chat)
		if svc.ChargeAI(ctx, biz, chat, 2); used() != 3 {
			t.Fatalf("back after 3 days is a new chat: %d", used())
		}
		// drafts count half: 24 reads are one chat
		reads := newChat(biz)
		for range 24 {
			svc.ChargeAI(ctx, biz, reads, 1)
		}
		if used() != 4 {
			t.Fatalf("24 drafts: %d", used())
		}
		// desk tools and practice share one chat of their own
		for range 12 {
			svc.ChargeAI(ctx, biz, "", 2)
		}
		if used() != 5 {
			t.Fatalf("12 desk answers: %d", used())
		}
		if svc.ChargeAI(ctx, biz, "", 1); used() != 6 {
			t.Fatalf("13th desk answer: %d", used())
		}
	})

	t.Run("chat meter: plan first, then packs, then a bounded draft grace; exact under parallel load", func(t *testing.T) {
		biz := newSeller(t, "starter", "active") // 100 chats
		addPack(biz, credits.Chats, 4, nil)
		addPack(biz, credits.Chats, 6, time.Now().Add(time.Hour))
		first := newChat(biz)
		var wg sync.WaitGroup
		open := func(n int) {
			for i := range n {
				id := first
				if i > 0 {
					id = newChat(biz)
				}
				wg.Add(1)
				go func() { defer wg.Done(); svc.ChargeAI(ctx, biz, id, 2) }()
			}
			wg.Wait()
		}
		fresh := newChat(biz)
		open(95)
		sub, _ := svc.Current(ctx, biz)
		if sub.AIChatsUsed != 95 || sub.AIChatsExtra != 10 || sub.AIStopped || !svc.AIReply(ctx, biz, fresh) {
			t.Fatalf("after 95: %+v", sub)
		}
		first = newChat(biz)
		open(15) // 5 more from the plan, then the 10 bought, across two packs
		sub, _ = svc.Current(ctx, biz)
		if sub.AIChatsUsed != 110 || sub.AIChatsExtra != 0 || !sub.AIStopped || sub.AIDraftsStopped || svc.AIReply(ctx, biz, fresh) {
			t.Fatalf("spent: %+v", sub)
		}
		// a buyer mid-chat still gets their answers: that chat is paid for
		if !svc.AIReply(ctx, biz, first) {
			t.Fatal("an open chat was cut off")
		}
		// drafts go on for 20% of the plan (20 chats), then stop too
		if !svc.AIDraft(ctx, biz, fresh) || !svc.AIDraft(ctx, biz, "") {
			t.Fatal("drafts stopped with the replies")
		}
		first = newChat(biz)
		open(20)
		if svc.AIDraft(ctx, biz, fresh) || svc.AIDraft(ctx, biz, "") {
			t.Fatal("draft grace is unbounded")
		}
		var over int
		pool.QueryRow(ctx, `select chats_over from subscriptions where business_id=$1`, biz).Scan(&over)
		if over != 20 {
			t.Fatalf("over %d", over)
		}
		// buying chats turns everything back on
		addPack(biz, credits.Chats, 50, nil)
		if !svc.AIReply(ctx, biz, fresh) || !svc.AIDraft(ctx, biz, fresh) {
			t.Fatal("a pack did not turn the assistant back on")
		}
		svc.ChargeAI(ctx, biz, fresh, 2)
		pool.QueryRow(ctx, `select chats_over from subscriptions where business_id=$1`, biz).Scan(&over)
		if sub, _ = svc.Current(ctx, biz); over != 20 || sub.AIChatsExtra != 49 {
			t.Fatalf("after the pack: over %d, %+v", over, sub)
		}
	})

	t.Run("trial keeps to its own caps and cannot buy offer messages", func(t *testing.T) {
		biz := newSeller(t, "scale", "trial")
		pool.Exec(ctx, `update subscriptions set order_quota = 50, ai_chats = 40, chats_used = 40 where business_id=$1`, biz)
		sub, _ := svc.Current(ctx, biz)
		if sub.AIChats != 40 || sub.OrderQuota != 50 || !sub.WhatsAppIncluded || svc.AIReply(ctx, biz, newChat(biz)) {
			t.Fatalf("trial: %+v", sub)
		}
		if _, err := svc.TopupCheckout(ctx, biz, "offers500"); err == nil || !strings.Contains(err.Error(), "paid plan") {
			t.Fatalf("trial bought offer messages: %v", err)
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
		if _, err := svc.TopupCheckout(ctx, biz, "offers500"); err == nil || !strings.Contains(err.Error(), "Growth") {
			t.Fatalf("starter bought offer messages: %v", err)
		}
		grown := newSeller(t, "growth", "active")
		if _, err := svc.TopupCheckout(ctx, grown, "offers500"); err == nil || !strings.Contains(err.Error(), "own WhatsApp number") {
			t.Fatalf("growth without a number bought offer messages: %v", err)
		}
		if _, err := svc.TopupCheckout(ctx, biz, "nope"); err == nil {
			t.Fatal("unknown pack sold")
		}
		pool.Exec(ctx, `update subscriptions set status='expired', ends_at=now() - interval '1 day' where business_id=$1`, biz)
		svc.invalidate(ctx, biz)
		if _, err := svc.TopupCheckout(ctx, biz, "chats50"); err == nil || !strings.Contains(err.Error(), "renew") {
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
