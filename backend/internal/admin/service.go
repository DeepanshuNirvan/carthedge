package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"carthedge/internal/cache"
	"carthedge/internal/config"
	"carthedge/internal/httpx"
	"carthedge/internal/invoice"
	"carthedge/internal/middleware"
	"carthedge/internal/notify"
	"carthedge/internal/payment"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
)

var ErrBadLogin = errors.New("invalid email or password")

type Service struct {
	pool   *pgxpool.Pool
	rdb    *redis.Client
	cfg    *config.Config
	notify *notify.Notifier
	// cancelAutopay stops a seller's Razorpay mandate when the admin moves
	// them to another plan (plan package; set at boot)
	cancelAutopay func(ctx context.Context, bizID string) error
}

// SetAutopayCanceller wires plan billing in without an import cycle.
func (s *Service) SetAutopayCanceller(fn func(ctx context.Context, bizID string) error) {
	s.cancelAutopay = fn
}

func NewService(pool *pgxpool.Pool, rdb *redis.Client, cfg *config.Config, n *notify.Notifier) *Service {
	return &Service{pool: pool, rdb: rdb, cfg: cfg, notify: n}
}

type Session struct {
	AccessToken string `json:"accessToken"`
	Name        string `json:"name"`
	Email       string `json:"email"`
}

var (
	ErrLoginLocked = errors.New("too many wrong passwords for this email. Wait 15 minutes")
	// ErrDefaultPassword: the seeded admin login (0006_admin.sql) is public, so
	// production refuses it until it is changed
	ErrDefaultPassword = errors.New("the default admin password is disabled in production. Set a new one first (docs/GO-LIVE.md, step 1)")
)

const seedAdminEmail, seedAdminPassword = "admin@carthedge.in", "Admin@123"

func (s *Service) Login(ctx context.Context, email, password string) (*Session, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	failKey := "auth:adminFails:" + email
	if !cache.LoginTry(ctx, s.rdb, failKey) {
		return nil, ErrLoginLocked
	}
	var id, name, hash string
	err := s.pool.QueryRow(ctx, `select id, name, password_hash from admins where lower(email)=$1`, email).Scan(&id, &name, &hash)
	if err != nil || bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return nil, ErrBadLogin
	}
	s.rdb.Del(ctx, failKey)
	if s.cfg.Env == "production" && email == seedAdminEmail && password == seedAdminPassword {
		return nil, ErrDefaultPassword
	}
	token, err := s.adminToken(id)
	if err != nil {
		return nil, err
	}
	return &Session{AccessToken: token, Name: name, Email: email}, nil
}

func (s *Service) adminToken(id string) (string, error) {
	now := time.Now()
	return jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": id, "role": "admin", "iat": now.Unix(), "exp": now.Add(s.cfg.AccessTTL).Unix(),
	}).SignedString([]byte(s.cfg.JWTSecret))
}

