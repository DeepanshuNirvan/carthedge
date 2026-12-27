// Package team is the people a shop gives a login to: who they are, what they
// may open, and the link that lets them in. Signing in itself is package auth.
package team

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"carthedge/internal/audit"
	"carthedge/internal/cache"
	"carthedge/internal/httpx"
	"carthedge/internal/middleware"
	"carthedge/internal/secure"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
)

// roles pre-fill the switches; "custom" is any other choice of them.
var roles = map[string][]string{
	"admin":      middleware.Perms,
	"manager":    {"orders", "catalog", "chats", "customers", "invoices", "offers"},
	"packer":     {"orders"},
	"chat":       {"orders", "chats", "customers"},
	"accountant": {"sales", "invoices"},
	"custom":     nil,
}

// inviteFor is how long a login link works.
const inviteFor = 7 * 24 * time.Hour

// OverSQL is whether staff row s is past what the shop's plan p includes: the
// logins made last wait, unpaused by themselves when the plan has room again.
const OverSQL = `(select count(*) from staff o where o.business_id = s.business_id and o.seat = s.seat and not o.paused
	and (o.created_at, o.id) < (s.created_at, s.id)) >= case s.seat when 'admin' then coalesce(p.admin_seats, 1) - 1
	when 'accountant' then 1 else coalesce(p.staff_seats, 0) end`

// PlanJoin finds that plan for a query over staff s.
const PlanJoin = ` left join subscriptions sub on sub.business_id = s.business_id left join plans p on p.id = sub.plan_id `

var (
	ErrNotFound  = errors.New("that person is not in your team any more")
	errAdminOnly = errors.New("only the shop owner can add or change an admin")
	errGuessable = errors.New("their mobile number is too easy to guess. Pick another password")
)

// NoSeat is a login the plan has no room for; the app offers the bigger plan.
type NoSeat string

func (e NoSeat) Error() string { return string(e) }

// Kick tells the app on someone's open devices to look at its login again.
type Kick func(ctx context.Context, bizID, person string)

type Service struct {
	pool    *pgxpool.Pool
	rdb     *redis.Client
	kick    Kick
	baseURL string
}

func NewService(pool *pgxpool.Pool, rdb *redis.Client, kick Kick, baseURL string) *Service {
	return &Service{pool: pool, rdb: rdb, kick: kick, baseURL: baseURL}
}

type Member struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Mobile     string   `json:"mobile"`
	Role       string   `json:"role"`
	Perms      []string `json:"perms"`
	HidePhones bool     `json:"hidePhones"`
	// invited | active | paused (by the owner) | waiting (past the plan's logins)
	Status          string   `json:"status"`
	InviteExpiresAt string   `json:"inviteExpiresAt,omitempty"`
	Rev             int      `json:"rev"`
	Devices         []Device `json:"devices"`
	CreatedAt       string   `json:"createdAt"`
}

// Device is where someone is signed in now.
type Device struct {
	Name       string `json:"name"`
	IP         string `json:"ip"`
	SignedInAt string `json:"signedInAt"`
	LastSeenAt string `json:"lastSeenAt"`
}

// Seats is how many logins of a kind the plan has; Used counts the ones not paused.
type Seats struct {
	Used  int `json:"used"`
	Limit int `json:"limit"`
}

type View struct {
	Members      []Member         `json:"members"`
	OwnerDevices []Device         `json:"ownerDevices"`
	Seats        map[string]Seats `json:"seats"` // admin (the owner's own not counted) | helper | accountant
}

const iso = `'YYYY-MM-DD"T"HH24:MI:SS"Z"'`

const memberSQL = `select s.id, s.name, s.phone, s.role, s.perms, s.hide_phones,
	case when s.paused then 'paused' when ` + OverSQL + ` then 'waiting' when s.password_hash = '' then 'invited' else 'active' end,
	case when s.invite_hash <> '' then coalesce(to_char(s.invite_expires_at, ` + iso + `), '') else '' end,
	s.rev, to_char(s.created_at, ` + iso + `)
	from staff s ` + PlanJoin

func scanMember(row pgx.CollectableRow) (Member, error) {
	m := Member{Devices: []Device{}}
	err := row.Scan(&m.ID, &m.Name, &m.Mobile, &m.Role, &m.Perms, &m.HidePhones, &m.Status, &m.InviteExpiresAt, &m.Rev, &m.CreatedAt)
	return m, err
}

