package auth

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"carthedge/internal/audit"
	"carthedge/internal/cache"
	"carthedge/internal/middleware"
	"carthedge/internal/secure"
	"carthedge/internal/team"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
)

// A login is one row in login_sessions per person and device slot. Helpers have
// one slot; the owner and their admins have two, a phone and a computer
// (middleware.DeviceSlot). Signing in
// writes the slot's row, so whoever held it is out on their next request, and
// two logins in the same moment leave exactly one.
const slotOne = "one"

var (
	errElsewhere = middleware.SignedOut{Code: "signedInElsewhere", Msg: "This login was just used on another device, so you were signed out here"}
	errSignedOut = middleware.SignedOut{Code: "signedOut", Msg: "You were signed out. Log in again"}
	errPaused    = middleware.SignedOut{Code: "loginPaused", Msg: "The shop owner paused this login. Ask them to open it again"}
	errNoSeat    = middleware.SignedOut{Code: "loginPaused", Msg: "The shop's plan has fewer logins now, so this one is paused. Ask the shop owner"}
	errClosed    = middleware.SignedOut{Code: "loginPaused", Msg: "This shop's account is closed right now. Ask the shop owner"}
)

// Client is the device a login comes from.
type Client struct {
	IP, UserAgent, Slot string // Slot is phone or computer
}

func clientOf(r *http.Request) Client {
	return Client{IP: middleware.ClientIP(r), UserAgent: r.UserAgent(), Slot: middleware.DeviceSlot(r)}
}

func (c Client) slot(admin bool) string {
	if !admin {
		return slotOne
	}
	return c.Slot
}

// login is a person signing in or signed in: whose shop, who, which login.
type login struct {
	bizID, code, shop string
	person            *middleware.Person // SessionID and Slot name the row
}

// open puts a login in its slot, which signs out whoever was there.
func (s *Service) open(ctx context.Context, l login, c Client) (*Session, error) {
	l.person.Slot = c.slot(l.person.Admin())
	person := l.person.ID(l.bizID)
	if err := s.pool.QueryRow(ctx, `insert into login_sessions (person, slot, id, business_id, device, ip)
		values ($1, $2, gen_random_uuid(), $3, $4, $5) on conflict (person, slot) do update set id=excluded.id,
		device=excluded.device, ip=excluded.ip, created_at=now(), last_seen_at=now() returning id::text`,
		person, l.person.Slot, l.bizID, middleware.Device(c.UserAgent), c.IP).Scan(&l.person.SessionID); err != nil {
		return nil, err
	}
	tokens, err := s.issueTokens(ctx, l)
	if err != nil {
		return nil, err
	}
	return &Session{Tokens: *tokens, BusinessID: l.bizID, BusinessCode: l.code, BusinessName: l.shop, Person: l.person}, nil
}

// kick makes the app on that person's open devices look at its login again,
// so the one that lost its slot says so at once.
func (s *Service) kick(ctx context.Context, bizID, person string) {
	if s.onAccess != nil {
		s.onAccess(ctx, bizID, person)
	}
}

// Check is the middleware's look at a login, on every request. An owner's login
// from before team logins has no sessionID; it goes on until they sign in on
// another device of its kind.
// ponytail: one lookup by primary key per request (about 0.2 ms, the database
// is on the same machine) instead of a cache, so removing someone, a changed
// switch or a second device counts on the very next click. Cache it for a few
// seconds if the database ever moves away.
func (s *Service) Check(ctx context.Context, bizID, staffID, sessionID, slot string) (*middleware.Person, error) {
	var id *string
	var stale bool
	p := &middleware.Person{Name: middleware.OwnerName, Role: "owner", Perms: middleware.Perms}
	if staffID == "" {
		// a slot the owner logged out of has no device, and is nobody's
		err := s.pool.QueryRow(ctx, `select case when device <> '' then id::text end, last_seen_at < now() - interval '5 minutes' from login_sessions
			where person=$1 and slot=$2`, bizID, slot).Scan(&id, &stale)
		if errors.Is(err, pgx.ErrNoRows) {
			if sessionID == "" {
				return p, nil // from before team logins, and nobody has signed in since
			}
			return nil, errSignedOut
		}
		if err != nil {
			return nil, err
		}
	} else {
		var err error
		if p, id, stale, err = s.helper(ctx, bizID, staffID, slot); err != nil {
			return nil, err
		}
	}
	switch {
	case id == nil:
		return nil, errSignedOut
	case *id != sessionID:
		return nil, errElsewhere
	}
	p.SessionID, p.Slot = sessionID, slot
	if stale {
		s.pool.Exec(ctx, `update login_sessions set last_seen_at=now() where person=$1 and slot=$2 and id=$3`, p.ID(bizID), slot, sessionID)
	}
	return p, nil
}

