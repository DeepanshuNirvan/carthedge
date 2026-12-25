//go:build integration

package aftersale

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
)

// What a buyer has paid caps every refund, so each way of paying is pinned here.
// Needs only a reachable Postgres: TEST_DATABASE_URL=postgres://…
func TestPaidSQL(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	const total, token = 30000, 9900
	for _, c := range []struct {
		method, status, payment string
		want                    int
	}{
		{"prepaid", "new", "pending", 0},
		{"prepaid", "confirmed", "paid", total},
		{"prepaid", "cancelled", "refunded", total},
		{"cod", "confirmed", "pending", 0},
		{"cod", "cancelled", "token_paid", token},
		{"cod", "cancelled", "refunded", token}, // the token went back; the rest was never collected
		{"cod", "delivered", "token_paid", total},
		{"cod", "delivered", "refunded", total},
	} {
		var got int
		if err := conn.QueryRow(ctx, `select `+paidSQL+` from (select $1::text as payment_method, $2::text as status,
			$3::text as payment_status, $4::int as total, $5::int as token_amount) o`,
			c.method, c.status, c.payment, total, token).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%s, %s, %s: paid %d, want %d", c.method, c.status, c.payment, got, c.want)
		}
	}
}
