//go:build integration

package broadcast

// One drop, every way it can go: a buyer refused, one who stopped offers
// meanwhile, the seller's messages running out half way, and a restart that
// must finish the rest without messaging anyone twice. Throwaway instances only:
//
//	TEST_DATABASE_URL=postgres://… go test -tags integration ./internal/broadcast/

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"

	"carthedge/internal/config"
	"carthedge/internal/customer"
	"carthedge/internal/database"
	"carthedge/internal/notify"
	"carthedge/internal/secure"
)

func TestDispatch(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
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
	n := notify.New(&config.Config{}, log)
	var mu sync.Mutex
	got := map[string]int{}
	left := 1000
	n.SetOffers(func(_ context.Context, o notify.Offer) error {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasSuffix(o.Phone, "01") {
			return errors.New("Not on WhatsApp, or cannot receive messages")
		}
		if left == 0 {
			return notify.ErrNoOfferCredits
		}
		if !strings.Contains(o.Text, "/unsubscribe/") {
			t.Error("a message left without its stop link")
		}
		left--
		got[o.Phone]++
		return nil
	}, nil)
	s := NewService(pool, n, customer.NewService(pool, "secret"), nil, log, "https://x.test")

	run := strings.ToLower(secure.Token(6))
	var biz string
	if err := pool.QueryRow(ctx, `insert into businesses (code, name, owner_name, email, email_normalized, phone, password_hash)
		values ($1,'Ritu Kurtis','Owner',$1||'@x.test',$1||'@x.test',$2,'x') returning id`, "bc-"+run, "9"+secure.Digits(9)).Scan(&biz); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `delete from businesses where id=$1`, biz)
	pool.Exec(ctx, `insert into customers (business_id, name, phone, marketing_opt_in) select $1,'B','98000000'||lpad(g::text,2,'0'), g <= 20
		from generate_series(1,25) g`, biz)
	drop := func(prepare string) Broadcast {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `insert into broadcasts (business_id, name, message, status) values ($1,'D','Hi {{store link}}','sending') returning id`, biz).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if prepare != "" {
			if _, err := pool.Exec(ctx, prepare, id, biz); err != nil {
				t.Fatal(err)
			}
		}
		s.dispatch(id, biz)
		list, err := s.List(ctx, biz, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		return list[0]
	}

	if b := drop(""); b.Status != "sent" || b.Recipients != 20 || b.SentCount != 19 || b.Failed != 1 || b.StopReason != "" || b.Reasons[0].Count != 1 {
		t.Fatalf("plain drop: %+v", b)
	}

	left, got = 5, map[string]int{}
	if b := drop(""); b.SentCount != 5 || b.SentCount+b.Failed+b.Skipped != 20 || b.StopReason != notify.ErrNoOfferCredits.Error() {
		t.Fatalf("out of messages: %+v", b)
	}

	// a run that died: one sent, one in flight, the rest queued, one of whom
	// has since said STOP
	left, got = 1000, map[string]int{}
	b := drop(`with r as (insert into broadcast_recipients (broadcast_id, customer_id, status)
			select $1, id, case phone when '9800000002' then 'sent' when '9800000003' then 'sending' else 'queued' end
			from customers where business_id=$2 and marketing_opt_in)
		update customers set marketing_opt_in=false where business_id=$2 and phone='9800000004'`)
	if got["9800000002"]+got["9800000003"]+got["9800000004"] != 0 || b.SentCount != 17 || b.Failed != 2 || b.Skipped != 1 {
		t.Fatalf("resumed: %+v, messaged %v", b, got)
	}
	for phone, times := range got {
		if times != 1 {
			t.Fatalf("%s messaged %d times", phone, times)
		}
	}

	chars, storeURL, err := s.room(ctx, biz)
	if err != nil {
		t.Fatal(err)
	}
	full := strings.Repeat("x", chars)
	if err := s.checkLength(ctx, biz, full); err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(compose(full, "Ritu Kurtis", storeURL, s.stopURL(biz)))); n != notify.MaxOfferText {
		t.Fatalf("the longest message composes to %d", n)
	}
	if err := s.checkLength(ctx, biz, full+"yy"); err == nil || !strings.Contains(err.Error(), fmt.Sprint("2 characters shorter")) {
		t.Fatalf("too long: %v", err)
	}
}