// helper reads someone's login as it is now, with the id in their slot (nil
// when signed out). A login that is closed comes back as a SignedOut saying why.
func (s *Service) helper(ctx context.Context, bizID, staffID, slot string) (p *middleware.Person, sessionID *string, stale bool, err error) {
	p = &middleware.Person{StaffID: staffID}
	var status string
	var paused, over bool
	err = s.pool.QueryRow(ctx, `select s.name, s.role, s.perms, s.hide_phones, s.paused, `+team.OverSQL+`, b.status,
		l.id::text, coalesce(l.last_seen_at < now() - interval '5 minutes', false)
		from staff s join businesses b on b.id = s.business_id `+team.PlanJoin+`
		left join login_sessions l on l.person = s.id and l.slot = $3
		where s.id=$1 and s.business_id=$2`, staffID, bizID, slot).
		Scan(&p.Name, &p.Role, &p.Perms, &p.HidePhones, &paused, &over, &status, &sessionID, &stale)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, nil, false, errSignedOut
	case err != nil:
		return nil, nil, false, err
	case status != "active":
		return nil, nil, false, errClosed
	case paused:
		return nil, nil, false, errPaused
	case over:
		return nil, nil, false, errNoSeat
	}
	return p, sessionID, stale, nil
}

func (s *Service) issueTokens(ctx context.Context, l login) (*Tokens, error) {
	now := time.Now()
	p := l.person
	claims := jwt.MapClaims{"sub": l.bizID, "biz": l.code, "iat": now.Unix(), "exp": now.Add(s.cfg.AccessTTL).Unix()}
	if p.SessionID != "" {
		claims["sid"], claims["slot"] = p.SessionID, p.Slot
	}
	if !p.Owner() {
		claims["role"], claims["staff"] = "staff", p.StaffID
	}
	access, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(s.cfg.JWTSecret))
	if err != nil {
		return nil, err
	}
	refresh := secure.Hex(32)
	// owners' tokens keep their old shape at the front, and helpers' live under
	// a name of their own, so the build before this one still reads the first
	// and never finds the second
	val := strings.Join([]string{l.bizID, l.code, strconv.FormatInt(now.UnixMilli(), 10), p.SessionID, p.Slot, p.StaffID}, "|")
	if err := s.rdb.Set(ctx, refreshKey(p.Owner(), refresh), val, s.cfg.RefreshTTL).Err(); err != nil {
		return nil, err
	}
	return &Tokens{AccessToken: access, RefreshToken: refresh}, nil
}

func refreshKey(owner bool, token string) string {
	if owner {
		return "auth:refresh:" + token
	}
	return "auth:staff:" + token
}

// refreshToken is what a stored refresh token stands for.
type refreshToken struct {
	key, bizID, code string
	issued           int64 // 0 = minted before this field existed: counts as oldest
	person           middleware.Person
}

func (s *Service) readRefresh(ctx context.Context, token string) (*refreshToken, error) {
	for _, owner := range []bool{true, false} {
		key := refreshKey(owner, token)
		val, err := s.rdb.Get(ctx, key).Result()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return nil, err // the store being down is not a reason to sign anyone out
		}
		parts := append(strings.Split(val, "|"), "", "", "", "")
		if parts[0] == "" || parts[1] == "" || !owner && (parts[3] == "" || parts[5] == "") {
			return nil, ErrBadRefresh
		}
		t := &refreshToken{key: key, bizID: parts[0], code: parts[1],
			person: middleware.Person{SessionID: parts[3], Slot: parts[4], StaffID: parts[5]}}
		t.issued, _ = strconv.ParseInt(parts[2], 10, 64)
		return t, nil
	}
	return nil, ErrBadRefresh
}

