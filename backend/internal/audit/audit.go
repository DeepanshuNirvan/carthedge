// Package audit keeps a shop's activity log: who did what, when and from which
// device. The middleware writes one row for every changing request a signed-in
// person makes, so a handler only adds what it touched; one that adds nothing
// is still on record.
package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"carthedge/internal/httpx"
	"carthedge/internal/middleware"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// keep is how long the log goes back.
const keep = 365 * 24 * time.Hour

type Service struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

func New(pool *pgxpool.Pool, log *slog.Logger) *Service { return &Service{pool: pool, log: log} }

// Entry is one line of the log.
type Entry struct {
	Action   string
	TargetID string
	Target   string // what it was done to, as a person would name it: CH-AB12, Red kurti
	Detail   map[string]any

	mu   sync.Mutex
	skip bool
}

type entryKey struct{}

func from(ctx context.Context) *Entry {
	e, _ := ctx.Value(entryKey{}).(*Entry)
	return e
}

// Target names what this request touched. Outside a logged request (a buyer,
// a job) this and the functions below do nothing.
func Target(ctx context.Context, id, name string) {
	if e := from(ctx); e != nil {
		e.mu.Lock()
		e.TargetID, e.Target = id, name
		e.mu.Unlock()
	}
}

// Note adds one fact about the action.
func Note(ctx context.Context, key string, v any) {
	if e := from(ctx); e != nil {
		e.mu.Lock()
		e.Detail[key] = v
		e.mu.Unlock()
	}
}

// Skip leaves this request out: it changed nothing worth a line.
func Skip(ctx context.Context) {
	if e := from(ctx); e != nil {
		e.mu.Lock()
		e.skip = true
		e.mu.Unlock()
	}
}

// Quiet is ctx without its log entry, for a request that does many things and
// words its one line itself.
func Quiet(ctx context.Context) context.Context {
	return context.WithValue(ctx, entryKey{}, (*Entry)(nil))
}

// Change is one field before and after.
type Change struct {
	Field string `json:"field"`
	From  any    `json:"from"`
	To    any    `json:"to"`
}

// longest value kept of a changed field: the log says what moved, it is not a backup
const maxValue = 160

// Changes notes which of fields (none = all of them) differ between two
// versions of a record, compared as the API shows them.
func Changes(ctx context.Context, before, after any, fields ...string) {
	if from(ctx) == nil {
		return
	}
	was, is := fieldsOf(before), fieldsOf(after)
	if len(fields) == 0 {
		fields = slices.Sorted(maps.Keys(is))
	}
	changes := []Change{}
	for _, f := range fields {
		if !bytes.Equal(was[f], is[f]) {
			changes = append(changes, Change{Field: f, From: short(was[f]), To: short(is[f])})
		}
	}
	if len(changes) > 0 {
		Note(ctx, "changes", changes)
	}
}

func fieldsOf(v any) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	raw, _ := json.Marshal(v)
	json.Unmarshal(raw, &out)
	return out
}

// short is a value as the log keeps it: plain ones whole, lists by their
// length, long text cut.
func short(raw json.RawMessage) any {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return nil
	}
	switch t := v.(type) {
	case string:
		if r := []rune(t); len(r) > maxValue {
			return string(r[:maxValue]) + "…"
		}
	case []any:
		return fmt.Sprintf("%d", len(t))
	case map[string]any:
		return "" // the field's name is enough
	}
	return v
}

// Requests logs what a signed-in person changes. actions names each route by
// its pattern; one that is missing is logged under its pattern, never dropped.
// quiet routes change nothing a shop would ask about (previews, uploads).
func (s *Service) Requests(actions map[string]string, quiet map[string]bool) middleware.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			action, named := actions[r.Pattern]
			reads := r.Method == http.MethodGet || r.Method == http.MethodHead
			if quiet[r.Pattern] || reads && !named {
				next.ServeHTTP(w, r)
				return
			}
			if !named {
				action = r.Pattern
			}
			e := &Entry{Action: action, Detail: map[string]any{}}
			rec := &middleware.Recorder{ResponseWriter: w, Status: http.StatusOK}
			ctx := context.WithValue(r.Context(), entryKey{}, e)
			next.ServeHTTP(rec, r.WithContext(ctx))

			// refused or failed: nothing happened. An admin's support view only reads
			if e.skip || rec.Status >= 400 || middleware.Impersonator(ctx) != "" {
				return
			}
			s.Write(ctx, middleware.BusinessID(ctx), middleware.Who(ctx), r, e)
		})
	}
}

