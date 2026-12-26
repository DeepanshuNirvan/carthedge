package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"carthedge/internal/cache"
	"carthedge/internal/config"
	"carthedge/internal/httpx"
	"carthedge/internal/middleware"
	"carthedge/internal/notify"
	"carthedge/internal/otp"
	"carthedge/internal/secure"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrEmailTaken  = errors.New("email already registered")
	ErrBadLogin    = errors.New("invalid email or password")
	ErrSuspended   = errors.New("account suspended, contact support")
	ErrBadRefresh  = errors.New("invalid refresh token")
	ErrBadReset    = errors.New("invalid or expired reset token")
	ErrTaken       = errors.New("already registered") // wrapped with the field name
	ErrUnverified  = errors.New("verify your mobile number first")
	ErrTrialLimit  = errors.New("too many trials started from this network today. Contact sales")
	ErrLoginLocked = errors.New("too many wrong passwords for this email. Wait 15 minutes or reset your password")
	// ErrDefaultPassword: the seeded demo login, refused in production until changed
	ErrDefaultPassword = errors.New("this account still has its default password. Reset it with Forgot password")
)

// the demo seller from migration 0005, whose password is public
const seedSellerEmail, seedSellerPassword = "demo@carthedge.in", "Demo@123"

// signupScope namespaces the seller signup OTP away from the per-store buyer
// OTPs, which are keyed by business code.
const signupScope = "signup"

// trialsPerIPPerDay bounds trial farming from one machine. Generous enough for
// a shared office or a café, tight enough that scripting it is pointless.
const trialsPerIPPerDay = 3

type Service struct {
	pool   *pgxpool.Pool
	rdb    *redis.Client
	cfg    *config.Config
	notify *notify.Notifier
	otp    *otp.Service
	log    *slog.Logger
	// onDelete runs when a seller deletes their account (billing stops
	// autopay); set at boot to avoid an import cycle
	onDelete func(ctx context.Context, bizID string)
	// deleteFiles removes a purged store's uploaded photos
	deleteFiles func(ctx context.Context, code string) error
}

// SetFilePurger wires storage in, so a purged account leaves no photos behind.
func (s *Service) SetFilePurger(fn func(ctx context.Context, code string) error) { s.deleteFiles = fn }

// SetDeleteHook lets billing react to an account being deleted.
func (s *Service) SetDeleteHook(fn func(ctx context.Context, bizID string)) { s.onDelete = fn }

func NewService(pool *pgxpool.Pool, rdb *redis.Client, cfg *config.Config, n *notify.Notifier, otpSvc *otp.Service, log *slog.Logger) *Service {
	return &Service{pool: pool, rdb: rdb, cfg: cfg, notify: n, otp: otpSvc, log: log}
}

type RegisterInput struct {
	BusinessName string `json:"businessName"`
	OwnerName    string `json:"ownerName"`
	Email        string `json:"email"`
	Phone        string `json:"phone"`
	Password     string `json:"password"`
	WhatsApp     string `json:"whatsapp"`
	Instagram    string `json:"instagram"`
	Address      string `json:"address"`
	City         string `json:"city"`
	State        string `json:"state"`
	Pincode      string `json:"pincode"`
	Gstin        string `json:"gstin"`
	UpiID        string `json:"upiId"`
	// StoreCode is the seller's chosen public URL segment (/s/<storeCode>).
	// Empty falls back to a slug of the business name — but only if that is free.
	StoreCode string `json:"storeCode"`
	// PhoneToken is issued by VerifySignupOtp and proves the mobile is reachable
	// by whoever is claiming the trial.
	PhoneToken string `json:"phoneToken"`
	// Sells is what the business offers: products (default) | services | both
	Sells string `json:"sells"`
}

type Tokens struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
}

type Session struct {
	Tokens
	BusinessID   string `json:"businessId"`
	BusinessCode string `json:"businessCode"`
	BusinessName string `json:"businessName"`
	TrialEndsAt  string `json:"trialEndsAt,omitempty"`
}

