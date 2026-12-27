package product

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"carthedge/internal/alert"
	"carthedge/internal/audit"
	"carthedge/internal/httpx"
	"carthedge/internal/notify"
	"carthedge/internal/shop"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrNotFound = errors.New("product not found")

type Variant struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"` // the option values joined: "M / Pink"
	// one value per product option group, in group order
	Options  []string `json:"options"`
	Price    int      `json:"price"` // 0 = inherit product price
	Sku      string   `json:"sku"`
	InStock  *bool    `json:"inStock"`  // omitted = in stock
	StockQty *int     `json:"stockQty"` // omitted = untracked
	// StockWas is the count an edit was typed over (see Input.StockWas)
	StockWas *int `json:"stockWas,omitempty"`
}

func (v Variant) Qty() int {
	if v.StockQty == nil {
		return Untracked
	}
	return *v.StockQty
}

// Stocked mirrors the product rule: an explicit toggle wins, otherwise a
// tracked quantity of zero is out of stock on its own.
func (v Variant) Stocked() bool {
	if v.InStock != nil {
		return *v.InStock
	}
	return v.Qty() != 0
}

type Product struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	Category      string    `json:"category"`
	Price         int       `json:"price"`
	ResellerPrice int       `json:"resellerPrice"`
	ComparePrice  int       `json:"comparePrice"`
	Sku           string    `json:"sku"`
	Images        []string  `json:"images"`
	InStock       bool      `json:"inStock"`
	StockQty      int       `json:"stockQty"` // -1 = untracked
	Trending      bool      `json:"trending"`
	Active        bool      `json:"active"`
	Options       []Option  `json:"options"`
	Variants      []Variant `json:"variants"`
	Details       []Detail  `json:"details"`   // fabric, fit, care: shown to buyers and the assistant
	SizeChart     string    `json:"sizeChart"` // image URL
	HSN           string    `json:"hsn"`
	GstRate       int       `json:"gstRate"` // percent; -1 = the store default
	Legal
	// what the item is and how its price reads (see kind.go)
	Kind      string     `json:"kind"`      // product | service
	PriceKind string     `json:"priceKind"` // fixed | from | quote
	PriceUnit string     `json:"priceUnit"` // "per person"; services only
	Ask       []Question `json:"ask"`       // what the assistant finds out before an enquiry is handed over
	CreatedAt string     `json:"createdAt"`
	Rev       int        `json:"rev"` // goes up with every edit; an edit says which one it was made on
}

// Legal is what India's e-commerce and packaged-goods rules ask a listing to
// state. Every field is optional: what applies depends on the product.
type Legal struct {
	MRP           int    `json:"mrp"` // paise, inclusive of all taxes; 0 = not stated
	OriginCountry string `json:"originCountry"`
	Manufacturer  string `json:"manufacturer"` // name and address of the maker, packer or importer
}

// ListPrice is the price a discount is measured from: the MRP when the seller
// states one, otherwise their compare-at price.
func (p Product) ListPrice() int {
	if p.MRP > 0 {
		return p.MRP
	}
	return p.ComparePrice
}

// Detail is one labelled fact about a product ("Fabric": "Pure cotton").
type Detail struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Untracked marks a product or variant that has no counted inventory — the
// seller manages it with the in-stock toggle alone.
const Untracked = -1

// Public is what a buyer is allowed to see: no reseller price, no SKU, no
// counted stock. Every buyer surface (storefront and link checkout) projects
// through ToPublic, so a new field is private until it is added here.
type Public struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	Category     string          `json:"category"`
	Price        int             `json:"price"`
	ComparePrice int             `json:"comparePrice"`
	Images       []string        `json:"images"`
	InStock      bool            `json:"inStock"`
	Trending     bool            `json:"trending"`
	Options      []Option        `json:"options"`
	Variants     []PublicVariant `json:"variants"`
	Details      []Detail        `json:"details"`
	SizeChart    string          `json:"sizeChart,omitempty"`
	Kind         string          `json:"kind"`
	PriceKind    string          `json:"priceKind"`
	PriceUnit    string          `json:"priceUnit"`
	Legal
}

type PublicVariant struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Options []string `json:"options"`
	Price   int      `json:"price"`
	InStock bool     `json:"inStock"`
}

func ToPublic(products []Product) []Public {
	out := make([]Public, len(products))
	for i, p := range products {
		variants := make([]PublicVariant, len(p.Variants))
		for j, v := range p.Variants {
			variants[j] = PublicVariant{ID: v.ID, Name: v.Name, Options: v.Options, Price: v.Price, InStock: v.Stocked()}
		}
		details := p.Details
		if details == nil {
			details = []Detail{}
		}
		out[i] = Public{ID: p.ID, Name: p.Name, Description: p.Description, Category: p.Category,
			Price: p.Price, ComparePrice: p.ComparePrice, Images: orEmpty(p.Images), InStock: p.InStock,
			Trending: p.Trending, Options: p.Options, Variants: variants, Details: details, SizeChart: p.SizeChart,
			Kind: p.Kind, PriceKind: p.PriceKind, PriceUnit: p.PriceUnit, Legal: p.Legal}
	}
	return out
}

// Line is a priced order line resolved from the live catalog. VariantID is
// kept so stock can be put back if the order is cancelled or comes back RTO.
type Line struct {
	ProductID string `json:"productId,omitempty"`
	VariantID string `json:"variantId,omitempty"`
	Name      string `json:"name"`
	Variant   string `json:"variant,omitempty"`
	Qty       int    `json:"qty"`
	Price     int    `json:"price"`
}

