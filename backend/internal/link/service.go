package link

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"carthedge/internal/audit"
	"carthedge/internal/httpx"
	"carthedge/internal/product"
	"carthedge/internal/secure"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrNotFound = errors.New("link not found or expired")

// ItemRef is what a link stores: a pointer into the live catalog.
type ItemRef struct {
	ProductID string `json:"productId"`
	VariantID string `json:"variantId,omitempty"`
	Qty       int    `json:"qty"`
}

type Link struct {
	ID          string    `json:"id"`
	Token       string    `json:"token"`
	URL         string    `json:"url"`
	Kind        string    `json:"kind"` // product | cart | custom
	Title       string    `json:"title"`
	Items       []ItemRef `json:"items,omitempty"`
	Amount      int       `json:"amount,omitempty"`
	Active      bool      `json:"active"`
	Clicks      int       `json:"clicks"`
	OrdersCount int       `json:"ordersCount"`
	ExpiresAt   string    `json:"expiresAt,omitempty"`
	CreatedAt   string    `json:"createdAt"`
}

// Resolved is the buyer-facing checkout payload behind a link.
type Resolved struct {
	Business struct {
		ID          string `json:"-"`
		Code        string `json:"code"`
		Name        string `json:"name"`
		LogoURL     string `json:"logoUrl"`
		WhatsApp    string `json:"whatsapp"`
		CodEnabled  bool   `json:"codEnabled"`
		ShippingFee int    `json:"shippingFee"`
		// a cart from this amount ships free
		FreeShippingAbove int  `json:"freeShippingAbove"`
		Verified          bool `json:"verified"` // the seller's mobile passed OTP: all CartHedge vouches for
		// gateway | upi | none — which prepaid rail the checkout may offer
		OnlinePayment string `json:"onlinePayment"`
	} `json:"business"`
	LinkID string           `json:"-"`
	Kind   string           `json:"kind"`
	Title  string           `json:"title"`
	Amount int              `json:"amount,omitempty"`
	Items  []product.Public `json:"items,omitempty"`
	// what the seller put in the link, so checkout opens on the option and
	// quantity they chose rather than the first one
	Refs   []ItemRef `json:"refs,omitempty"`
	Paused bool      `json:"paused"`
}

type Service struct {
	pool     *pgxpool.Pool
	products *product.Service
	baseURL  string
}

func NewService(pool *pgxpool.Pool, products *product.Service, baseURL string) *Service {
	return &Service{pool: pool, products: products, baseURL: baseURL}
}

type CreateInput struct {
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Items     []ItemRef `json:"items"`
	Amount    int       `json:"amount"`
	ExpiresAt string    `json:"expiresAt"`
}

func (s *Service) Create(ctx context.Context, bizID, bizCode string, in CreateInput) (*Link, error) {
	in.Title = strings.TrimSpace(in.Title)
	if len([]rune(in.Title)) > 120 {
		return nil, errors.New("keep the title under 120 characters")
	}
	if len(in.Items) > 50 {
		return nil, errors.New("a cart link can hold up to 50 items")
	}
	switch in.Kind {
	case "product":
		if len(in.Items) != 1 {
			return nil, errors.New("product link needs exactly one item")
		}
	case "cart":
		if len(in.Items) == 0 {
			return nil, errors.New("cart link needs at least one item")
		}
	case "custom":
		if in.Title == "" || in.Amount <= 0 {
			return nil, errors.New("a custom link needs a title and an amount")
		}
		if in.Amount > httpx.MaxMoney {
			return nil, errors.New("the amount can be up to ₹2 crore")
		}
		in.Items = nil
	default:
		return nil, errors.New("kind must be product, cart or custom")
	}
	// validate referenced products belong to this business
	for i, ref := range in.Items {
		p, err := s.products.Get(ctx, bizID, ref.ProductID)
		if err != nil {
			return nil, errors.New("one of these products is no longer in your catalog")
		}
		if ref.Qty == 0 {
			in.Items[i].Qty, ref.Qty = 1, 1
		}
		if ref.Qty < 1 || ref.Qty > 999 {
			return nil, fmt.Errorf("%s: choose a quantity from 1 to 999", p.Name)
		}
		if ref.VariantID != "" && !slices.ContainsFunc(p.Variants, func(v product.Variant) bool { return v.ID == ref.VariantID }) {
			return nil, fmt.Errorf("%s no longer has that option", p.Name)
		}
		// a checkout link bills and ships; a service is enquired about
		if p.IsService() {
			return nil, fmt.Errorf("%s is a service: share its store page, or make a custom link for the amount you agreed", p.Name)
		}
	}
	var expiresAt any
	if in.ExpiresAt != "" {
		t, err := time.Parse(time.RFC3339, in.ExpiresAt)
		if err != nil {
			return nil, errors.New("expiresAt must be RFC3339")
		}
		if t.Before(time.Now()) {
			return nil, errors.New("that expiry has already passed, pick a later time")
		}
		expiresAt = t
	}
	items, _ := json.Marshal(orEmptyRefs(in.Items))
	token := secure.Token(10)
	var id string
	err := s.pool.QueryRow(ctx, `insert into order_links (business_id, token, kind, title, items, amount, expires_at)
		values ($1,$2,$3,$4,$5::jsonb,$6,$7) returning id`,
		bizID, token, in.Kind, in.Title, string(items), in.Amount, expiresAt).Scan(&id)
	if err != nil {
		return nil, err
	}
	return &Link{ID: id, Token: token, URL: s.URL(bizCode, token), Kind: in.Kind, Title: in.Title,
		Items: in.Items, Amount: in.Amount, Active: true, ExpiresAt: in.ExpiresAt}, nil
}