// ChangePassword sets a new admin password and signs out every other session
// of that admin; the token returned keeps this one signed in.
func (s *Service) ChangePassword(ctx context.Context, adminID, current, next string) (string, error) {
	var hash string
	if err := s.pool.QueryRow(ctx, `select password_hash from admins where id=$1`, adminID).Scan(&hash); err != nil {
		return "", errors.New("admin not found")
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(current)) != nil {
		return "", errors.New("current password is incorrect")
	}
	if len(next) < 8 || len(next) > 72 {
		return "", errors.New("new password must be 8 to 72 characters")
	}
	if next == seedAdminPassword {
		return "", errors.New("choose a password other than the default one")
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(next), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	if _, err = s.pool.Exec(ctx, `update admins set password_hash=$2 where id=$1`, adminID, string(newHash)); err != nil {
		return "", err
	}
	s.rdb.Set(ctx, middleware.RevokedKey("admin:"+adminID), time.Now().UnixMilli(), s.cfg.AccessTTL)
	return s.adminToken(adminID)
}

// Overview aggregates the platform health numbers for the admin dashboard.
func (s *Service) Overview(ctx context.Context) (httpx.M, error) {
	out := httpx.M{}
	err := s.pool.QueryRow(ctx, `select
		count(*),
		count(*) filter (where status = 'suspended'),
		count(*) filter (where created_at > now() - interval '30 days')
		from businesses where status not in ('deleted','purged')`).Scan(ptr(out, "totalBusinesses"), ptr(out, "suspended"), ptr(out, "newLast30Days"))
	if err != nil {
		return nil, err
	}
	err = s.pool.QueryRow(ctx, `select
		count(*) filter (where s.status = 'trial' and ends_at > now()),
		count(*) filter (where s.status in ('active','cancelled') and ends_at > now()),
		count(*) filter (where ends_at <= now()),
		coalesce(sum(coalesce(custom_price, p.price_monthly)
			+ case when s.wa_addon and s.custom_price is null and not p.capabilities ? 'waManaged' then $1 else 0 end)
			filter (where s.status = 'active' and ends_at > now()), 0)
		from subscriptions s join plans p on p.id = s.plan_id
		join businesses b on b.id = s.business_id and b.status not in ('deleted','purged')`, payment.WhatsAppAddon).Scan(
		ptr(out, "trials"), ptr(out, "paying"), ptr(out, "expired"), ptr(out, "mrr"))
	if err != nil {
		return nil, err
	}
	err = s.pool.QueryRow(ctx, `select count(*), coalesce(sum(total), 0),
		count(*) filter (where created_at > now() - interval '30 days'),
		coalesce(sum(total) filter (where created_at > now() - interval '30 days'), 0)
		from orders where status not in ('cancelled')`).Scan(
		ptr(out, "totalOrders"), ptr(out, "gmv"), ptr(out, "ordersLast30Days"), ptr(out, "gmvLast30Days"))
	if err != nil {
		return nil, err
	}
	err = s.pool.QueryRow(ctx, `select coalesce(sum(amount), 0),
		coalesce(sum(amount) filter (where created_at > date_trunc('month', now() at time zone 'Asia/Kolkata') at time zone 'Asia/Kolkata'), 0)
		from payments where kind in ('subscription','topup') and status = 'paid'`).Scan(
		ptr(out, "revenueTotal"), ptr(out, "revenueThisMonth"))
	if err != nil {
		return nil, err
	}
	var open int
	if err := s.pool.QueryRow(ctx, `select count(*) from plan_requests where status = 'open'`).Scan(&open); err != nil {
		return nil, err
	}
	out["openPlanRequests"] = open
	var enquiries int
	if err := s.pool.QueryRow(ctx, `select count(*) from contact_messages where status = 'open'`).Scan(&enquiries); err != nil {
		return nil, err
	}
	out["openEnquiries"] = enquiries
	return out, nil
}

// ptr scans a query column straight into a map entry.
func ptr(m httpx.M, key string) *int64 {
	v := new(int64)
	m[key] = v
	return v
}

type BusinessRow struct {
	ID        string `json:"id"`
	Code      string `json:"code"`
	Name      string `json:"name"`
	OwnerName string `json:"ownerName"`
	Email     string `json:"email"`
	Phone     string `json:"phone"`
	City      string `json:"city"`
	Status    string `json:"status"`
	PlanCode  string `json:"planCode"`
	SubStatus string `json:"subscriptionStatus"`
	EndsAt    string `json:"subscriptionEndsAt"`
	Orders    int    `json:"ordersCount"`
	CreatedAt string `json:"createdAt"`
}

func (s *Service) Businesses(ctx context.Context, search, status string, limit, offset int) ([]BusinessRow, int, error) {
	where := "true"
	args := []any{}
	if search != "" {
		args = append(args, httpx.Contains(search))
		where += " and (b.name ilike $1 or b.email ilike $1 or b.code ilike $1 or b.phone ilike $1 or b.instagram ilike $1)"
	}
	if status != "" {
		args = append(args, status)
		where += fmt.Sprintf(" and b.status = $%d", len(args))
	} else if search == "" {
		where += " and b.status not in ('deleted','purged')" // the same businesses the overview counts
	}
	var total int
	if err := s.pool.QueryRow(ctx, `select count(*) from businesses b where `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`select b.id, b.code, b.name, b.owner_name, b.email, b.phone, b.city, b.status,
		coalesce(p.code, ''), coalesce(s.status, ''), coalesce(to_char(s.ends_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
		(select count(*) from orders o where o.business_id = b.id), b.created_at
		from businesses b
		left join subscriptions s on s.business_id = b.id
		left join plans p on p.id = s.plan_id
		where `+where+` order by b.created_at desc, b.id limit $%d offset $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []BusinessRow{}
	for rows.Next() {
		var b BusinessRow
		var createdAt time.Time
		if err := rows.Scan(&b.ID, &b.Code, &b.Name, &b.OwnerName, &b.Email, &b.Phone, &b.City, &b.Status,
			&b.PlanCode, &b.SubStatus, &b.EndsAt, &b.Orders, &createdAt); err != nil {
			return nil, 0, err
		}
		b.CreatedAt = createdAt.Format(time.RFC3339)
		out = append(out, b)
	}
	return out, total, rows.Err()
}

func (s *Service) BusinessDetail(ctx context.Context, id string) (httpx.M, error) {
	out := httpx.M{}
	var name, code, owner, email, phone, whatsapp, instagram, city, state, status, gstin string
	var createdAt time.Time
	err := s.pool.QueryRow(ctx, `select name, code, owner_name, email, phone, whatsapp, instagram, city, state, status, gstin, created_at
		from businesses where id=$1`, id).Scan(&name, &code, &owner, &email, &phone, &whatsapp, &instagram, &city, &state, &status, &gstin, &createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errors.New("business not found")
	}
	if err != nil {
		return nil, err
	}
	out["business"] = httpx.M{"id": id, "name": name, "code": code, "ownerName": owner, "email": email,
		"phone": phone, "whatsapp": whatsapp, "instagram": instagram, "city": city, "state": state,
		"status": status, "gstin": gstin, "createdAt": createdAt.Format(time.RFC3339)}

	var planCode, planName, subStatus string
	var customPrice *int
	var endsAt time.Time
	err = s.pool.QueryRow(ctx, `select p.code, p.name, s.status, s.custom_price, s.ends_at
		from subscriptions s join plans p on p.id = s.plan_id where s.business_id=$1`, id).Scan(
		&planCode, &planName, &subStatus, &customPrice, &endsAt)
	if err == nil {
		sub := httpx.M{"planCode": planCode, "planName": planName, "status": subStatus, "endsAt": endsAt.Format(time.RFC3339)}
		if customPrice != nil {
			sub["customPrice"] = *customPrice
		}
		out["subscription"] = sub
	}

	usage := httpx.M{}
	err = s.pool.QueryRow(ctx, `select
		(select count(*) from orders where business_id=$1),
		(select coalesce(sum(total),0) from orders where business_id=$1 and status not in ('cancelled')),
		(select count(*) from orders where business_id=$1 and created_at > now() - interval '30 days'),
		(select count(*) from products where business_id=$1 and active),
		(select count(*) from customers where business_id=$1)`, id).Scan(
		ptr(usage, "ordersTotal"), ptr(usage, "gmv"), ptr(usage, "ordersLast30Days"), ptr(usage, "products"), ptr(usage, "customers"))
	if err != nil {
		return nil, err
	}
	out["usage"] = usage
	if ai, err := s.AIUsage(ctx, 30, id); err == nil {
		out["aiUsage"] = ai
	}
	if audit, err := s.Audit(ctx, id, 20); err == nil {
		out["audit"] = audit
	}
	return out, nil
}

func (s *Service) SetBusinessStatus(ctx context.Context, id, status string) error {
	if status != "active" && status != "suspended" {
		return errors.New("status must be active or suspended")
	}
	// "active" on a seller-deleted account restores it; a purged one is gone.
	// A deleted one cannot be suspended: it is closed already, and only
	// "deleted" is erased when its grace period ends
	ct, err := s.pool.Exec(ctx, `update businesses set status=$2,
		deleted_at = case when $2 = 'active' then null else deleted_at end, updated_at=now()
		where id=$1 and status <> 'purged' and (status <> 'deleted' or $2 = 'active')`, id, status)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return errors.New("business not found, or its owner has deleted it")
	}
	s.rdb.Del(ctx, "sub:"+id) // suspension takes effect immediately, not after cache TTL
	// nobody is charged every month for a store they cannot open
	if status == "suspended" && s.cancelAutopay != nil {
		if err := s.cancelAutopay(ctx, id); err != nil {
			return errors.New("suspended, but their autopay is still on: Razorpay did not answer. Suspend again in a minute")
		}
	}
	return nil
}

// AssignPlan lets the admin move a business to any plan, set a negotiated
// price and optionally extend the subscription (customPrice nil clears it).
func (s *Service) AssignPlan(ctx context.Context, bizID, planCode string, customPrice *int, extendDays int) error {
	if extendDays < 0 || extendDays > 730 {
		return errors.New("extendDays must be between 0 and 730")
	}
	if customPrice != nil && (*customPrice < 0 || *customPrice > httpx.MaxMoney) {
		return errors.New("the monthly price must be between ₹0 and ₹2 crore")
	}
	var current string
	var price int
	err := s.pool.QueryRow(ctx, `select o.code, coalesce(s.custom_price, o.price_monthly) from subscriptions s join plans o on o.id = s.plan_id
		where s.business_id=$1 and exists (select 1 from plans where code=$2 and active)`, bizID, planCode).Scan(&current, &price)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	// an autopay mandate goes on charging the plan and the price it was made
	// for, so it stops first: if Razorpay does not answer, nothing has changed
	if err == nil && s.cancelAutopay != nil && (current != planCode || customPrice != nil && *customPrice != price) {
		if err := s.cancelAutopay(ctx, bizID); err != nil {
			return err
		}
	}
	// a different plan is a new quota period; extending the same one is not.
	// Extending the same plan (a free month) keeps its negotiated price unless
	// a new one is given, and keeps a trial a trial.
	ct, err := s.pool.Exec(ctx, `update subscriptions set
		plan_id = (select id from plans where code=$2 and active),
		starts_at = case when plan_id = (select id from plans where code=$2) then starts_at else now() end,
		chats_used = case when plan_id = (select id from plans where code=$2) then chats_used else 0 end,
		chats_over = case when plan_id = (select id from plans where code=$2) then chats_over else 0 end,
		order_quota = case when plan_id = (select id from plans where code=$2) then order_quota end,
		ai_chats = case when plan_id = (select id from plans where code=$2) then ai_chats end,
		past_over_orders = case when plan_id = (select id from plans where code=$2) then past_over_orders else 0 end,
		past_over_fee = case when plan_id = (select id from plans where code=$2) then past_over_fee else 0 end,
		custom_price = case when $3::int is not null then $3::int
			when plan_id = (select id from plans where code=$2) then custom_price end,
		status = case when status = 'trial' and plan_id = (select id from plans where code=$2) then 'trial' else 'active' end,
		ends_at = greatest(ends_at, now()) + make_interval(days => $4),
		updated_at = now()
		where business_id = $1`, bizID, planCode, customPrice, extendDays)
	if err != nil {
		return errors.New("plan not found")
	}
	if ct.RowsAffected() == 0 {
		return errors.New("subscription not found")
	}
	s.rdb.Del(ctx, "sub:"+bizID)
	return nil
}

// Capabilities are the entitlements a plan can grant. The admin picks from this
// list; the API gates every paid route against it.
// waManaged: the seller's own WhatsApp number on CartHedge's Meta billing
// (through the WhatsApp partner) instead of their own card.
var Capabilities = []string{"ai", "aiReply", "broadcasts", "offers", "invoices", "courier", "waitlist", "recovery", "waManaged"}

// maxSeats keeps a typing slip from selling a thousand logins.
const maxSeats = 200

type PlanInput struct {
	Code         string   `json:"code"`
	Name         string   `json:"name"`
	PriceMonthly int      `json:"priceMonthly"`
	OrderQuota   int      `json:"orderQuota"`
	PerOrderFee  int      `json:"perOrderFee"`
	Features     []string `json:"features"`     // marketing bullets for the pricing page
	Capabilities []string `json:"capabilities"` // enforced entitlements
	IsCustom     bool     `json:"isCustom"`
	Active       *bool    `json:"active"`
	// AIChats is the buyer chats a period includes (0 = no cap); omitted on an
	// update keeps the stored one, so an older client never lifts the cap
	AIChats *int `json:"aiChats"`
	// logins the plan includes (admins count the owner); omitted the same way
	AdminSeats *int `json:"adminSeats"`
	StaffSeats *int `json:"staffSeats"`
}

func (in *PlanInput) validate() error {
	in.Code, in.Name = strings.TrimSpace(in.Code), strings.TrimSpace(in.Name)
	if in.Code == "" || in.Name == "" {
		return errors.New("code and name are required")
	}
	if in.PriceMonthly < 0 || in.OrderQuota < 0 || in.PerOrderFee < 0 || (in.AIChats != nil && *in.AIChats < 0) {
		return errors.New("amounts cannot be negative")
	}
	if max(in.PriceMonthly, in.OrderQuota, in.PerOrderFee) > httpx.MaxMoney || (in.AIChats != nil && *in.AIChats > httpx.MaxMoney) {
		return errors.New("that amount is too large")
	}
	if in.AdminSeats != nil && (*in.AdminSeats < 1 || *in.AdminSeats > maxSeats) || in.StaffSeats != nil && (*in.StaffSeats < 0 || *in.StaffSeats > maxSeats) {
		return fmt.Errorf("a plan has 1 to %d admin logins and up to %d helpers", maxSeats, maxSeats)
	}
	for _, c := range in.Capabilities {
		if !slices.Contains(Capabilities, c) {
			return fmt.Errorf("unknown capability %q", c)
		}
	}
	return nil
}

func (s *Service) Plans(ctx context.Context) ([]httpx.M, error) {
	rows, err := s.pool.Query(ctx, `select p.id, p.code, p.name, p.price_monthly, p.order_quota, p.per_order_fee,
		p.features, p.capabilities, p.is_custom, p.active, p.ai_chats, p.admin_seats, p.staff_seats,
		(select count(*) from subscriptions s where s.plan_id = p.id and s.ends_at > now())
		from plans p order by p.is_custom, p.price_monthly`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []httpx.M{}
	for rows.Next() {
		var id, code, name string
		var price, quota, fee, aiChats, adminSeats, staffSeats, subs int
		var features, capabilities []byte
		var isCustom, active bool
		if err := rows.Scan(&id, &code, &name, &price, &quota, &fee, &features, &capabilities, &isCustom, &active, &aiChats, &adminSeats, &staffSeats, &subs); err != nil {
			return nil, err
		}
		var feats, caps []string
		json.Unmarshal(features, &feats)
		json.Unmarshal(capabilities, &caps)
		out = append(out, httpx.M{"id": id, "code": code, "name": name, "priceMonthly": price,
			"orderQuota": quota, "perOrderFee": fee, "features": feats, "capabilities": caps,
			"isCustom": isCustom, "active": active, "aiChats": aiChats, "adminSeats": adminSeats, "staffSeats": staffSeats,
			"activeSubscriptions": subs})
	}
	return out, rows.Err()
}

func (s *Service) CreatePlan(ctx context.Context, in PlanInput) error {
	if err := in.validate(); err != nil {
		return err
	}
	features, _ := json.Marshal(orEmpty(in.Features))
	caps, _ := json.Marshal(orEmpty(in.Capabilities))
	aiChats := 0
	if in.AIChats != nil {
		aiChats = *in.AIChats
	}
	_, err := s.pool.Exec(ctx, `insert into plans (code, name, price_monthly, order_quota, per_order_fee, features, capabilities, is_custom, ai_chats, active, admin_seats, staff_seats)
		values ($1,$2,$3,$4,$5,$6::jsonb,$7::jsonb,$8,$9,$10,coalesce($11, 1),coalesce($12, 0))`, in.Code, in.Name, in.PriceMonthly, in.OrderQuota,
		in.PerOrderFee, string(features), string(caps), in.IsCustom, aiChats, in.Active == nil || *in.Active, in.AdminSeats, in.StaffSeats)
	if err != nil {
		return errors.New("plan code already exists")
	}
	return nil
}

func (s *Service) UpdatePlan(ctx context.Context, id string, in PlanInput) error {
	if err := in.validate(); err != nil {
		return err
	}
	features, _ := json.Marshal(orEmpty(in.Features))
	caps, _ := json.Marshal(orEmpty(in.Capabilities))
	active := in.Active == nil || *in.Active
	ct, err := s.pool.Exec(ctx, `update plans set code=$2, name=$3, price_monthly=$4, order_quota=$5,
		per_order_fee=$6, features=$7::jsonb, capabilities=$8::jsonb, is_custom=$9, active=$10,
		ai_chats=coalesce($11, ai_chats), admin_seats=coalesce($12, admin_seats), staff_seats=coalesce($13, staff_seats) where id=$1`,
		id, in.Code, in.Name, in.PriceMonthly, in.OrderQuota, in.PerOrderFee, string(features), string(caps), in.IsCustom, active, in.AIChats, in.AdminSeats, in.StaffSeats)
	if err != nil {
		return errors.New("plan code already exists")
	}
	if ct.RowsAffected() == 0 {
		return errors.New("plan not found")
	}
	// price, quota and entitlements are cached per business — drop them all
	s.dropAccessCache(ctx, id)
	return nil
}

// dropAccessCache clears the cached plan gate for everyone on a plan, so an
// admin edit takes effect now instead of after the TTL.
func (s *Service) dropAccessCache(ctx context.Context, planID string) {
	rows, err := s.pool.Query(ctx, `select business_id from subscriptions where plan_id = $1`, planID)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var bizID string
		if rows.Scan(&bizID) == nil {
			s.rdb.Del(ctx, "sub:"+bizID)
		}
	}
}

func (s *Service) PlanRequests(ctx context.Context, status string, limit, offset int) ([]httpx.M, error) {
	where := "true"
	args := []any{}
	if status != "" {
		args = append(args, status)
		where = "r.status = $1"
	}
	args = append(args, limit, offset)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`select r.id, r.business_id, b.name, b.email, b.phone,
		r.message, r.expected_orders, r.status, r.admin_note, r.created_at
		from plan_requests r join businesses b on b.id = r.business_id
		where `+where+` order by r.created_at desc, r.id limit $%d offset $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []httpx.M{}
	for rows.Next() {
		var id, bizID, name, email, phone, message, reqStatus, note string
		var expected int
		var createdAt time.Time
		if err := rows.Scan(&id, &bizID, &name, &email, &phone, &message, &expected, &reqStatus, &note, &createdAt); err != nil {
			return nil, err
		}
		out = append(out, httpx.M{"id": id, "businessId": bizID, "businessName": name, "email": email,
			"phone": phone, "message": message, "expectedOrders": expected, "status": reqStatus,
			"adminNote": note, "createdAt": createdAt.Format(time.RFC3339)})
	}
	return out, rows.Err()
}

func (s *Service) UpdatePlanRequest(ctx context.Context, id, status, note string) error {
	if status != "open" && status != "contacted" && status != "closed" {
		return errors.New("status must be open, contacted or closed")
	}
	ct, err := s.pool.Exec(ctx, `update plan_requests set status=$2, admin_note=$3, updated_at=now() where id=$1`, id, status, note)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return errors.New("request not found")
	}
	return nil
}

func (s *Service) Payments(ctx context.Context, limit, offset int) ([]httpx.M, error) {
	rows, err := s.pool.Query(ctx, `select p.id, b.name, b.code, p.amount, p.status, p.razorpay_order_id,
		coalesce(pl.name || ' plan', p.notes->'lines'->0->>'description', p.notes->>'planCode', ''), p.created_at, coalesce(i.number, ''), coalesce((p.notes->>'autopay')::boolean, false)
		from payments p join businesses b on b.id = p.business_id
		left join platform_invoices i on i.payment_id = p.id
		left join plans pl on pl.code = p.notes->>'planCode'
		where p.kind in ('subscription','topup') order by p.created_at desc, p.id limit $1 offset $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []httpx.M{}
	for rows.Next() {
		var id, name, code, status, rzpID, paidFor, invoiceNumber string
		var amount int
		var createdAt time.Time
		var autopay bool
		if err := rows.Scan(&id, &name, &code, &amount, &status, &rzpID, &paidFor, &createdAt, &invoiceNumber, &autopay); err != nil {
			return nil, err
		}
		out = append(out, httpx.M{"id": id, "businessName": name, "businessCode": code, "amount": amount,
			"status": status, "razorpayOrderId": rzpID, "paidFor": paidFor, "createdAt": createdAt.Format(time.RFC3339),
			"invoiceNumber": invoiceNumber, "autopay": autopay})
	}
	return out, rows.Err()
}

// ContactInput is a marketing-site enquiry: a sales lead, so it is stored and
// mailed rather than handed to the visitor's mail client.
type ContactInput struct {
	Name     string `json:"name"`
	Business string `json:"business"`
	Email    string `json:"email"`
	Phone    string `json:"phone"`
	Message  string `json:"message"`
}

func (s *Service) CreateContactMessage(ctx context.Context, in ContactInput) error {
	in.Name, in.Message = strings.TrimSpace(in.Name), strings.TrimSpace(in.Message)
	if len(in.Name) < 2 || len(in.Message) < 10 {
		return errors.New("name and a short message are required")
	}
	in.Business = strings.TrimSpace(in.Business)
	if len([]rune(in.Name)) > 100 || len([]rune(in.Business)) > 120 || len([]rune(in.Message)) > 3000 || len(in.Email) > 254 {
		return errors.New("that is too long: keep the name under 100 letters and the message under 3,000")
	}
	if !httpx.ValidEmail(in.Email) {
		return errors.New("a valid email is required")
	}
	if in.Phone != "" {
		phone, ok := httpx.NormalizePhone(in.Phone)
		if !ok {
			return errors.New("phone number is not valid")
		}
		in.Phone = phone
	}
	if _, err := s.pool.Exec(ctx, `insert into contact_messages (name, business, email, phone, message)
		values ($1,$2,$3,$4,$5)`, in.Name, in.Business, in.Email, in.Phone, in.Message); err != nil {
		return err
	}
	// a lead is worth an inbox ping, but the row is the source of truth
	if to := s.cfg.AdminEmail; to != "" {
		s.notify.Async("contactMessage", func() error {
			return s.notify.Email(to, "New CartHedge enquiry: "+in.Name,
				fmt.Sprintf("Name: %s\nBusiness: %s\nEmail: %s\nPhone: %s\n\n%s",
					in.Name, in.Business, in.Email, in.Phone, in.Message))
		})
	}
	return nil
}

func (s *Service) ContactMessages(ctx context.Context, status string, limit, offset int) ([]httpx.M, error) {
	where := "true"
	args := []any{}
	if status != "" {
		args = append(args, status)
		where = "status = $1"
	}
	args = append(args, limit, offset)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`select id, name, business, email, phone, message, status, admin_note, created_at
		from contact_messages where `+where+` order by created_at desc, id limit $%d offset $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []httpx.M{}
	for rows.Next() {
		var id, name, business, email, phone, message, msgStatus, note string
		var createdAt time.Time
		if err := rows.Scan(&id, &name, &business, &email, &phone, &message, &msgStatus, &note, &createdAt); err != nil {
			return nil, err
		}
		out = append(out, httpx.M{"id": id, "name": name, "business": business, "email": email, "phone": phone,
			"message": message, "status": msgStatus, "adminNote": note, "createdAt": createdAt.Format(time.RFC3339)})
	}
	return out, rows.Err()
}

func (s *Service) UpdateContactMessage(ctx context.Context, id, status, note string) error {
	if status != "open" && status != "contacted" && status != "closed" {
		return errors.New("status must be open, contacted or closed")
	}
	ct, err := s.pool.Exec(ctx, `update contact_messages set status=$2, admin_note=$3, updated_at=now() where id=$1`,
		id, status, note)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return errors.New("message not found")
	}
	return nil
}

// Settings returns all site_settings rows as {key: value}.
func (s *Service) Settings(ctx context.Context) (httpx.M, error) {
	rows, err := s.pool.Query(ctx, `select key, value from site_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := httpx.M{}
	for rows.Next() {
		var key string
		var value json.RawMessage
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		out[key] = value
	}
	return out, rows.Err()
}

func (s *Service) UpdateSettings(ctx context.Context, settings map[string]json.RawMessage) error {
	// CartHedge's own invoice identity must be right before invoices use it.
	// Checked first: a save that is refused publishes nothing
	if value, ok := settings["billing"]; ok {
		var b invoice.BillingProfile
		if err := json.Unmarshal(value, &b); err != nil {
			return errors.New("billing profile has the wrong shape")
		}
		if err := b.Validate(); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for key, value := range settings {
			if _, err := tx.Exec(ctx, `insert into site_settings (key, value) values ($1, $2::jsonb)
				on conflict (key) do update set value = $2::jsonb, updated_at = now()`, key, string(value)); err != nil {
				return err
			}
		}
		return nil
	})
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
