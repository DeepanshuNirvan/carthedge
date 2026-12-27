package product

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"carthedge/internal/audit"
	"carthedge/internal/httpx"

	"github.com/jackc/pgx/v5"
)

type Offer struct {
	ID         string   `json:"id"`
	Code       string   `json:"code"`
	Kind       string   `json:"kind"` // percent | flat
	Value      int      `json:"value"`
	MinAmount  int      `json:"minAmount"`
	ProductIDs []string `json:"productIds,omitempty"` // empty = all products
	Active     bool     `json:"active"`
	ExpiresAt  string   `json:"expiresAt,omitempty"`
	// limits: 0 / false = none
	MaxDiscount    int  `json:"maxDiscount"`    // paise cap on a percent offer
	MaxUses        int  `json:"maxUses"`        // orders in total
	MaxPerCustomer int  `json:"maxPerCustomer"` // orders per buyer
	FirstOrderOnly bool `json:"firstOrderOnly"`
	Uses           int  `json:"uses"` // orders that used it, cancelled ones excluded
	Rev            *int `json:"rev"`  // the version an edit was made on (see Product.Rev)
}

func (in *Offer) validate() (productIDs, expiresAt any, err error) {
	in.Code = strings.ToUpper(strings.TrimSpace(in.Code))
	if in.Code == "" || len(in.Code) > 30 {
		return nil, nil, errors.New("code is required (up to 30 characters)")
	}
	// buyers type it on a phone: no spaces or symbols to get wrong
	if strings.ContainsFunc(in.Code, func(r rune) bool { return !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') }) {
		return nil, nil, errors.New("use only letters, numbers, - and _ in the code")
	}
	if in.Kind != "percent" && in.Kind != "flat" {
		return nil, nil, errors.New("kind must be percent or flat")
	}
	if in.Value <= 0 || (in.Kind == "percent" && in.Value > 100) {
		return nil, nil, errors.New("invalid offer value")
	}
	if in.Value > httpx.MaxMoney || in.MinAmount > httpx.MaxMoney || in.MaxDiscount > httpx.MaxMoney ||
		in.MaxUses > 1_000_000_000 || in.MaxPerCustomer > 1_000_000_000 {
		return nil, nil, errors.New("that number is too large for a coupon")
	}
	if in.MinAmount < 0 || in.MaxDiscount < 0 || in.MaxUses < 0 || in.MaxPerCustomer < 0 {
		return nil, nil, errors.New("limits cannot be negative")
	}
	if len(in.ProductIDs) > 0 {
		raw, _ := json.Marshal(in.ProductIDs)
		productIDs = string(raw)
	}
	if in.ExpiresAt != "" {
		t, err := time.Parse(time.RFC3339, in.ExpiresAt)
		if err != nil {
			return nil, nil, errors.New("expiresAt must be RFC3339")
		}
		expiresAt = t
	}
	return productIDs, expiresAt, nil
}

func (s *Service) CreateOffer(ctx context.Context, bizID string, in Offer) (*Offer, error) {
	productIDs, expiresAt, err := in.validate()
	if err != nil {
		return nil, err
	}
	if t, ok := expiresAt.(time.Time); ok && t.Before(time.Now()) {
		return nil, errors.New("that expiry has already passed, pick a later date")
	}
	err = s.pool.QueryRow(ctx, `insert into offers (business_id, code, kind, value, min_amount, product_ids, active, expires_at,
		max_discount, max_uses, max_per_customer, first_order_only)
		values ($1,$2,$3,$4,$5,$6::jsonb,true,$7,$8,$9,$10,$11) returning id, rev`,
		bizID, in.Code, in.Kind, in.Value, in.MinAmount, productIDs, expiresAt,
		in.MaxDiscount, in.MaxUses, in.MaxPerCustomer, in.FirstOrderOnly).Scan(&in.ID, &in.Rev)
	if err != nil {
		if strings.Contains(err.Error(), "offers_business_id_code_key") {
			return nil, errors.New("offer code already exists")
		}
		return nil, err
	}
	in.Active = true
	audit.Target(ctx, in.ID, in.Code)
	return &in, nil
}

// LiveOfferSQL picks the coupons a buyer could still use: switched on, not
// expired, not used up. For a query on "offers" without an alias.
const LiveOfferSQL = `active and (expires_at is null or expires_at > now()) and ` + onPlanSQL + `
	and (max_uses = 0 or max_uses > (select count(*) from orders o where o.business_id = offers.business_id
		and o.offer_code = offers.code and o.status <> 'cancelled'))`

// onPlanSQL: coupons come with the plan. A code made on a bigger plan, or in the
// trial, stops once the seller moves to one without them, where they could no
// longer see it or switch it off; moving up brings it back.
const onPlanSQL = `exists (select 1 from subscriptions s join plans p on p.id = s.plan_id
	where s.business_id = offers.business_id and p.capabilities ? 'offers')`

// UpdateOffer edits an offer in place. The code can change too; orders keep
// the code they were placed with.
func (s *Service) UpdateOffer(ctx context.Context, bizID, id string, in Offer) error {
	productIDs, expiresAt, err := in.validate()
	if err != nil {
		return err
	}
	was, _ := s.offer(ctx, bizID, id)
	ct, err := s.pool.Exec(ctx, `update offers set code=$3, kind=$4, value=$5, min_amount=$6, product_ids=$7::jsonb,
		expires_at=$8, max_discount=$9, max_uses=$10, max_per_customer=$11, first_order_only=$12, active=$13, rev=rev+1
		where id=$1 and business_id=$2 and ($14::int is null or rev=$14)`, id, bizID, in.Code, in.Kind, in.Value, in.MinAmount, productIDs, expiresAt,
		in.MaxDiscount, in.MaxUses, in.MaxPerCustomer, in.FirstOrderOnly, in.Active, in.Rev)
	if err != nil {
		if strings.Contains(err.Error(), "offers_business_id_code_key") {
			return errors.New("offer code already exists")
		}
		return err
	}
	now, err := s.offer(ctx, bizID, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return httpx.Changed(audit.LastBy(ctx, s.pool, bizID, id) + " changed this offer while you were editing it")
	}
	audit.Target(ctx, id, now.Code)
	audit.Changes(ctx, was, now, "code", "kind", "value", "minAmount", "productIds", "expiresAt", "maxDiscount", "maxUses",
		"maxPerCustomer", "firstOrderOnly", "active")
	return nil
}

func (s *Service) DeleteOffer(ctx context.Context, bizID, id string) error {
	return offerNamed(ctx, id, s.pool.QueryRow(ctx, `delete from offers where id=$1 and business_id=$2 returning code`, id, bizID))
}

// offerNamed finishes a one-row write that returns the offer's code.
func offerNamed(ctx context.Context, id string, row pgx.Row) error {
	var code string
	if err := row.Scan(&code); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return errOfferGone
		}
		return err
	}
	audit.Target(ctx, id, code)
	return nil
}