type Service struct {
	pool   *pgxpool.Pool
	notify *notify.Notifier
	alerts *alert.Service
	log    *slog.Logger

	fileURL   func(key string) string // where our own uploads are served from
	importing sync.Map                // businesses with a sheet going in
}

// SetFileURL tells sheet imports which photo links are our own uploads.
func (s *Service) SetFileURL(fn func(key string) string) { s.fileURL = fn }

func NewService(pool *pgxpool.Pool, n *notify.Notifier, alerts *alert.Service, log *slog.Logger) *Service {
	return &Service{pool: pool, notify: n, alerts: alerts, log: log}
}

type Input struct {
	Name          string `json:"name"`
	Description   string `json:"description"`
	Category      string `json:"category"`
	Price         int    `json:"price"`
	ResellerPrice int    `json:"resellerPrice"`
	ComparePrice  int    `json:"comparePrice"`
	Sku           string `json:"sku"`
	InStock       *bool  `json:"inStock"`
	StockQty      *int   `json:"stockQty"` // omitted = untracked
	// omitted (nil) keeps what is stored: a CSV re-import must not wipe them
	Trending      *bool     `json:"trending"`
	Images        []string  `json:"images"`
	Options       []Option  `json:"options"` // omitted with variants = one group of the variant names
	Variants      []Variant `json:"variants"`
	Details       []Detail  `json:"details"`
	SizeChart     *string   `json:"sizeChart"`
	HSN           *string   `json:"hsn"`
	GstRate       *int      `json:"gstRate"`
	MRP           *int      `json:"mrp"`
	OriginCountry *string   `json:"originCountry"`
	Manufacturer  *string   `json:"manufacturer"`
	// omitted keeps what is stored (a new item is a fixed-price product)
	Kind      string     `json:"kind"`
	PriceKind string     `json:"priceKind"`
	PriceUnit *string    `json:"priceUnit"`
	Ask       []Question `json:"ask"`
	// Rev is the version on the editor's screen: one saved since then is not
	// overwritten unseen. Omitted (a sheet, a program) = no check.
	Rev *int `json:"rev"`
	// StockWas is the count on the editor's screen, sent with a new one: an
	// order that came in meanwhile must not be counted back into stock
	StockWas *int `json:"stockWas"`
}

// qty resolves the tracked quantity; an omitted or negative value (the API
// returns -1 for untracked) leaves stock untracked.
func (in *Input) qty() int {
	if in.StockQty == nil || *in.StockQty < 0 {
		return Untracked
	}
	return *in.StockQty
}

// qtyParam is the stock to write on an edit: nil keeps the counted stock.
// The edit form never carries it, and "absent" used to mean "untracked",
// wiping real inventory on every save.
func qtyParam(q *int) any {
	if q == nil {
		return nil
	}
	return max(*q, Untracked)
}

// stocked is the in-stock flag: an explicit toggle wins, otherwise a tracked
// quantity of zero puts the product out of stock on its own.
func (in *Input) stocked() bool {
	if in.InStock != nil {
		return *in.InStock
	}
	return in.qty() != 0
}

// maxStock is the most pieces one product or option can hold.
const maxStock = 1_000_000

// maxImport is the most rows one stock sheet can carry.
const maxImport = 2000

func variantPrices(vs []Variant) []int {
	out := make([]int, len(vs))
	for i, v := range vs {
		out[i] = v.Price
	}
	return out
}

func (in *Input) validate() error {
	if strings.TrimSpace(in.Name) == "" {
		return errors.New("name is required")
	}
	// Update fills these from the stored row first, so here an empty one is new
	in.defaults(KindProduct, PriceFixed)
	if err := in.shapeKind(); err != nil {
		return err
	}
	in.Category = strings.TrimSpace(in.Category)
	if len([]rune(in.Name)) > 200 || len([]rune(in.Category)) > 60 || len([]rune(in.Description)) > 5000 || len(in.Sku) > 64 {
		return errors.New("keep the name under 200 characters, the category under 60, the description under 5,000 and the SKU under 64")
	}
	for _, amount := range append([]int{in.Price, in.ResellerPrice, in.ComparePrice, deref(in.MRP)}, variantPrices(in.Variants)...) {
		if amount < 0 || amount > httpx.MaxMoney {
			return errors.New("prices must be between ₹0 and ₹2 crore")
		}
	}
	if deref(in.StockQty) > maxStock {
		return errors.New("stock can be up to 10 lakh pieces")
	}
	for _, v := range in.Variants {
		if deref(v.StockQty) > maxStock {
			return errors.New("stock can be up to 10 lakh pieces")
		}
	}
	if len(in.Images) > 20 {
		return errors.New("at most 20 photos on one product")
	}
	for _, src := range in.Images {
		if !strings.HasPrefix(src, "https://") && !strings.HasPrefix(src, "http://") && !strings.HasPrefix(src, "/uploads/") {
			return errors.New("photos must be uploaded images or web links")
		}
	}
	if len(in.Details) > 20 {
		return errors.New("at most 20 product details")
	}
	kept := []Detail{}
	for _, d := range in.Details {
		d.Label, d.Value = strings.TrimSpace(d.Label), strings.TrimSpace(d.Value)
		if d.Label == "" && d.Value == "" {
			continue
		}
		if d.Label == "" || d.Value == "" || len([]rune(d.Label)) > 40 || len([]rune(d.Value)) > 300 {
			return errors.New("each detail needs a label (up to 40 characters) and a value (up to 300)")
		}
		kept = append(kept, d)
	}
	if in.Details != nil {
		in.Details = kept
	}
	if in.SizeChart != nil {
		v := strings.TrimSpace(*in.SizeChart)
		if v != "" && !strings.HasPrefix(v, "https://") && !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "/uploads/") {
			return errors.New("size chart must be an uploaded image")
		}
		in.SizeChart = &v
	}
	if in.HSN != nil {
		v := strings.TrimSpace(*in.HSN)
		if v != "" && !shop.ValidHSN(v) {
			return errors.New("HSN code must be 4, 6 or 8 digits")
		}
		in.HSN = &v
	}
	if in.GstRate != nil && *in.GstRate != -1 && !slices.Contains(shop.Rates, *in.GstRate) {
		return errors.New("GST rate must be one of 0, 3, 5, 12, 18, 28, 40")
	}
	if in.MRP != nil && *in.MRP < 0 {
		return errors.New("MRP must be zero (not stated) or an amount in paise")
	}
	if in.OriginCountry != nil {
		v := strings.Join(strings.Fields(*in.OriginCountry), " ")
		if len([]rune(v)) > 60 {
			return errors.New("keep the country of origin under 60 characters")
		}
		in.OriginCountry = &v
	}
	if in.Manufacturer != nil {
		v := strings.TrimSpace(*in.Manufacturer)
		if len([]rune(v)) > 300 {
			return errors.New("keep the maker's name and address under 300 characters")
		}
		in.Manufacturer = &v
	}
	return in.shapeOptions()
}