func (s *Service) List(ctx context.Context, bizID string) (*View, error) {
	v := &View{OwnerDevices: []Device{}, Seats: map[string]Seats{}}
	rows, err := s.pool.Query(ctx, memberSQL+`where s.business_id=$1 order by s.created_at, s.id`, bizID)
	if err != nil {
		return nil, err
	}
	if v.Members, err = pgx.CollectRows(rows, scanMember); err != nil {
		return nil, err
	}
	rows, err = s.pool.Query(ctx, `select person::text, device, ip, to_char(created_at, `+iso+`), to_char(last_seen_at, `+iso+`)
		from login_sessions where business_id=$1 and device <> '' order by last_seen_at desc`, bizID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var person string
		var d Device
		if err := rows.Scan(&person, &d.Name, &d.IP, &d.SignedInAt, &d.LastSeenAt); err != nil {
			return nil, err
		}
		if person == bizID {
			v.OwnerDevices = append(v.OwnerDevices, d)
		} else if i := slices.IndexFunc(v.Members, func(m Member) bool { return m.ID == person }); i >= 0 {
			v.Members[i].Devices = append(v.Members[i].Devices, d)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	v.Seats, err = seats(ctx, s.pool, bizID)
	return v, err
}

type db interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func seats(ctx context.Context, q db, bizID string) (map[string]Seats, error) {
	var admin, helper, ca Seats
	err := q.QueryRow(ctx, `select coalesce(max(p.admin_seats), 1) - 1, coalesce(max(p.staff_seats), 0),
		(select count(*) from staff where business_id=$1 and not paused and seat='admin'),
		(select count(*) from staff where business_id=$1 and not paused and seat='helper'),
		(select count(*) from staff where business_id=$1 and not paused and seat='accountant')
		from subscriptions sub join plans p on p.id = sub.plan_id where sub.business_id=$1`, bizID).
		Scan(&admin.Limit, &helper.Limit, &admin.Used, &helper.Used, &ca.Used)
	ca.Limit = 1
	return map[string]Seats{"admin": admin, "helper": helper, "accountant": ca}, err
}

func seatOf(role string) string {
	if role == "admin" || role == "accountant" {
		return role
	}
	return "helper"
}

// checkSeat refuses a login the plan has no room for. The caller holds the
// shop's row, so two people adding the last helper cannot both pass.
func checkSeat(ctx context.Context, tx pgx.Tx, bizID, role string) error {
	all, err := seats(ctx, tx, bizID)
	if err != nil {
		return err
	}
	kind := seatOf(role)
	if have := all[kind]; have.Used >= have.Limit {
		switch {
		case kind == "accountant":
			return NoSeat("you already have a CA login. Remove it to add another")
		case have.Limit == 0 && kind == "admin":
			return NoSeat("your plan has one admin, you. A bigger plan adds another")
		case have.Limit == 0:
			return NoSeat("your plan has no helper logins. A bigger plan adds them")
		case kind == "admin":
			return NoSeat("your plan's admin logins are all used")
		}
		return NoSeat(fmt.Sprintf("all %d helper logins on your plan are used. Remove or pause one, or move to a bigger plan", have.Limit))
	}
	return nil
}

type Input struct {
	Name       string   `json:"name"`
	Mobile     string   `json:"mobile"`
	Role       string   `json:"role"`
	Perms      []string `json:"perms"` // read for "custom" only: the other roles are what they are
	HidePhones bool     `json:"hidePhones"`
	Rev        *int     `json:"rev"`
	// a new login only: the password the owner picked, instead of a link
	Password string `json:"password"`
}

func hashed(password string) (string, error) {
	if msg := secure.PasswordProblem(password); msg != "" {
		return "", errors.New(msg)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(hash), err
}

func (in *Input) validate() error {
	in.Name = strings.Join(strings.Fields(in.Name), " ")
	if in.Name == "" {
		return errors.New("enter their name")
	}
	if len([]rune(in.Name)) > 60 {
		return errors.New("keep the name under 60 characters")
	}
	// the log and every order say "Owner" for the owner, so nobody else can be one
	if strings.EqualFold(in.Name, middleware.OwnerName) {
		return errors.New("use their own name, so the activity log says who did what")
	}
	preset, ok := roles[in.Role]
	if !ok {
		return errors.New("choose what they do in your shop")
	}
	if in.Role != "custom" {
		in.Perms = preset
		if in.Role == "admin" {
			in.HidePhones = false
		}
		return nil
	}
	// in the vocabulary's order, each once
	picked := []string{}
	for _, p := range middleware.Perms {
		if slices.Contains(in.Perms, p) {
			picked = append(picked, p)
		}
	}
	if len(picked) == 0 {
		return errors.New("tick at least one thing they can open")
	}
	in.Perms = picked
	return nil
}

// begin opens a change to the team and holds the shop's row until it ends, so
// changes to one team run one after the other. "no key" leaves orders alone:
// they only need the row to exist.
func (s *Service) begin(ctx context.Context, bizID string) (pgx.Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `select 1 from businesses where id=$1 for no key update`, bizID); err != nil {
		tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

func member(ctx context.Context, tx pgx.Tx, bizID, id string) (Member, error) {
	rows, err := tx.Query(ctx, memberSQL+`where s.business_id=$1 and s.id=$2`, bizID, id)
	if err != nil {
		return Member{}, err
	}
	m, err := pgx.CollectExactlyOneRow(rows, scanMember)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

// mayTouch: admins look after helpers, only the owner looks after admins.
func mayTouch(ctx context.Context, touched ...string) error {
	if p := middleware.Who(ctx); (p == nil || !p.Owner()) && slices.Contains(touched, "admin") {
		return errAdminOnly
	}
	return nil
}

// Add gives someone a login. It opens with the password the owner picked, or
// with the link returned: the owner sends it themself, and only its hash is
// stored.
func (s *Service) Add(ctx context.Context, bizID string, in Input) (*Member, string, error) {
	if err := in.validate(); err != nil {
		return nil, "", err
	}
	mobile, ok := httpx.NormalizePhone(in.Mobile)
	if !ok {
		return nil, "", errors.New("enter their 10-digit mobile number")
	}
	if err := mayTouch(ctx, in.Role); err != nil {
		return nil, "", err
	}
	var hash, token, invite string
	var expires *time.Time
	if in.Password != "" {
		if in.Password == mobile {
			return nil, "", errGuessable
		}
		var err error
		if hash, err = hashed(in.Password); err != nil {
			return nil, "", err
		}
	} else {
		token = secure.Hex(20)
		at := time.Now().Add(inviteFor)
		invite, expires = InviteHash(token), &at
	}
	tx, err := s.begin(ctx, bizID)
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback(ctx)
	var owners bool
	if err := tx.QueryRow(ctx, `select phone=$2 from businesses where id=$1`, bizID, mobile).Scan(&owners); err != nil {
		return nil, "", err
	}
	if owners {
		return nil, "", errors.New("that is the owner's own number. Use the helper's")
	}
	if err := checkSeat(ctx, tx, bizID, in.Role); err != nil {
		return nil, "", err
	}
	var id string
	err = tx.QueryRow(ctx, `insert into staff (business_id, name, phone, role, perms, hide_phones, password_hash, invite_hash, invite_expires_at)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9) on conflict (business_id, phone) do nothing returning id`,
		bizID, in.Name, mobile, in.Role, in.Perms, in.HidePhones, hash, invite, expires).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", errors.New("someone in your team already uses that number")
	}
	if err != nil {
		return nil, "", err
	}
	m, err := member(ctx, tx, bizID, id)
	if err != nil {
		return nil, "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, "", err
	}
	audit.Target(ctx, id, in.Name)
	audit.Note(ctx, "role", in.Role)
	audit.Note(ctx, "perms", in.Perms)
	if token == "" {
		audit.Note(ctx, "passwordSet", true)
		return &m, "", nil
	}
	return &m, s.link(token), nil
}

func (s *Service) link(token string) string { return s.baseURL + "/join?token=" + token }

// Update changes a name, a role or the switches. It applies on that person's
// next click: every request looks the login up.
func (s *Service) Update(ctx context.Context, bizID, id string, in Input) (*Member, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	return s.change(ctx, bizID, id, func(tx pgx.Tx, was Member) error {
		if err := mayTouch(ctx, was.Role, in.Role); err != nil {
			return err
		}
		if in.Rev != nil && *in.Rev != was.Rev {
			return httpx.Changed(audit.LastBy(ctx, tx, bizID, id) + " changed this login while you were editing it")
		}
		moved := seatOf(was.Role) != seatOf(in.Role)
		if moved && was.Status != "paused" {
			if err := checkSeat(ctx, tx, bizID, in.Role); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `update staff set name=$3, role=$4, perms=$5, hide_phones=$6, rev=rev+1, updated_at=now()
			where id=$1 and business_id=$2`, id, bizID, in.Name, in.Role, in.Perms, in.HidePhones); err != nil {
			return err
		}
		// an admin may use two devices and a helper one, so the count starts over
		if moved && (was.Role == "admin" || in.Role == "admin") {
			return signOut(ctx, tx, id)
		}
		return nil
	})
}

// Pause closes a login without losing it, or opens it again.
func (s *Service) Pause(ctx context.Context, bizID, id string, paused bool) (*Member, error) {
	return s.change(ctx, bizID, id, func(tx pgx.Tx, was Member) error {
		if err := mayTouch(ctx, was.Role); err != nil {
			return err
		}
		if (was.Status == "paused") == paused {
			audit.Skip(ctx) // someone else just did it
			return nil
		}
		if !paused {
			if err := checkSeat(ctx, tx, bizID, was.Role); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `update staff set paused=$3, rev=rev+1, updated_at=now() where id=$1 and business_id=$2`,
			id, bizID, paused); err != nil {
			return err
		}
		audit.Note(ctx, "paused", paused)
		if paused {
			return signOut(ctx, tx, id)
		}
		return nil
	})
}

// NewLink replaces someone's link, for one that ran out or a forgotten
// password: the old password stops working and they are signed out.
func (s *Service) NewLink(ctx context.Context, bizID, id string) (*Member, string, error) {
	token := secure.Hex(20)
	m, err := s.change(ctx, bizID, id, func(tx pgx.Tx, was Member) error {
		if err := mayTouch(ctx, was.Role); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `update staff set invite_hash=$3, invite_expires_at=now() + make_interval(secs => $4),
			password_hash='', rev=rev+1, updated_at=now() where id=$1 and business_id=$2`,
			id, bizID, InviteHash(token), inviteFor.Seconds()); err != nil {
			return err
		}
		return signOut(ctx, tx, id)
	})
	return m, s.link(token), err
}

// SetPassword puts a password the owner picked on someone's login, new or
// forgotten: their link and old password stop working and they are signed out.
func (s *Service) SetPassword(ctx context.Context, bizID, id, password string) (*Member, error) {
	hash, err := hashed(password)
	if err != nil {
		return nil, err
	}
	m, err := s.change(ctx, bizID, id, func(tx pgx.Tx, was Member) error {
		if err := mayTouch(ctx, was.Role); err != nil {
			return err
		}
		if password == was.Mobile {
			return errGuessable
		}
		if _, err := tx.Exec(ctx, `update staff set password_hash=$3, invite_hash='', invite_expires_at=null, rev=rev+1, updated_at=now()
			where id=$1 and business_id=$2`, id, bizID, hash); err != nil {
			return err
		}
		return signOut(ctx, tx, id)
	})
	if err == nil {
		s.rdb.Del(ctx, cache.LoginKey(id)) // they may have locked it trying the old one
	}
	return m, err
}

// Remove takes a login away for good. What they did stays in the log.
func (s *Service) Remove(ctx context.Context, bizID, id string) error {
	tx, err := s.begin(ctx, bizID)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	was, err := member(ctx, tx, bizID, id)
	if err != nil {
		return err
	}
	if err := mayTouch(ctx, was.Role); err != nil {
		return err
	}
	if err := signOut(ctx, tx, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from staff where id=$1 and business_id=$2`, id, bizID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	audit.Target(ctx, id, was.Name)
	audit.Note(ctx, "role", was.Role)
	s.kick(ctx, bizID, id)
	return nil
}

// change runs one edit of one person and tells their open app about it.
func (s *Service) change(ctx context.Context, bizID, id string, edit func(tx pgx.Tx, was Member) error) (*Member, error) {
	tx, err := s.begin(ctx, bizID)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	was, err := member(ctx, tx, bizID, id)
	if err != nil {
		return nil, err
	}
	if err := edit(tx, was); err != nil {
		return nil, err
	}
	is, err := member(ctx, tx, bizID, id)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	audit.Target(ctx, id, is.Name)
	audit.Changes(ctx, was, is, "name", "role", "hidePhones")
	if gained := without(is.Perms, was.Perms); len(gained) > 0 {
		audit.Note(ctx, "gained", gained)
	}
	if lost := without(was.Perms, is.Perms); len(lost) > 0 {
		audit.Note(ctx, "lost", lost)
	}
	s.kick(ctx, bizID, id)
	return &is, nil
}

func without(all, drop []string) (rest []string) {
	for _, p := range all {
		if !slices.Contains(drop, p) {
			rest = append(rest, p)
		}
	}
	return rest
}

// signOut ends every device of one person and the phone alerts they turned on.
func signOut(ctx context.Context, tx pgx.Tx, person string) error {
	if _, err := tx.Exec(ctx, `delete from push_subscriptions where person=$1`, person); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `delete from login_sessions where person=$1`, person)
	return err
}

// InviteHash is how a login link's token is stored and looked up.
func InviteHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