// Write stores one line. The change it describes has already happened, so a
// caller that hung up does not lose it, and a line the database refuses goes to
// the server log whole.
func (s *Service) Write(ctx context.Context, bizID string, p *middleware.Person, r *http.Request, e *Entry) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var staffID any
	name, role := middleware.OwnerName, "owner"
	if p != nil {
		name, role = p.Name, p.Role
		if !p.Owner() {
			staffID = p.StaffID
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.Detail == nil {
		e.Detail = map[string]any{}
	}
	detail, err := json.Marshal(e.Detail)
	if err == nil {
		_, err = s.pool.Exec(ctx, `insert into activity (business_id, staff_id, actor, role, action, target_id, target, detail, ip, device)
			values ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9,$10)`, bizID, staffID, name, role, e.Action, e.TargetID, clip(e.Target, 160),
			string(detail), middleware.ClientIP(r), middleware.Device(r.UserAgent()))
	}
	if err != nil {
		s.log.Error("activity line not stored", "err", err, "businessId", bizID, "staffId", staffID, "actor", name,
			"action", e.Action, "targetId", e.TargetID, "detail", string(detail))
	}
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// LastBy names who last touched a record, for "Kinjal changed this while you
// were editing it". Inside a transaction pass that, not the pool: a second
// connection there can wait on others that wait on this one.
func LastBy(ctx context.Context, db interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, bizID, targetID string) string {
	var name string
	if db.QueryRow(ctx, `select actor from activity where business_id=$1 and target_id=$2 and target_id <> ''
		order by id desc limit 1`, bizID, targetID).Scan(&name) != nil || name == "" {
		return "Someone else"
	}
	if name == middleware.OwnerName {
		return "The owner"
	}
	return name
}

// Line is one entry as the Activity page shows it.
type Line struct {
	ID        int64           `json:"id"`
	StaffID   string          `json:"staffId,omitempty"` // empty = the owner
	Actor     string          `json:"actor"`
	Role      string          `json:"role"`
	Action    string          `json:"action"`
	TargetID  string          `json:"targetId,omitempty"`
	Target    string          `json:"target,omitempty"`
	Detail    json.RawMessage `json:"detail"`
	IP        string          `json:"ip,omitempty"`
	Device    string          `json:"device,omitempty"`
	CreatedAt string          `json:"createdAt"`
}

// groups are the filters above the list: the action prefixes behind each.
var groups = map[string][]string{
	"orders":   {"order.", "return.", "link.", "draft.", "enquiry."},
	"money":    {"payment.", "refund.", "invoice.", "billing."},
	"catalog":  {"product.", "offer."},
	"buyers":   {"customer.", "chat.", "broadcast.", "data."},
	"settings": {"settings.", "channel."},
	"team":     {"team.", "login.", "account."},
}

// List is a page of the log, newest first. Pages hang on the last id shown, so
// new lines arriving meanwhile never repeat or skip one.
func (s *Service) List(w http.ResponseWriter, r *http.Request) {
	ctx, q := r.Context(), r.URL.Query()
	where, args := `business_id=$1`, []any{middleware.BusinessID(ctx)}
	add := func(clause string, v any) {
		args = append(args, v)
		where += fmt.Sprintf(" and "+clause, len(args))
	}
	switch person := q.Get("person"); {
	case person == "owner":
		where += ` and staff_id is null`
	case httpx.ValidID(person):
		add("staff_id=$%d", person)
	}
	if prefixes := groups[q.Get("kind")]; prefixes != nil {
		add("exists (select 1 from unnest($%d::text[]) p where starts_with(action, p))", prefixes)
	}
	if target := q.Get("target"); target != "" {
		add("target_id=$%d", target)
	}
	for _, d := range []struct{ value, clause string }{
		{q.Get("from"), "created_at >= ($%d::date)::timestamp at time zone 'Asia/Kolkata'"},
		{q.Get("to"), "created_at < ($%d::date + 1)::timestamp at time zone 'Asia/Kolkata'"},
	} {
		if _, err := time.Parse(time.DateOnly, d.value); err == nil {
			add(d.clause, d.value)
		}
	}
	if before, err := strconv.ParseInt(q.Get("before"), 10, 64); err == nil && before > 0 {
		add("id < $%d", before)
	}
	limit, _ := httpx.Page(r)
	args = append(args, limit+1)
	rows, err := s.pool.Query(ctx, `select id, coalesce(staff_id::text, ''), actor, role, action, target_id, target, detail, ip, device,
		to_char(created_at at time zone 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"') from activity where `+where+
		fmt.Sprintf(` order by id desc limit $%d`, len(args)), args...)
	var lines []Line
	if err == nil {
		lines, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Line])
	}
	if err != nil {
		httpx.ErrOrInternal(w, http.StatusInternalServerError, err)
		return
	}
	more := len(lines) > limit
	if more {
		lines = lines[:limit]
	}
	if lines == nil {
		lines = []Line{}
	}
	httpx.OK(w, httpx.M{"activity": lines, "more": more})
}

// Prune drops lines older than a year.
func (s *Service) Prune(ctx context.Context) (int, error) {
	ct, err := s.pool.Exec(ctx, `delete from activity where created_at < now() - make_interval(secs => $1)`, keep.Seconds())
	return int(ct.RowsAffected()), err
}