// URL is the page the buyer opens, not the API that feeds it — /p/... returns
// JSON, so a shared link must point at the checkout route the SPA serves.
func (s *Service) URL(bizCode, token string) string {
	return fmt.Sprintf("%s/l/%s/%s", s.baseURL, bizCode, token)
}

func (s *Service) List(ctx context.Context, bizID, bizCode string, limit, offset int) ([]Link, error) {
	rows, err := s.pool.Query(ctx, `select id, token, kind, title, items, amount, active, clicks, orders_count,
		coalesce(to_char(expires_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
		to_char(created_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
		from order_links where business_id=$1 order by created_at desc, id limit $2 offset $3`, bizID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Link
	for rows.Next() {
		var l Link
		var items []byte
		if err := rows.Scan(&l.ID, &l.Token, &l.Kind, &l.Title, &items, &l.Amount, &l.Active,
			&l.Clicks, &l.OrdersCount, &l.ExpiresAt, &l.CreatedAt); err != nil {
			return nil, err
		}
		json.Unmarshal(items, &l.Items)
		l.URL = s.URL(bizCode, l.Token)
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Service) SetActive(ctx context.Context, bizID, id string, active bool) error {
	var title, token string
	err := s.pool.QueryRow(ctx, `update order_links set active=$3 where id=$1 and business_id=$2 returning title, token`,
		id, bizID, active).Scan(&title, &token)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	audit.Target(ctx, id, cmp.Or(title, token))
	audit.Note(ctx, "on", active)
	return nil
}

// Resolve loads the checkout payload for a public link and counts the click.
func (s *Service) Resolve(ctx context.Context, bizCode, token string) (*Resolved, error) {
	var res Resolved
	var linkBizID, razorpayKeyID, upiID string
	var items []byte
	err := s.pool.QueryRow(ctx, `select l.id, l.kind, l.title, l.items, l.amount, b.id, b.code, b.name,
		b.logo_url, b.whatsapp, b.cod_enabled, b.shipping_fee, b.free_shipping_above, b.razorpay_key_id, b.upi_id, b.phone_verified_at is not null
		from order_links l join businesses b on b.id = l.business_id
		where b.code = $1 and l.token = $2 and l.active and b.status = 'active'
		and (l.expires_at is null or l.expires_at > now())`, bizCode, token).Scan(
		&res.LinkID, &res.Kind, &res.Title, &items, &res.Amount, &linkBizID, &res.Business.Code, &res.Business.Name,
		&res.Business.LogoURL, &res.Business.WhatsApp, &res.Business.CodEnabled, &res.Business.ShippingFee, &res.Business.FreeShippingAbove,
		&razorpayKeyID, &upiID, &res.Business.Verified)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	res.Business.ID = linkBizID
	res.Business.OnlinePayment = OnlinePaymentMode(razorpayKeyID, upiID)
	json.Unmarshal(items, &res.Refs)

	for _, ref := range res.Refs {
		p, err := s.products.Get(ctx, linkBizID, ref.ProductID)
		if err != nil {
			continue // product deleted since link was made
		}
		res.Items = append(res.Items, product.ToPublic([]product.Product{*p})[0])
	}
	if res.Kind != "custom" && len(res.Items) == 0 {
		return nil, ErrNotFound
	}
	return &res, nil
}

// CountClick records one buyer opening the link. Kept out of Resolve, which
// the order POST calls too — an order is not a second click.
func (s *Service) CountClick(linkID string) {
	go s.pool.Exec(context.Background(), `update order_links set clicks = clicks + 1 where id=$1`, linkID)
}

// OnlinePaymentMode names the prepaid rail a seller can actually collect on.
// A gateway wins when both are set: it confirms itself, UPI needs the seller to
// eyeball a bank alert. Shared with the storefront so both buyer surfaces agree.
func OnlinePaymentMode(razorpayKeyID, upiID string) string {
	switch {
	case razorpayKeyID != "":
		return "gateway"
	case upiID != "":
		return "upi"
	default:
		return "none"
	}
}

func orEmptyRefs(refs []ItemRef) []ItemRef {
	if refs == nil {
		return []ItemRef{}
	}
	return refs
}