// SendSignupOtp starts mobile verification for a new seller. Numbers already on
// a business are rejected here so the SMS is never spent and the seller is told
// to log in instead.
func (s *Service) SendSignupOtp(ctx context.Context, phone, email string) error {
	var exists bool
	if err := s.pool.QueryRow(ctx, `select exists(select 1 from businesses where phone = $1)`, phone).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("this mobile number %w. Log in instead", ErrTaken)
	}
	// the email they typed is the fallback when WhatsApp cannot deliver the code
	return s.otp.Send(ctx, signupScope, phone, email)
}

// VerifySignupOtp exchanges the code for a token that Register consumes.
func (s *Service) VerifySignupOtp(ctx context.Context, phone, code string) (string, error) {
	return s.otp.Verify(ctx, signupScope, phone, code)
}

// Register onboards a business, generates its unique code and starts the trial.
// Identity is proven (verified mobile) and unique (email/phone/WhatsApp/Instagram)
// before a trial is issued — see 0012_identity_and_upi.sql.
func (s *Service) Register(ctx context.Context, in RegisterInput, clientIP string) (*Session, error) {
	// checked here, burned only once the business exists — a duplicate email
	// must not cost the seller their verification and force a second SMS
	if !s.otp.Valid(ctx, signupScope, in.Phone, in.PhoneToken) {
		return nil, ErrUnverified
	}
	if !s.trialSlotAvailable(ctx, clientIP) {
		return nil, ErrTrialLimit
	}
	// the seller's public URL — settled before anything is written, and never
	// silently altered to dodge a collision
	code, err := s.resolveStoreCode(ctx, in.StoreCode, in.BusinessName)
	if err != nil {
		return nil, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}

	// read before the transaction: a pool query while holding its connection
	// can deadlock the pool under load
	// a mobile that already had an account (since deleted) had its trial
	trialUsed := s.trialUsed(ctx, in.Phone)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var bizID string
	err = tx.QueryRow(ctx, `insert into businesses
		(code, name, owner_name, email, email_normalized, phone, phone_verified_at, password_hash,
		 whatsapp, instagram, address, city, state, pincode, gstin, upi_id, sells)
		values ($1,$2,$3,$4,$5,$6,now(),$7,$8,$9,$10,$11,$12,$13,$14,$15,$16) returning id`,
		code, in.BusinessName, in.OwnerName, strings.ToLower(in.Email), httpx.NormalizeEmail(in.Email),
		in.Phone, string(hash), in.WhatsApp, in.Instagram, in.Address, in.City, in.State,
		in.Pincode, in.Gstin, in.UpiID, in.Sells).Scan(&bizID)
	if err != nil {
		// someone claimed the same code between the check and the insert
		if strings.Contains(err.Error(), "businesses_code_key") {
			return nil, ErrCodeTaken
		}
		if field, dup := httpx.DuplicateField(err); dup {
			if field == "email" {
				return nil, ErrEmailTaken
			}
			return nil, fmt.Errorf("this %s is %w to another business", field, ErrTaken)
		}
		return nil, err
	}

	trialEnds, subStatus := time.Now().AddDate(0, 0, s.cfg.TrialDays), "trial"
	if trialUsed {
		trialEnds, subStatus = time.Now(), "expired"
	}
	if _, err := tx.Exec(ctx, `insert into subscriptions (business_id, plan_id, status, ends_at, order_quota, ai_chats)
		select $1, id, $4, $2, nullif($5::int, 0), nullif($6::int, 0) from plans where code = $3`,
		bizID, trialEnds, s.cfg.TrialPlanCode, subStatus, s.cfg.TrialOrders, s.cfg.TrialAIChats); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	s.otp.Consume(ctx, signupScope, in.Phone, in.PhoneToken)
	s.recordTrial(ctx, clientIP)

	welcome := fmt.Sprintf("Your store %s is live: %s/s/%s\nYour %d-day free trial has started.", in.BusinessName, s.cfg.PublicBaseURL, code, s.cfg.TrialDays)
	if trialUsed {
		welcome = fmt.Sprintf("Your store %s is ready. This mobile number already had its free trial, so choose a plan to open the store: %s/app/billing", in.BusinessName, s.cfg.PublicBaseURL)
	}
	s.notify.Async("welcome", func() error {
		return s.notify.Email(in.Email, "Welcome to CartHedge", fmt.Sprintf("Hi %s,\n\n%s\n\nCartHedge", in.OwnerName, welcome))
	})

	tokens, err := s.issueTokens(ctx, bizID, code)
	if err != nil {
		return nil, err
	}
	return &Session{Tokens: *tokens, BusinessID: bizID, BusinessCode: code, BusinessName: in.BusinessName, TrialEndsAt: trialEnds.Format(time.RFC3339)}, nil
}