// Refresh issues a new token pair and retires the refresh token it was given.
func (s *Service) Refresh(ctx context.Context, token string, c Client) (*Tokens, error) {
	t, err := s.readRefresh(ctx, token)
	if err != nil {
		return nil, err
	}
	// only ever shortens its life, so using it again does not extend the grace
	if err := s.rdb.ExpireLT(ctx, t.key, refreshGrace).Err(); err != nil {
		return nil, err
	}
	l := login{bizID: t.bizID, code: t.code, person: &t.person}
	if t.person.Owner() {
		// a password reset ends every session that started before it. One with
		// a row of its own has lost that row; this is for those without
		if revoked, err := s.rdb.Get(ctx, middleware.RevokedKey(t.bizID)).Int64(); err == nil && t.person.SessionID == "" && t.issued < revoked {
			return nil, ErrBadRefresh
		}
		// the same gate as Login: a suspended (or purged) account stops renewing
		// its session instead of living on through refreshes
		// (a database blip is not a reason to sign everyone out: only a real answer refuses)
		var status string
		var replaced bool
		err = s.pool.QueryRow(ctx, `select status, exists(select 1 from login_sessions where person=b.id and slot=$2)
			from businesses b where id=$1`, t.bizID, c.slot(true)).Scan(&status, &replaced)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && status != "active" && status != "deleted") {
			return nil, ErrBadRefresh
		}
		if err != nil {
			return nil, err
		}
		// a login from before team logins has no row of its own. It goes on until
		// the owner signs in on another device of the same kind
		if t.person.SessionID == "" {
			if replaced {
				return nil, errElsewhere
			}
			return s.issueTokens(ctx, l)
		}
	}
	if l.person, err = s.Check(ctx, t.bizID, t.person.StaffID, t.person.SessionID, t.person.Slot); err != nil {
		return nil, err
	}
	return s.issueTokens(ctx, l)
}

// Logout ends this device's login, and the phone alerts turned on in it.
func (s *Service) Logout(ctx context.Context, token string) {
	t, err := s.readRefresh(ctx, token)
	if err != nil {
		return
	}
	s.rdb.Del(ctx, t.key)
	if t.person.SessionID != "" {
		// the row stays, emptied: with no row at all, a login from before team
		// logins that this one had replaced would work again
		s.pool.Exec(ctx, `update login_sessions set id=gen_random_uuid(), device='', ip='' where person=$1 and slot=$2 and id=$3`,
			t.person.ID(t.bizID), t.person.Slot, t.person.SessionID)
		s.pool.Exec(ctx, `delete from push_subscriptions where session_id=$1`, t.person.SessionID)
	}
}

// Choice is one of the shops a mobile number can open.
type Choice struct {
	ID   string `json:"id"`
	Shop string `json:"shop"`
	As   string `json:"as"` // the role there
}

// ErrChoose: the number and password open more than one shop (a CA has many).
type ErrChoose []Choice

func (ErrChoose) Error() string { return "choose a shop" }

// maxShops bounds the password checks behind one number.
// ponytail: each costs about 60 ms; a CA with more shops than this needs a
// login of their own, not a longer loop.
const maxShops = 30

// LoginByMobile signs in a helper, or the owner by the number on the account.
// pick is the id of the Choice they made, when a number opens several shops.
func (s *Service) LoginByMobile(ctx context.Context, mobile, password, pick string, r *http.Request, c Client) (*Session, error) {
	type account struct {
		login
		hash, status string
	}
	rows, err := s.pool.Query(ctx, `select b.id, b.code, b.name, b.status, coalesce(s.id::text, ''), coalesce(s.name, ''), coalesce(s.role, 'owner'),
			coalesce(s.password_hash, b.password_hash)
		from (select null::uuid as staff, id as shop, created_at from businesses where phone=$1 and status in ('active','suspended','deleted')
			union all select id, business_id, created_at from staff where phone=$1 and password_hash <> '') who
		join businesses b on b.id = who.shop left join staff s on s.id = who.staff
		order by who.staff is not null, who.created_at limit $2`, mobile, maxShops)
	if err != nil {
		return nil, err
	}
	accounts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (a account, err error) {
		a.person = &middleware.Person{}
		err = row.Scan(&a.bizID, &a.code, &a.shop, &a.status, &a.person.StaffID, &a.person.Name, &a.person.Role, &a.hash)
		return a, err
	})
	if err != nil {
		return nil, err
	}
	known, locked := accounts, false
	if len(known) == 0 { // a number nobody has answers just like one somebody has
		locked = !cache.LoginTry(ctx, s.rdb, cache.LoginKey(mobile))
	}
	// wrong passwords count against each login, not the number: anyone can add
	// this number to a shop of their own, and getting in there must not give
	// them a fresh count on the others
	accounts = slices.DeleteFunc(slices.Clone(accounts), func(a account) bool {
		person := a.person.ID(a.bizID)
		if pick != "" && person != pick {
			return true
		}
		if !cache.LoginTry(ctx, s.rdb, cache.LoginKey(person)) {
			locked = true
			return true
		}
		if bcrypt.CompareHashAndPassword([]byte(a.hash), []byte(password)) != nil {
			return true
		}
		s.rdb.Del(ctx, cache.LoginKey(person))
		return false
	})
	if len(accounts) == 0 && locked {
		return nil, ErrLoginLocked
	}
	if len(accounts) == 0 {
		if len(known) == 1 { // with more shops behind the number, it is nobody's news in particular
			s.audit.Write(ctx, known[0].bizID, known[0].person, r, &audit.Entry{Action: "login.failed"})
		}
		return nil, ErrBadLogin
	}
	if len(accounts) > 1 {
		choose := ErrChoose{}
		for _, a := range accounts {
			choose = append(choose, Choice{ID: a.person.ID(a.bizID), Shop: a.shop, As: a.person.Role})
		}
		return nil, choose
	}
	a := accounts[0]
	if a.person.Owner() {
		if a.status == "suspended" {
			return nil, ErrSuspended
		}
		a.person = &middleware.Person{Name: middleware.OwnerName, Role: "owner", Perms: middleware.Perms}
	} else if a.person, _, _, err = s.helper(ctx, a.bizID, a.person.StaffID, slotOne); err != nil {
		return nil, err
	}
	return s.signIn(ctx, a.login, r, c)
}

