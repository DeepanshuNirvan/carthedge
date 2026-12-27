package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

type M map[string]any

func JSON(w http.ResponseWriter, status int, v any) {
	if f := filterOf(w); f != nil {
		raw, err := json.Marshal(v)
		if err != nil {
			raw, status = []byte(`{"error":"something went wrong on our side"}`), http.StatusInternalServerError
		}
		Raw(w, status, raw)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// Raw answers with a JSON document that is already encoded. What the person
// asking may not see is taken out here and in JSON, so every JSON answer of a
// seller route must go through one of the two.
func Raw(w http.ResponseWriter, status int, raw []byte) {
	if f := filterOf(w); f != nil {
		raw = f.FilterJSON(raw)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(raw)
}

// jsonFilter is a response writer that hides part of the documents sent
// through it (middleware.Person.Redact).
type jsonFilter interface{ FilterJSON([]byte) []byte }

func filterOf(w http.ResponseWriter) jsonFilter {
	for w != nil {
		if f, ok := w.(jsonFilter); ok {
			return f
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		w = u.Unwrap()
	}
	return nil
}

// Changed is an edit made on top of a version someone else has replaced since:
// nothing was saved, and the message says who changed it.
type Changed string

func (c Changed) Error() string { return string(c) }

func OK(w http.ResponseWriter, v any) { JSON(w, http.StatusOK, v) }

func Created(w http.ResponseWriter, v any) { JSON(w, http.StatusCreated, v) }

// MaxMoney is the largest amount accepted anywhere, in paise (₹2 crore): it
// keeps every sum inside the int4 money columns.
const MaxMoney = 2_000_000_000

func Err(w http.ResponseWriter, status int, msg string) {
	if dbText.MatchString(msg) {
		// a value no check caught reached the database: the user gets a plain
		// line, the log gets the detail
		slog.Error("database error kept from the response", "err", msg)
		msg = "something in that request is not valid, check it and try again"
	}
	JSON(w, status, M{"error": msg})
}

// dbText is a driver or Postgres error that must never reach a screen.
var dbText = regexp.MustCompile(`SQLSTATE|failed to encode args|unable to encode|cannot scan|conn busy|failed to connect`)

func Bind(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		Err(w, http.StatusBadRequest, "invalid json body")
		return false
	}
	return true
}

// Contains is a LIKE pattern for text holding s: a % or _ someone types is
// looked for, not run as a wildcard.
func Contains(s string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(s)) + "%"
}

// Page parses ?page & ?limit into limit/offset (default 20, max 100).
func Page(r *http.Request) (limit, offset int) {
	limit = 20
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n <= 100 {
		limit = n
	}
	page := 1
	if n, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && n > 1 {
		page = min(n, 1_000_000)
	}
	return limit, (page - 1) * limit
}

var emailRe = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

func ValidEmail(s string) bool { return emailRe.MatchString(s) }

// gmail and its aliases deliver to the same inbox regardless of dots and +tags,
// which makes "unique email" free to defeat when a free trial is on the line.
var aliasDomains = map[string]string{
	"gmail.com":      "gmail.com",
	"googlemail.com": "gmail.com",
}

// NormalizeEmail canonicalises an address for duplicate detection only — the
// address the user typed is what gets stored and logged in with.
func NormalizeEmail(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	local, domain, ok := strings.Cut(s, "@")
	if !ok {
		return s
	}
	if canonical, alias := aliasDomains[domain]; alias {
		local = strings.ReplaceAll(local, ".", "")
		domain = canonical
	}
	if tag := strings.IndexByte(local, '+'); tag >= 0 {
		local = local[:tag]
	}
	return local + "@" + domain
}

// NormalizePhone strips +91/0 prefixes and validates a 10-digit Indian mobile.
// A prefix is only stripped when what remains is a full 10-digit number —
// 91xxxxxxxx is itself a live mobile series, so trimming it unconditionally
// rejects real buyers.
func NormalizePhone(s string) (string, bool) {
	s = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(s)
	s = strings.TrimPrefix(s, "+")
	for _, p := range []string{"91", "0"} {
		if len(s) == 10+len(p) && strings.HasPrefix(s, p) {
			s = s[len(p):]
			break
		}
	}
	if len(s) != 10 || s[0] < '6' {
		return "", false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return s, true
}

// NormalizeHandle canonicalises an Instagram handle so "@Ritika", "ritika" and
// "instagram.com/ritika/" collapse to one value the unique index can compare.
func NormalizeHandle(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, prefix := range []string{"https://", "http://", "www.", "instagram.com/", "@"} {
		s = strings.TrimPrefix(s, prefix)
	}
	return strings.Trim(s, "/ ")
}

// identityIndexes maps a unique-index violation onto the field the seller has to
// change. One person, one identity: reusing any of these is how trials get farmed.
var identityIndexes = map[string]string{
	"businesses_email_key":            "email",
	"businesses_email_normalized_key": "email",
	"businesses_phone_key":            "mobile number",
	"businesses_whatsapp_key":         "WhatsApp number",
	"businesses_instagram_key":        "Instagram handle",
}

// DuplicateField names the identity a write collided on, or reports false when
// the error is something else.
func DuplicateField(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	msg := err.Error()
	for index, field := range identityIndexes {
		if strings.Contains(msg, index) {
			return field, true
		}
	}
	return "", false
}

var pincodeRe = regexp.MustCompile(`^[1-9][0-9]{5}$`)

// upiRe is the shape of a UPI virtual payment address (handle@psp).
var upiRe = regexp.MustCompile(`^[a-zA-Z0-9.\-_]{2,256}@[a-zA-Z][a-zA-Z0-9.\-]{1,63}$`)

// ValidUPI reports whether s looks like a UPI ID a buyer's app can pay.
func ValidUPI(s string) bool { return upiRe.MatchString(s) }

func ValidPincode(s string) bool { return pincodeRe.MatchString(s) }

var idRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ValidID reports whether s is a row id (UUID). Checked before the database
// sees it, so a malformed id is a 404 instead of a leaked Postgres error.
func ValidID(s string) bool { return idRe.MatchString(s) }

// Internal reports whether err is an infrastructure failure (database,
// network, timeout) rather than a message meant for the user. Those carry
// hosts, SQL and payloads, so handlers log them and answer generically.
func Internal(err error) bool {
	var pgErr *pgconn.PgError
	var netErr net.Error
	return errors.As(err, &pgErr) || errors.As(err, &netErr) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		strings.Contains(err.Error(), "SQLSTATE") || strings.Contains(err.Error(), "conn closed")
}

// ErrOrInternal answers err as a 4xx with its own text, or — when it is an
// infrastructure failure — logs it and answers a plain 500.
func ErrOrInternal(w http.ResponseWriter, status int, err error) {
	var changed Changed
	if errors.As(err, &changed) {
		JSON(w, http.StatusConflict, M{"error": string(changed), "code": "changed"})
		return
	}
	if errors.Is(err, context.Canceled) {
		slog.Warn("client went away before the answer", "err", err)
		Err(w, http.StatusInternalServerError, "something went wrong on our side. Try again in a moment")
		return
	}
	if Internal(err) {
		slog.Error("request failed", "err", err)
		Err(w, http.StatusInternalServerError, "something went wrong on our side. Try again in a moment")
		return
	}
	Err(w, status, err.Error())
}