// checkMRP refuses a price above the MRP: selling above the printed maximum
// retail price is not allowed. mrp is the value that will be stored.
func (in *Input) checkMRP(mrp int) error {
	if mrp <= 0 {
		return nil
	}
	if in.Price > mrp {
		return fmt.Errorf("the price can't be more than the MRP (%s)", notify.Rupees(mrp))
	}
	for _, v := range in.Variants {
		if v.Price > mrp {
			return fmt.Errorf("%s costs more than the MRP (%s)", v.Name, notify.Rupees(mrp))
		}
	}
	return nil
}

// jsonParam is a JSON column to write: nil keeps the stored value.
func jsonParam[T any](v []T) any {
	if v == nil {
		return nil
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func (s *Service) Create(ctx context.Context, bizID string, in Input) (*Product, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	if err := in.checkMRP(deref(in.MRP)); err != nil {
		return nil, err
	}
	images, _ := json.Marshal(orEmpty(in.Images))

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var id string
	err = tx.QueryRow(ctx, `insert into products
		(business_id, name, description, category, price, reseller_price, compare_price, sku, images, in_stock, stock_qty, trending,
		 details, size_chart, hsn, gst_rate, options, mrp, origin_country, manufacturer, kind, price_kind, price_unit, ask)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10,$11,coalesce($12,false),coalesce($13::jsonb,'[]'),coalesce($14,''),coalesce($15,''),coalesce($16,-1),
		 coalesce($17::jsonb,'[]'),coalesce($18,0),coalesce($19,''),coalesce($20,''),$21,$22,coalesce($23,''),coalesce($24::jsonb,'[]'))
		returning id`,
		bizID, in.Name, in.Description, in.Category, in.Price, in.ResellerPrice, in.ComparePrice, in.Sku,
		string(images), in.stocked(), in.qty(), in.Trending, jsonParam(in.Details), in.SizeChart, in.HSN, in.GstRate,
		jsonParam(in.Options), in.MRP, in.OriginCountry, in.Manufacturer,
		in.Kind, in.PriceKind, in.PriceUnit, jsonParam(in.Ask)).Scan(&id)
	if err != nil {
		return nil, err
	}
	if err := writeVariants(ctx, tx, id, in.Variants, false); err != nil {
		return nil, err
	}
	if err := widenSells(ctx, tx, bizID, in.Kind); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	audit.Target(ctx, id, in.Name)
	return s.Get(ctx, bizID, id)
}

// logged are the product fields whose change the shop's activity log keeps.
var logged = []string{"name", "price", "comparePrice", "resellerPrice", "stockQty", "inStock", "sku", "description", "category",
	"images", "variants", "options", "details", "trending", "mrp", "hsn", "gstRate", "kind", "priceKind", "priceUnit", "ask",
	"sizeChart", "originCountry", "manufacturer"}

func (s *Service) Update(ctx context.Context, bizID, id string, in Input) (*Product, error) {
	was, err := s.Get(ctx, bizID, id)
	if err != nil {
		return nil, err
	}
	// an edit that does not say what the item is (a stock sheet, an older
	// client) keeps what it was
	in.defaults(was.Kind, was.PriceKind)
	if err := in.validate(); err != nil {
		return nil, err
	}
	mrp := was.MRP
	if in.MRP != nil {
		mrp = *in.MRP
	}
	if err := in.checkMRP(mrp); err != nil {
		return nil, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	// an explicit toggle wins; a given count decides (0 = out); neither keeps it
	ct, err := tx.Exec(ctx, `update products set name=$3, description=$4, category=$5, price=$6, reseller_price=$7,
		compare_price=$8, sku=$9, images=coalesce($10::jsonb, images),
		in_stock = coalesce($11, case when $12::int is null then in_stock else $12::int <> 0 end),
		stock_qty = case when $22 = 'service' then -1 else coalesce($12::int, stock_qty) end,
		trending=coalesce($13, trending), details=coalesce($14::jsonb, details), size_chart=coalesce($15, size_chart),
		hsn=coalesce($16, hsn), gst_rate=coalesce($17, gst_rate), options=coalesce($18::jsonb, options),
		mrp=coalesce($19, mrp), origin_country=coalesce($20, origin_country), manufacturer=coalesce($21, manufacturer),
		kind=$22, price_kind=$23, price_unit=coalesce($24, price_unit), ask=coalesce($25::jsonb, ask),
		rev=rev+1, updated_at=now()
		where id=$1 and business_id=$2 and active and ($26::int is null or rev=$26) and ($27::int is null or $12::int is null or stock_qty=$27)`,
		id, bizID, in.Name, in.Description, in.Category, in.Price, in.ResellerPrice, in.ComparePrice, in.Sku,
		jsonParam(in.Images), in.InStock, qtyParam(in.StockQty), in.Trending,
		jsonParam(in.Details), in.SizeChart, in.HSN, in.GstRate, jsonParam(in.Options),
		in.MRP, in.OriginCountry, in.Manufacturer,
		in.Kind, in.PriceKind, in.PriceUnit, jsonParam(in.Ask), in.Rev, in.StockWas)
	if err != nil {
		return nil, err
	}
	if ct.RowsAffected() == 0 {
		tx.Rollback(ctx) // release before reading on the pool
		return nil, s.overtaken(ctx, bizID, id, in)
	}
	if in.Variants != nil {
		if err := variantsSold(ctx, tx, id, in.Variants); err != nil {
			return nil, err
		}
		if err := writeVariants(ctx, tx, id, in.Variants, true); err != nil {
			return nil, err
		}
	}
	if err := widenSells(ctx, tx, bizID, in.Kind); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	p, err := s.Get(ctx, bizID, id)
	if err != nil {
		return nil, err
	}
	audit.Target(ctx, id, p.Name)
	audit.Changes(ctx, was, p, logged...)
	if !was.InStock && p.InStock {
		s.notifyWaitlist(bizID, id)
	}
	return p, nil
}

// overtaken says why an edit found nothing to write: the item is gone, someone
// saved it first, or an order took stock meanwhile.
func (s *Service) overtaken(ctx context.Context, bizID, id string, in Input) error {
	now, err := s.Get(ctx, bizID, id)
	if err != nil {
		return err
	}
	if in.Rev != nil && *in.Rev != now.Rev {
		return httpx.Changed(audit.LastBy(ctx, s.pool, bizID, id) + " changed this while you were editing it")
	}
	return stockMoved("", now.StockQty)
}

func stockMoved(option string, now int) error {
	what := "the stock"
	if option != "" {
		what = "the stock of " + option
	}
	if now < 0 {
		return httpx.Changed(what + " is no longer counted. Check it and save again")
	}
	return httpx.Changed(fmt.Sprintf("%s moved while you were here: %d left now. Check it and save again", what, now))
}

// variantsSold refuses new counts typed over ones that have moved since. The
// rows stay locked, so an order placing itself right now waits for the edit.
func variantsSold(ctx context.Context, tx pgx.Tx, productID string, variants []Variant) error {
	was := map[string]int{}
	for _, v := range variants {
		if v.ID != "" && v.StockQty != nil && v.StockWas != nil {
			was[v.ID] = *v.StockWas
		}
	}
	if len(was) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `select id::text, name, stock_qty from product_variants where product_id=$1 order by id for update`, productID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var moved error
	for rows.Next() {
		var id, name string
		var now int
		if err := rows.Scan(&id, &name, &now); err != nil {
			return err
		}
		if n, ok := was[id]; ok && n != now && moved == nil {
			moved = stockMoved(name, now)
		}
	}
	return cmp.Or(rows.Err(), moved)
}

// SetStock updates the in-stock toggle and, when qty is given, the counted
// quantity. Restocking from zero releases the back-in-stock waitlist. was is
// the count they typed over (nil = not checked, see Input.StockWas).
func (s *Service) SetStock(ctx context.Context, bizID, id string, inStock *bool, qty, was *int) error {
	var wasInStock bool
	var name string
	var oldQty, nowQty int
	err := s.pool.QueryRow(ctx, `select `+SellableSQL+`, name, stock_qty from products p where id=$1 and business_id=$2 and active`,
		id, bizID).Scan(&wasInStock, &name, &oldQty)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if qty != nil && (*qty < Untracked || *qty > maxStock) {
		return errors.New("stock can be up to 10 lakh pieces")
	}
	var nowInStock bool
	// switching a sold-out counted product back on without a count means the
	// seller manages it by the toggle now; a count of 0 would refuse every order
	err = s.pool.QueryRow(ctx, `update products p set
		stock_qty = case when $4 is true and $3::int is null and stock_qty = 0 then -1 else coalesce($3, stock_qty) end,
		in_stock = coalesce($4, case when coalesce($3, stock_qty) = 0 then false
			when $3 > 0 and stock_qty = 0 then true -- sold out and restocked
			else in_stock end),
		updated_at = now()
		where id=$1 and business_id=$2 and active and ($5::int is null or $3::int is null or stock_qty=$5)
		returning stock_qty, `+SellableSQL, id, bizID, qty, inStock, was).Scan(&nowQty, &nowInStock)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.overtaken(ctx, bizID, id, Input{})
	}
	if err != nil {
		return err
	}
	audit.Target(ctx, id, name)
	audit.Changes(ctx, httpx.M{"stockQty": oldQty, "inStock": wasInStock}, httpx.M{"stockQty": nowQty, "inStock": nowInStock}, "stockQty", "inStock")
	if inStock != nil && *inStock && !nowInStock {
		return errors.New("every option is sold out: open the product and add stock to one of them")
	}
	if !wasInStock && nowInStock {
		s.notifyWaitlist(bizID, id)
	}
	return nil
}

// LowStock lists tracked products at or below a threshold, so the seller
// restocks before the storefront sells something they cannot ship.
func (s *Service) LowStock(ctx context.Context, bizID string, threshold int) ([]Product, error) {
	return s.query(ctx, `p.business_id = $1 and p.active and p.kind = 'product' and p.stock_qty between 0 and $2`,
		"p.stock_qty asc", bizID, threshold)
}

func (s *Service) SetTrending(ctx context.Context, bizID, id string, trending bool) error {
	return s.named(ctx, id, s.pool.QueryRow(ctx, `update products set trending=$3, updated_at=now()
		where id=$1 and business_id=$2 and active returning name`, id, bizID, trending))
}

// named finishes a one-row write that returns the product's name: none = not
// found, otherwise the log says which product it was.
func (s *Service) named(ctx context.Context, id string, row pgx.Row) error {
	var name string
	if err := row.Scan(&name); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	audit.Target(ctx, id, name)
	return nil
}

func (s *Service) Delete(ctx context.Context, bizID, id string) error {
	return s.named(ctx, id, s.pool.QueryRow(ctx, `update products set active=false, updated_at=now()
		where id=$1 and business_id=$2 and active returning name`, id, bizID))
}

func (s *Service) Get(ctx context.Context, bizID, id string) (*Product, error) {
	products, err := s.query(ctx, `p.id = $2 and p.business_id = $1 and p.active`, sortOrders["newest"], bizID, id)
	if err != nil {
		return nil, err
	}
	if len(products) == 0 {
		return nil, ErrNotFound
	}
	return &products[0], nil
}

// SellableSQL is whether a buyer can order p: the seller has it switched on
// and, when it comes in options, at least one of them is left.
const SellableSQL = `(p.in_stock and not coalesce((select bool_and(not v.in_stock)
	from product_variants v where v.product_id = p.id), false))`

// Filter drives both the seller catalog and the public storefront grid.
type Filter struct {
	Search      string
	Category    string
	Kind        string // product | service; anything else = both
	Trending    bool
	InStockOnly bool
	MinPrice    int // paise
	MaxPrice    int // paise, 0 = no ceiling
	Sort        string
	Limit       int // 0 = no paging
	Offset      int
}

// FilterFrom reads the shared catalog query params (seller list + storefront grid).
// Prices arrive in rupees from the buyer's slider and are stored as paise.
func FilterFrom(q url.Values) Filter {
	rupees := func(key string) int {
		n, _ := strconv.Atoi(q.Get(key))
		return min(max(n, 0), httpx.MaxMoney/100) * 100
	}
	return Filter{
		Search:      q.Get("search"),
		Category:    q.Get("category"),
		Kind:        q.Get("kind"),
		Trending:    q.Get("trending") == "true",
		InStockOnly: q.Get("inStock") == "true",
		MinPrice:    rupees("minPrice"),
		MaxPrice:    rupees("maxPrice"),
		Sort:        q.Get("sort"),
	}
}

// the id settles ties: without it, products at the same price move between
// pages, so a buyer sees one twice and never sees another
var sortOrders = map[string]string{
	"priceAsc":  "p.price asc, p.id",
	"priceDesc": "p.price desc, p.id",
	"name":      "p.name asc, p.id",
	"newest":    "p.created_at desc, p.id",
	"featured":  "p.trending desc, p.created_at desc, p.id",
}

func (f Filter) where(bizID string) (string, []any) {
	where := "p.business_id = $1 and p.active"
	args := []any{bizID}
	if f.Search != "" {
		args = append(args, httpx.Contains(f.Search))
		where += fmt.Sprintf(" and (p.name ilike $%d or p.category ilike $%d or p.description ilike $%d)", len(args), len(args), len(args))
	}
	if f.Category != "" {
		args = append(args, f.Category)
		where += fmt.Sprintf(" and p.category = $%d", len(args))
	}
	if f.Kind == KindProduct || f.Kind == KindService {
		args = append(args, f.Kind)
		where += fmt.Sprintf(" and p.kind = $%d", len(args))
	}
	if f.MinPrice > 0 {
		args = append(args, f.MinPrice)
		where += fmt.Sprintf(" and p.price >= $%d", len(args))
	}
	if f.MaxPrice > 0 {
		args = append(args, f.MaxPrice)
		where += fmt.Sprintf(" and p.price <= $%d", len(args))
	}
	if f.Trending {
		where += " and p.trending"
	}
	if f.InStockOnly {
		where += " and " + SellableSQL
	}
	return where, args
}

func (s *Service) List(ctx context.Context, bizID string, f Filter) ([]Product, error) {
	where, args := f.where(bizID)
	order, ok := sortOrders[f.Sort]
	if !ok {
		order = sortOrders["newest"]
	}
	if f.Limit > 0 {
		args = append(args, f.Limit, f.Offset)
		order += fmt.Sprintf(" limit $%d offset $%d", len(args)-1, len(args))
	}
	return s.query(ctx, where, order, args...)
}

// Count is the total behind a filtered page, for storefront pagination.
func (s *Service) Count(ctx context.Context, bizID string, f Filter) (int, error) {
	where, args := f.where(bizID)
	var n int
	err := s.pool.QueryRow(ctx, `select count(*) from products p where `+where, args...).Scan(&n)
	return n, err
}

func (s *Service) query(ctx context.Context, where, order string, args ...any) ([]Product, error) {
	rows, err := s.pool.Query(ctx, `select p.id, p.name, p.description, p.category, p.price, p.reseller_price,
		p.compare_price, p.sku, p.images, `+SellableSQL+`, p.stock_qty, p.trending, p.active, p.created_at,
		p.details, p.size_chart, p.hsn, p.gst_rate, p.options, p.mrp, p.origin_country, p.manufacturer,
		p.kind, p.price_kind, p.price_unit, p.ask, p.rev,
		coalesce(jsonb_agg(jsonb_build_object('id', v.id, 'name', v.name, 'options', v.options, 'price', v.price,
			'sku', v.sku, 'inStock', v.in_stock, 'stockQty', v.stock_qty) order by v.position, v.name)
			filter (where v.id is not null), '[]')
		from products p left join product_variants v on v.product_id = p.id
		where `+where+` group by p.id order by `+order, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Product
	for rows.Next() {
		var p Product
		var images, variants, details, options, ask []byte
		var createdAt time.Time
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &p.Category, &p.Price, &p.ResellerPrice,
			&p.ComparePrice, &p.Sku, &images, &p.InStock, &p.StockQty, &p.Trending, &p.Active, &createdAt,
			&details, &p.SizeChart, &p.HSN, &p.GstRate, &options, &p.MRP, &p.OriginCountry, &p.Manufacturer,
			&p.Kind, &p.PriceKind, &p.PriceUnit, &ask, &p.Rev,
			&variants); err != nil {
			return nil, err
		}
		p.Ask = []Question{}
		json.Unmarshal(ask, &p.Ask)
		json.Unmarshal(images, &p.Images)
		json.Unmarshal(details, &p.Details)
		json.Unmarshal(options, &p.Options)
		json.Unmarshal(variants, &p.Variants)
		p.settleOptions()
		p.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		out = append(out, p)
	}
	return out, rows.Err()
}

// BulkResult reports what an import did, so re-uploading a stock sheet is
// legible rather than mysterious.
type BulkResult struct {
	Created int `json:"created"`
	Updated int `json:"updated"`
}

// Bulk imports products, matching on SKU: a row whose SKU already exists
// updates that product instead of duplicating it, which makes a re-uploaded
// inventory sheet a stock update rather than a mess.
func (s *Service) Bulk(ctx context.Context, bizID string, inputs []Input) (BulkResult, error) {
	var res BulkResult
	defer func() { audit.Note(ctx, "created", res.Created); audit.Note(ctx, "updated", res.Updated) }()
	one := audit.Quiet(ctx) // the log gets one line for the lot
	if len(inputs) > maxImport {
		return res, fmt.Errorf("import up to %d products at a time", maxImport)
	}
	// every row is validated before any row is written: a 200-row sheet with a
	// typo on row 150 must be rejected whole, not half-imported
	for i, in := range inputs {
		err := in.validate()
		if err == nil && in.Sku != "" && in.MRP == nil {
			var mrp int // of the product this row will update, if any
			s.pool.QueryRow(ctx, `select mrp from products where business_id=$1 and sku=$2 and active`, bizID, in.Sku).Scan(&mrp)
			err = in.checkMRP(mrp)
		}
		if err != nil {
			return res, fmt.Errorf("row %d: %w", i+1, err)
		}
	}
	for i, in := range inputs {
		if in.Sku != "" {
			var id string
			err := s.pool.QueryRow(ctx, `select id from products where business_id=$1 and sku=$2 and active`,
				bizID, in.Sku).Scan(&id)
			if err == nil {
				if _, err := s.Update(one, bizID, id, in); err != nil {
					return res, fmt.Errorf("row %d: %w", i+1, err)
				}
				res.Updated++
				continue
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return res, err
			}
		}
		if _, err := s.Create(one, bizID, in); err != nil {
			return res, fmt.Errorf("row %d: %w", i+1, err)
		}
		res.Created++
	}
	return res, nil
}

// ResolveLine prices an order line from the live catalog; reseller buyers get
// the reseller price when one is set.
func (s *Service) ResolveLine(ctx context.Context, q DB, bizID, productID, variantID string, qty int, segment string) (Line, error) {
	if qty < 1 {
		qty = 1
	}
	var l Line
	if !httpx.ValidID(productID) {
		return l, ErrNotFound
	}
	if variantID != "" && !httpx.ValidID(variantID) {
		return l, errors.New("variant not found")
	}
	var price, resellerPrice int
	var active, inStock, hasOptions bool
	var kind string
	err := q.QueryRow(ctx, `select name, price, reseller_price, active, in_stock, kind,
		exists(select 1 from product_variants v where v.product_id = p.id) from products p
		where id=$1 and business_id=$2`, productID, bizID).Scan(&l.Name, &price, &resellerPrice, &active, &inStock, &kind, &hasOptions)
	if errors.Is(err, pgx.ErrNoRows) {
		return l, ErrNotFound
	}
	if err != nil {
		return l, err
	}
	if !active { // deleted while it sat in a cart: named, so the buyer knows what to take out
		return l, fmt.Errorf("%s is no longer sold", l.Name)
	}
	// every catalog line on its way into an order passes through here
	// (storefront, link, manual order, draft, chat): a service has no fixed
	// bill and nothing to ship, so it stops here whatever sent it
	if kind == KindService {
		return l, fmt.Errorf("%s is a service. It is booked by enquiry, not ordered", l.Name)
	}
	if !inStock {
		return l, fmt.Errorf("%s is out of stock", l.Name)
	}
	// without one the parcel has no size on it, and it would be billed at the
	// base price even when every option costs more
	if hasOptions && variantID == "" {
		return l, fmt.Errorf("choose a size or option for %s", l.Name)
	}
	variantPrice := 0
	if variantID != "" {
		var vName string
		var vPrice int
		var vInStock bool
		err := q.QueryRow(ctx, `select name, price, in_stock from product_variants where id=$1 and product_id=$2`,
			variantID, productID).Scan(&vName, &vPrice, &vInStock)
		if err != nil {
			return l, errors.New("variant not found")
		}
		if !vInStock {
			return l, fmt.Errorf("%s (%s) is out of stock", l.Name, vName)
		}
		l.Variant = vName
		variantPrice = vPrice
	}
	l.ProductID = productID
	l.VariantID = variantID
	l.Qty = qty
	l.Price = linePrice(price, resellerPrice, variantPrice, segment)
	return l, nil
}

// linePrice is what a buyer pays for one unit: a reseller pays the reseller
// price when the seller set one; everyone else, and a reseller without one,
// pays the variant's own price when it has one, else the product price.
func linePrice(price, resellerPrice, variantPrice int, segment string) int {
	if segment == "reseller" && resellerPrice > 0 {
		return resellerPrice
	}
	if variantPrice > 0 {
		return variantPrice
	}
	return price
}

// db is satisfied by both *pgxpool.Pool and pgx.Tx, so stock moves can run
// inside the order transaction or on their own.
// DB is a pool or a transaction. Code running inside a transaction must pass
// the transaction: asking the pool for a second connection while holding one
// deadlocks once every connection is held by a request doing the same.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// stockTarget picks the row a line draws from: a variant that carries its own
// counted stock, otherwise the product. Keeps one line from decrementing twice.
func stockTarget(ctx context.Context, conn DB, l Line) (table, id string) {
	if l.VariantID != "" {
		var tracked bool
		if err := conn.QueryRow(ctx, `select stock_qty >= 0 from product_variants where id=$1`,
			l.VariantID).Scan(&tracked); err == nil && tracked {
			return "product_variants", l.VariantID
		}
	}
	return "products", l.ProductID
}

// Reserve draws down counted stock for an order. Untracked rows (-1) pass
// through untouched; a tracked row short of the quantity fails the order rather
// than selling something the seller cannot ship.
func Reserve(ctx context.Context, conn DB, lines []Line) error {
	for _, l := range lines {
		if l.ProductID == "" {
			continue // custom line, nothing in the catalog to draw from
		}
		table, id := stockTarget(ctx, conn, l)
		ct, err := conn.Exec(ctx, `update `+table+` set
			stock_qty = case when stock_qty < 0 then stock_qty else stock_qty - $2 end,
			in_stock = case when stock_qty >= 0 and stock_qty - $2 <= 0 then false else in_stock end
			where id = $1 and (stock_qty < 0 or stock_qty >= $2)`, id, l.Qty)
		if err != nil {
			return err
		}
		if ct.RowsAffected() == 0 {
			if err := Short(ctx, conn, []Line{l}); err != nil {
				return err
			}
			return fmt.Errorf("%s is out of stock", l.Name)
		}
	}
	return nil
}

// Short names the first line counted stock cannot cover, and how many are
// left of it: someone asking for 5 of the last 3 can still buy 3.
func Short(ctx context.Context, conn DB, lines []Line) error {
	for _, l := range lines {
		if l.ProductID == "" {
			continue
		}
		table, id := stockTarget(ctx, conn, l)
		var left int
		if err := conn.QueryRow(ctx, `select stock_qty from `+table+` where id=$1`, id).Scan(&left); err != nil {
			return err
		}
		if left < 0 || left >= l.Qty {
			continue
		}
		name := l.Name
		if l.Variant != "" {
			name += " (" + l.Variant + ")"
		}
		if left == 0 {
			return fmt.Errorf("%s is out of stock", name)
		}
		return fmt.Errorf("only %d of %s left", left, name)
	}
	return nil
}

// Release puts stock back when an order is cancelled or comes back RTO.
func Release(ctx context.Context, conn DB, lines []Line) error {
	for _, l := range lines {
		if l.ProductID == "" {
			continue
		}
		table, id := stockTarget(ctx, conn, l)
		if _, err := conn.Exec(ctx, `update `+table+` set
			stock_qty = case when stock_qty < 0 then stock_qty else stock_qty + $2 end,
			in_stock = case when stock_qty = 0 then true else in_stock end -- more were left: the seller switched it off
			where id = $1`, id, l.Qty); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) AddWaitlist(ctx context.Context, bizID, productID, phone string) error {
	// a buyer told about an earlier restock who asks again waits again
	ct, err := s.pool.Exec(ctx, `insert into waitlist (business_id, product_id, phone)
		select $1, id, $3 from products where id=$2 and business_id=$1 and active
		on conflict (product_id, phone) do update set notified_at = null`, bizID, productID, phone)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// notifyWaitlist tells everyone waiting that a product is back. That is
// marketing, so it goes from the seller's own WhatsApp (notify.Offer); buyers
// that cannot reach are handed to the seller in one alert, to message by hand.
func (s *Service) notifyWaitlist(bizID, productID string) {
	s.notify.Async("waitlist", func() error {
		ctx := context.Background()
		var name, bizName string
		if err := s.pool.QueryRow(ctx, `select p.name, b.name from products p join businesses b on b.id = p.business_id
			where p.id=$1 and p.business_id=$2`, productID, bizID).Scan(&name, &bizName); err != nil {
			return err
		}
		rows, err := s.pool.Query(ctx, `select id, phone from waitlist where product_id=$1 and notified_at is null`, productID)
		if err != nil {
			return err
		}
		defer rows.Close()
		type entry struct{ id, phone string }
		var entries []entry
		for rows.Next() {
			var e entry
			if err := rows.Scan(&e.id, &e.phone); err != nil {
				return err
			}
			entries = append(entries, e)
		}
		msg := fmt.Sprintf("%s is back in stock at %s! Reply to order before it sells out.", name, bizName)
		var byHand []string
		for _, e := range entries {
			// claimed one by one: two people restocking at once must not message
			// a buyer twice, and a restart loses at most the one in hand
			ct, err := s.pool.Exec(ctx, `update waitlist set notified_at=now() where id=$1 and notified_at is null`, e.id)
			if err != nil || ct.RowsAffected() == 0 {
				continue
			}
			err = s.notify.Offer(ctx, notify.Offer{BusinessID: bizID, Phone: e.phone, Text: msg})
			if notify.OfferStops(err) {
				byHand = append(byHand, e.phone)
			} else if err != nil {
				// still waiting; the next restock tries again
				s.pool.Exec(ctx, `update waitlist set notified_at=null where id=$1`, e.id)
			}
		}
		if len(byHand) > 0 {
			s.alerts.Seller(bizID, alert.Alert{Kind: "waitlist", Title: "Back in stock · " + name,
				Body: waitlistNote(name, byHand), Path: "/app/products"})
		}
		return nil
	})
}

// waitlistNote asks the seller to message the buyers who were waiting.
func waitlistNote(product string, phones []string) string {
	const shown = 10
	list := strings.Join(phones[:min(len(phones), shown)], ", ")
	if len(phones) > shown {
		list += fmt.Sprintf(" and %d more", len(phones)-shown)
	}
	who := "1 buyer"
	if len(phones) > 1 {
		who = fmt.Sprintf("%d buyers", len(phones))
	}
	return fmt.Sprintf("%s asked to hear when %s is back: %s. Message them on WhatsApp.", who, product, list)
}

// variantRow is one variant as the write statement reads it.
type variantRow struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Options  []string `json:"options"`
	Position int      `json:"position"`
	Price    int      `json:"price"`
	Sku      string   `json:"sku"`
	InStock  *bool    `json:"in_stock"`
	Qty      any      `json:"qty"` // nil keeps the counted stock
}

// writeVariants stores a product's variants in two statements, however many
// there are. A row whose id this product already owns is updated in place, so
// ids survive an edit (share links and order lines point at them); any other
// row is inserted with a fresh id, so a client can never reach another
// product's variant by sending its id. prune drops the owned rows the edit
// left out.
func writeVariants(ctx context.Context, tx pgx.Tx, productID string, variants []Variant, prune bool) error {
	rows := make([]variantRow, len(variants))
	for i, v := range variants {
		if strings.TrimSpace(v.Name) == "" {
			return errors.New("variant name is required")
		}
		rows[i] = variantRow{ID: v.ID, Name: v.Name, Options: orEmpty(v.Options), Position: i, Price: v.Price,
			Sku: v.Sku, InStock: v.InStock, Qty: qtyParam(v.StockQty)}
	}
	payload, _ := json.Marshal(rows)
	if prune {
		if _, err := tx.Exec(ctx, `delete from product_variants v where v.product_id = $1 and not exists (
			select 1 from jsonb_to_recordset($2::jsonb) as x(id text) where x.id = v.id::text)`, productID, string(payload)); err != nil {
			return err
		}
	}
	if len(rows) == 0 {
		return nil
	}
	// a new row starts untracked unless a count is given; an existing one keeps
	// its count unless the payload names one (the edit form sends only changes)
	_, err := tx.Exec(ctx, `with x as (
			select * from jsonb_to_recordset($2::jsonb) as x(id text, name text, options jsonb, position int, price int,
				sku text, in_stock boolean, qty int)
		), upd as (
			update product_variants v set name = x.name, options = x.options, position = x.position, price = x.price, sku = x.sku,
				in_stock = coalesce(x.in_stock, case when x.qty is null then v.in_stock else x.qty <> 0 end),
				stock_qty = coalesce(x.qty, v.stock_qty)
			from x where v.product_id = $1 and v.id::text = x.id
			returning v.id::text as id
		)
		insert into product_variants (product_id, name, options, position, price, sku, in_stock, stock_qty)
		select $1, x.name, x.options, x.position, x.price, x.sku, coalesce(x.in_stock, coalesce(x.qty, -1) <> 0), coalesce(x.qty, -1)
		from x where x.id = '' or x.id not in (select id from upd)`, productID, string(payload))
	return err
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