func (s *Service) Login(ctx context.Context, email, password string) (*Session, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	failKey := "auth:fails:" + email
	if !cache.LoginTry(ctx, s.rdb, failKey) {
		return nil, ErrLoginLocked
	}
	var bizID, code, name, hash, status string
	err := s.pool.QueryRow(ctx, `select id, code, name, password_hash, status from businesses where email = $1`,
		email).Scan(&bizID, &code, &name, &hash, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrBadLogin
	}
	if err != nil {
		return nil, err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return nil, ErrBadLogin
	}
	s.rdb.Del(ctx, failKey)
	if s.cfg.Env == "production" && email == seedSellerEmail && password == seedSellerPassword {
		// the demo login is printed in the repo and its migration
		return nil, ErrDefaultPassword
	}
	// a deleted account may still sign in during its grace period, to restore it
	if status == "suspended" {
		return nil, ErrSuspended
	}
	if status != "active" && status != "deleted" {
		return nil, ErrBadLogin
	}
	tokens, err := s.issueTokens(ctx, bizID, code)
	if err != nil {
		return nil, err
	}
	return &Session{Tokens: *tokens, BusinessID: bizID, BusinessCode: code, BusinessName: name}, nil
}

// refreshGrace keeps a used refresh token alive a little longer: two tabs opened
// together both send it, and a phone that loses the answer sends it again.
// Refusing the second one signed the seller out.
const refreshGrace = time.Minute

// Refresh issues a new token pair and retires the refresh token it was given.
func (s *Service) Refresh(ctx context.Context, refreshToken string) (*Tokens, error) {
	key := "auth:refresh:" + refreshToken
	val, err := s.rdb.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return nil, ErrBadRefresh
	}
	if err != nil {
		return nil, err // the store being down is not a reason to sign anyone out
	}
	// only ever shortens its life, so using it again does not extend the grace
	if err := s.rdb.ExpireLT(ctx, key, refreshGrace).Err(); err != nil {
		return nil, err
	}
	parts := strings.SplitN(val, "|", 3)
	if len(parts) < 2 {
		return nil, ErrBadRefresh
	}
	bizID, code := parts[0], parts[1]
	var issued int64 // tokens minted before this field existed count as oldest
	if len(parts) == 3 {
		issued, _ = strconv.ParseInt(parts[2], 10, 64)
	}
	// a password reset ends every session that started before it
	if revoked, err := s.rdb.Get(ctx, middleware.RevokedKey(bizID)).Int64(); err == nil && issued < revoked {
		return nil, ErrBadRefresh
	}
	// the same gate as Login: a suspended (or purged) account stops renewing
	// its session instead of living on through refreshes
	// (a database blip is not a reason to sign everyone out: only a real answer refuses)
	var status string
	err = s.pool.QueryRow(ctx, `select status from businesses where id=$1`, bizID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && status != "active" && status != "deleted") {
		return nil, ErrBadRefresh
	}
	return s.issueTokens(ctx, bizID, code)
}