// signIn opens the login and puts it on the shop's record.
func (s *Service) signIn(ctx context.Context, l login, r *http.Request, c Client) (*Session, error) {
	session, err := s.open(ctx, l, c)
	if err != nil {
		return nil, err
	}
	s.kick(ctx, l.bizID, session.Person.ID(l.bizID))
	s.audit.Write(ctx, l.bizID, session.Person, r, &audit.Entry{Action: "login.ok"})
	return session, nil
}

// Invite is what a login link shows before it is used.
type Invite struct {
	Shop string `json:"shop"`
	Name string `json:"name"`
	Role string `json:"role"`
}

var errBadInvite = errors.New("this link does not work any more. Ask the shop owner to send a new one")

const inviteSQL = ` from staff s join businesses b on b.id = s.business_id
	where s.invite_hash=$1 and s.invite_expires_at > now() and b.status='active' `

func (s *Service) Invite(ctx context.Context, token string) (*Invite, error) {
	var in Invite
	err := s.pool.QueryRow(ctx, `select b.name, s.name, s.role`+inviteSQL, team.InviteHash(token)).Scan(&in.Shop, &in.Name, &in.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errBadInvite
	}
	return &in, err
}

// Join turns a login link into a login: the helper types the number the owner
// gave (a link forwarded to the wrong chat opens nothing) and picks a password.
func (s *Service) Join(ctx context.Context, token, mobile, password string, r *http.Request, c Client) (*Session, error) {
	hash := team.InviteHash(token)
	if !cache.LoginTry(ctx, s.rdb, "auth:join:"+hash) {
		return nil, errors.New("too many tries. Wait 15 minutes, or ask the shop owner for a new link")
	}
	var l login
	var staffID, phone string
	err := s.pool.QueryRow(ctx, `select s.id::text, s.phone, b.id, b.code, b.name`+inviteSQL, hash).
		Scan(&staffID, &phone, &l.bizID, &l.code, &l.shop)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errBadInvite
	}
	if err != nil {
		return nil, err
	}
	if phone != mobile {
		return nil, errors.New("that is not the number the shop owner added. Check it with them")
	}
	// a paused login says so before anyone picks a password for it
	if l.person, _, _, err = s.helper(ctx, l.bizID, staffID, slotOne); err != nil {
		return nil, err
	}
	pw, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	// the hash is in the condition, so a link opened twice at once works once
	ct, err := s.pool.Exec(ctx, `update staff set password_hash=$2, invite_hash='', invite_expires_at=null, rev=rev+1, updated_at=now()
		where invite_hash=$1 and invite_expires_at > now()`, hash, string(pw))
	if err != nil {
		return nil, err
	}
	if ct.RowsAffected() == 0 {
		return nil, errBadInvite
	}
	s.rdb.Del(ctx, cache.LoginKey(staffID))
	return s.signIn(ctx, l, r, c)
}