var errOfferGone = errors.New("offer not found")

func (s *Service) offer(ctx context.Context, bizID, id string) (*Offer, error) {
	list, err := s.offers(ctx, `f.business_id=$1 and f.id=$2`, bizID, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, errOfferGone
	}
	return &list[0], nil
}

func (s *Service) ListOffers(ctx context.Context, bizID string) ([]Offer, error) {
	return s.offers(ctx, `f.business_id=$1`, bizID)
}

func (s *Service) offers(ctx context.Context, where string, args ...any) ([]Offer, error) {
	rows, err := s.pool.Query(ctx, `select f.id, f.code, f.kind, f.value, f.min_amount, f.product_ids, f.active,
		coalesce(to_char(f.expires_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
		f.max_discount, f.max_uses, f.max_per_customer, f.first_order_only, f.rev,
		(select count(*) from orders o where o.business_id = f.business_id and o.offer_code = f.code and o.status <> 'cancelled')
		from offers f where `+where+` order by f.created_at desc`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Offer
	for rows.Next() {
		var o Offer
		var productIDs []byte
		if err := rows.Scan(&o.ID, &o.Code, &o.Kind, &o.Value, &o.MinAmount, &productIDs, &o.Active, &o.ExpiresAt,
			&o.MaxDiscount, &o.MaxUses, &o.MaxPerCustomer, &o.FirstOrderOnly, &o.Rev, &o.Uses); err != nil {
			return nil, err
		}
		if productIDs != nil {
			json.Unmarshal(productIDs, &o.ProductIDs)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *Service) SetOfferActive(ctx context.Context, bizID, id string, active bool) error {
	audit.Note(ctx, "on", active)
	return offerNamed(ctx, id, s.pool.QueryRow(ctx, `update offers set active=$3, rev=rev+1 where id=$1 and business_id=$2 returning code`,
		id, bizID, active))
}

// ApplyOffer computes the discount (paise) for a cart and buyer, validating
// code state, expiry, minimum amount, product scope and usage limits. Inside
// the order transaction an advisory lock per offer serialises redemptions, so
// a "first 50 orders" code cannot be used 51 times by two buyers at once.
// Uses are counted from orders (cancelled ones excluded), so a cancelled order
// hands its use back.
func (s *Service) ApplyOffer(ctx context.Context, q DB, bizID, code string, lines []Line, customerID string) (int, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	var offerID, kind string
	var value, minAmount, maxDiscount, maxUses, maxPerCustomer int
	var firstOrderOnly bool
	var productIDsRaw []byte
	err := q.QueryRow(ctx, `select id, kind, value, min_amount, product_ids, max_discount, max_uses, max_per_customer,
		first_order_only from offers
		where business_id=$1 and code=$2 and active and (expires_at is null or expires_at > now()) and `+onPlanSQL,
		bizID, code).Scan(&offerID, &kind, &value, &minAmount, &productIDsRaw, &maxDiscount, &maxUses, &maxPerCustomer, &firstOrderOnly)
	if err != nil {
		return 0, errors.New("invalid or expired offer code")
	}

	eligible := 0
	subtotal := 0
	var scope []string
	if productIDsRaw != nil {
		json.Unmarshal(productIDsRaw, &scope)
	}
	for _, l := range lines {
		subtotal += l.Price * l.Qty
		if len(scope) == 0 || slices.Contains(scope, l.ProductID) {
			eligible += l.Price * l.Qty
		}
	}
	if subtotal < minAmount {
		return 0, errors.New("cart does not meet the offer minimum amount")
	}
	if eligible == 0 {
		return 0, errors.New("offer does not apply to these products")
	}

	if maxUses > 0 || maxPerCustomer > 0 || firstOrderOnly {
		if _, err := q.Exec(ctx, `select pg_advisory_xact_lock(hashtext('offer:' || $1))`, offerID); err != nil {
			return 0, err
		}
		var total, mine, previous int
		if err := q.QueryRow(ctx, `select
			count(*) filter (where offer_code = $2),
			count(*) filter (where offer_code = $2 and customer_id = nullif($3, '')::uuid),
			count(*) filter (where customer_id = nullif($3, '')::uuid)
			from orders where business_id=$1 and status <> 'cancelled'
			and (offer_code = $2 or customer_id = nullif($3, '')::uuid)`, bizID, code, customerID).Scan(&total, &mine, &previous); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return 0, err
		}
		switch {
		case maxUses > 0 && total >= maxUses:
			return 0, errors.New("this offer has been fully redeemed")
		case maxPerCustomer > 0 && mine >= maxPerCustomer:
			return 0, errors.New("you have already used this offer")
		case firstOrderOnly && previous > 0:
			return 0, errors.New("this offer is for first orders only")
		}
	}

	discount := value
	if kind == "percent" {
		discount = eligible * value / 100
		if maxDiscount > 0 {
			discount = min(discount, maxDiscount)
		}
	}
	return min(discount, eligible), nil
}