func (s *Service) Logout(ctx context.Context, refreshToken string) {
	s.rdb.Del(ctx, "auth:refresh:"+refreshToken)
}

func (s *Service) ForgotPassword(ctx context.Context, email string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	var ownerName string
	err := s.pool.QueryRow(ctx, `select owner_name from businesses where email = $1`, email).Scan(&ownerName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // don't reveal whether the email exists
	}
	if err != nil {
		return err
	}
	// one reset email a minute per address: the per-IP limit alone let anyone
	// with a few IPs flood a seller's inbox (and our sender reputation)
	if ok, err := s.rdb.SetNX(ctx, "auth:resetSent:"+email, "1", time.Minute).Result(); err == nil && !ok {
		return nil
	}
	token := secure.Hex(24)
	if err := s.rdb.Set(ctx, "auth:reset:"+token, email, 30*time.Minute).Err(); err != nil {
		return err
	}
	link := s.cfg.PublicBaseURL + "/reset-password?token=" + token
	s.notify.Async("passwordReset", func() error {
		return s.notify.Email(email, "Reset your CartHedge password",
			fmt.Sprintf("Hi %s,\n\nReset your password here (valid 30 minutes):\n%s\n\nCartHedge", ownerName, link))
	})
	return nil
}

func (s *Service) ResetPassword(ctx context.Context, token, password string) error {
	email, err := s.rdb.Get(ctx, "auth:reset:"+token).Result()
	if err != nil {
		return ErrBadReset
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	var bizID string
	err = s.pool.QueryRow(ctx, `update businesses set password_hash = $1, updated_at = now() where email = $2 returning id`,
		string(hash), email).Scan(&bizID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrBadReset
	}
	if err != nil {
		return err
	}
	// a seller locked out by wrong guesses gets straight back in with the new one
	s.rdb.Del(ctx, "auth:reset:"+token, "auth:fails:"+email)
	// whoever held the old password may also hold a live session
	s.rdb.Set(ctx, middleware.RevokedKey(bizID), time.Now().UnixMilli(), s.cfg.RefreshTTL)
	s.pool.Exec(ctx, `delete from push_subscriptions where business_id=$1`, bizID)
	return nil
}

func (s *Service) issueTokens(ctx context.Context, bizID, code string) (*Tokens, error) {
	now := time.Now()
	claims := jwt.MapClaims{
		"sub": bizID,
		"biz": code,
		"iat": now.Unix(),
		"exp": now.Add(s.cfg.AccessTTL).Unix(),
	}
	access, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(s.cfg.JWTSecret))
	if err != nil {
		return nil, err
	}
	refresh := secure.Hex(32)
	session := bizID + "|" + code + "|" + strconv.FormatInt(now.UnixMilli(), 10)
	if err := s.rdb.Set(ctx, "auth:refresh:"+refresh, session, s.cfg.RefreshTTL).Err(); err != nil {
		return nil, err
	}
	return &Tokens{AccessToken: access, RefreshToken: refresh}, nil
}

// trialSlotAvailable / recordTrial cap how many free trials one network can open
// in a day. The unique-identity indexes stop the same person reusing a phone or
// handle; this stops them cycling through fresh ones from the same machine.
// Checked before the write and counted after it, so failed attempts (a duplicate
// email, say) never consume a real seller's allowance.
func (s *Service) trialSlotAvailable(ctx context.Context, clientIP string) bool {
	if clientIP == "" {
		return true
	}
	n, err := s.rdb.Get(ctx, trialIPKey(clientIP)).Int()
	if err != nil {
		return true // no key yet, or Redis blinked — never fail a real signup
	}
	return n < trialsPerIPPerDay
}

func (s *Service) recordTrial(ctx context.Context, clientIP string) {
	if clientIP == "" {
		return
	}
	cache.Count(ctx, s.rdb, trialIPKey(clientIP), 24*time.Hour)
}

func trialIPKey(clientIP string) string { return "trial:ip:" + clientIP }
