// Package credits keeps the packs sellers buy on top of their plan: buyer
// chats and WhatsApp offer messages. Each purchase is its own lot with its own
// end date, and the lot that ends first is spent first.
package credits

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	Chats  = "chats"
	Offers = "offers"
)

// DB is a pool or a transaction.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// LeftSQL is what is left of kind (a constant above) over subscriptions s.
func LeftSQL(kind string) string {
	return `(select coalesce(sum(l.left_qty), 0)::int from credit_lots l where l.business_id = s.business_id
		and l.kind = '` + kind + `' and l.left_qty > 0 and (l.expires_at is null or l.expires_at > now()))`
}

// Left is what the seller can still spend of kind.
func Left(ctx context.Context, db DB, bizID, kind string) (int, error) {
	var n int
	err := db.QueryRow(ctx, `select coalesce(sum(left_qty), 0)::int from credit_lots
		where business_id = $1 and kind = $2 and left_qty > 0 and (expires_at is null or expires_at > now())`, bizID, kind).Scan(&n)
	return n, err
}

// Take spends one of kind and returns its lot; "" when none is left.
func Take(ctx context.Context, db DB, bizID, kind string) (lotID string, err error) {
	for {
		err = db.QueryRow(ctx, `update credit_lots set left_qty = left_qty - 1 where id = (
				select id from credit_lots where business_id = $1 and kind = $2 and left_qty > 0
				and (expires_at is null or expires_at > now())
				order by expires_at nulls last, created_at, id limit 1 for update)
			returning id::text`, bizID, kind).Scan(&lotID)
		if !errors.Is(err, pgx.ErrNoRows) {
			return lotID, err
		}
		// none, or a parallel send emptied this lot while we waited for it and
		// the next lot still has some
		if n, lerr := Left(ctx, db, bizID, kind); lerr != nil || n == 0 {
			return "", lerr
		}
	}
}

// GiveBack returns one credit to its lot. A lot that ended while the message
// was on its way stays open a week, so the credit is not lost.
func GiveBack(ctx context.Context, db DB, lotID string) error {
	_, err := db.Exec(ctx, `update credit_lots set left_qty = least(qty, left_qty + 1),
		expires_at = case when expires_at is not null then greatest(expires_at, now() + interval '7 days') end where id = $1`, lotID)
	return err
}

// Add books a pack; days is how long it lasts (0 = until used).
func Add(ctx context.Context, db DB, bizID, kind string, qty, days int, paymentID string) error {
	_, err := db.Exec(ctx, `insert into credit_lots (business_id, kind, qty, left_qty, expires_at, payment_id)
		values ($1, $2, $3, $3, case when $4::int > 0 then now() + make_interval(days => $4::int) end, $5)`, bizID, kind, qty, days, paymentID)
	return err
}
