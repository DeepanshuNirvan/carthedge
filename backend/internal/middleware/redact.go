package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"

	"carthedge/internal/httpx"
)

// moneyKeys are the figures that tell what the shop earns, and priceKeys what
// it sells for in bulk. They leave the server only for a login with the switch
// that covers them, whichever route or live event carries them.
var (
	moneyKeys = []string{"totalSpent", "todayRevenue", "monthRevenue", "monthOrders", "rtoMeter",
		"repeatRatePercent", "totalCustomers"}
	priceKeys = []string{"resellerPrice"}
)

// phoneValue is a value that is a mobile number and nothing else, as every
// buyer's number is stored or arrives from WhatsApp. References stay readable:
// a UPI reference is digits too.
var (
	phoneValue = regexp.MustCompile(`^(\+?91)?[6-9][0-9]{9}$`)
	notPhones  = []string{"paymentRef", "reference", "courierTrackingId", "pickupTracking", "mobile"}
)

func mask(phone string) string {
	return phone[:len(phone)-8] + "••••••" + phone[len(phone)-2:]
}

// Phone is a buyer's number as p may see it, for answers that are not JSON.
func (p *Person) Phone(number string) string {
	if p != nil && p.HidePhones && phoneValue.MatchString(number) {
		return mask(number)
	}
	return number
}

// SeekPhone is the pattern a search may try on buyers' numbers. A login that
// must not see them finds a buyer by the whole number only: matching part of
// one would spell it out, a digit at a time.
func SeekPhone(ctx context.Context, search string) string {
	if p := Who(ctx); p != nil && p.HidePhones {
		whole, _ := httpx.NormalizePhone(search)
		return whole
	}
	return httpx.Contains(search)
}

// Redact takes out of a JSON document what p may not see.
func (p *Person) Redact(raw []byte) []byte {
	if p == nil || p.Admin() {
		return raw
	}
	var drop []string
	if !p.Can("sales") {
		drop = append(drop, moneyKeys...)
	}
	if !p.Can("catalog") {
		drop = append(drop, priceKeys...)
	}
	// most answers carry none of it, and are passed on untouched
	drop = slices.DeleteFunc(drop, func(k string) bool { return !bytes.Contains(raw, []byte(`"`+k+`"`)) })
	if len(drop) == 0 && !p.HidePhones {
		return raw
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if dec.Decode(&doc) != nil {
		return []byte(`{}`) // not readable, so not checkable: say nothing
	}
	out, err := json.Marshal(scrub(doc, drop, p.HidePhones))
	if err != nil {
		return []byte(`{}`)
	}
	return out
}

func scrub(v any, drop []string, phones bool) any {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range drop {
			delete(t, k)
		}
		for k, item := range t {
			if s, ok := item.(string); ok {
				if phones && phoneValue.MatchString(s) && !slices.Contains(notPhones, k) {
					t[k] = mask(s)
				}
				continue
			}
			t[k] = scrub(item, drop, phones)
		}
	case []any:
		for i, item := range t {
			t[i] = scrub(item, drop, phones)
		}
	}
	return v
}

// hide makes every JSON answer written to w pass through Redact.
func (p *Person) hide(w http.ResponseWriter) http.ResponseWriter {
	if p.Admin() {
		return w
	}
	return &hiddenWriter{w, p}
}

type hiddenWriter struct {
	http.ResponseWriter
	p *Person
}

func (h *hiddenWriter) FilterJSON(raw []byte) []byte { return h.p.Redact(raw) }

func (h *hiddenWriter) Flush() {
	if f, ok := h.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (h *hiddenWriter) Unwrap() http.ResponseWriter { return h.ResponseWriter }
