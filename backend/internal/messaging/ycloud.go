package messaging

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// YCloud is CartHedge's WhatsApp Solution Partner for sellers on "CartHedge
// pays": their WhatsApp account carries YCloud's credit line, and the joint
// solution lets only the partner send, so those sellers' replies go out here.
// Buyer messages arrive on /webhooks/meta in Meta's own format, because
// CartHedge's app subscribes to the account at signup, and also on
// /webhooks/ycloud when YCloud's webhook is configured: whichever lands first
// is kept, the other is a duplicate by message id. Everything
// partner-specific lives in this file, so a partner switch touches only it.
var ycloudAPI = "https://api.ycloud.com/v2" // a var only so tests can point it at a stub

// ycloudSkew is how old a signed YCloud event may be. It bounds replay of a
// captured request; YCloud's own retries are re-signed when they are sent.
const ycloudSkew = 5 * time.Minute

// VerifyYCloud checks a YCloud-Signature header ("t=unix,s=hex") against the
// raw body: HMAC-SHA256 over "t.body" with the endpoint's signing secret.
func VerifyYCloud(body []byte, header, secret string, now time.Time) bool {
	if secret == "" {
		return false
	}
	var ts string
	var sigs []string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			if ts != "" {
				return false
			}
			ts = v
		case "s":
			sigs = append(sigs, v)
		}
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	if d := now.Sub(time.Unix(sec, 0)); d > ycloudSkew || d < -ycloudSkew {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	want := mac.Sum(nil)
	for _, s := range sigs {
		if got, err := hex.DecodeString(s); err == nil && hmac.Equal(want, got) {
			return true
		}
	}
	return false
}

// parseYCloud reads a YCloud event into the same Inbound the Meta parser
// produces. Its routing key is the business number (to / from), not Meta's
// phone_number_id, so ExternalID carries that number in E.164 and the
// service resolves it. ContactID is the buyer's number without "+", the shape
// Meta's wa_id has, so both feeds land in the same thread.
func parseYCloud(body []byte) []Inbound {
	type message struct {
		Wamid string `json:"wamid"`
		From  string `json:"from"`
		To    string `json:"to"`
		Type  string `json:"type"`
		Text  struct {
			Body string `json:"body"`
		} `json:"text"`
		Image struct {
			Caption string `json:"caption"`
		} `json:"image"`
		Button struct {
			Text string `json:"text"`
		} `json:"button"`
		Interactive struct {
			ButtonReply struct {
				Title string `json:"title"`
			} `json:"button_reply"`
			ListReply struct {
				Title string `json:"title"`
			} `json:"list_reply"`
		} `json:"interactive"`
		CustomerProfile struct {
			Name string `json:"name"`
		} `json:"customerProfile"`
	}
	var ev struct {
		Type     string   `json:"type"`
		Inbound  *message `json:"whatsappInboundMessage"`
		Outbound *message `json:"whatsappMessage"`
	}
	if json.Unmarshal(body, &ev) != nil {
		return nil
	}
	digits := func(n string) string { return strings.TrimPrefix(e164(n), "+") }
	switch {
	case ev.Type == "whatsapp.inbound_message.received" && ev.Inbound != nil:
		m := ev.Inbound
		text := firstNonEmpty(m.Text.Body, m.Image.Caption, m.Interactive.ButtonReply.Title,
			m.Interactive.ListReply.Title, m.Button.Text)
		// a buyer hidden behind a username has no number to reply to
		if text = waText(m.Type, text); text == "" || m.From == "" || m.To == "" {
			return nil
		}
		return []Inbound{{Channel: "whatsapp", ExternalID: e164(m.To), ContactID: digits(m.From),
			Name: m.CustomerProfile.Name, MessageID: m.Wamid, Text: text}}
	case ev.Type == "whatsapp.smb.message.echoes" && ev.Outbound != nil:
		// the seller typing in the WhatsApp Business app (coexistence)
		m := ev.Outbound
		if m.Text.Body == "" || m.From == "" || m.To == "" {
			return nil
		}
		return []Inbound{{Channel: "whatsapp", ExternalID: e164(m.From), ContactID: digits(m.To),
			MessageID: m.Wamid, Text: m.Text.Body, Echo: true}}
	}
	return nil
}

// errPartner marks a refusal from YCloud; its detail is logged, never shown.
var errPartner = errors.New("ycloud request failed")

// partnerStatus is a YCloud answer outside 2xx, kept so callers can tell a
// missing template (404) from a failure.
type partnerStatus struct {
	code int
	msg  string
	body []byte
}

func (e *partnerStatus) Error() string { return e.msg }
func (e *partnerStatus) Unwrap() error { return errPartner }

// bindPartner tells YCloud about an account that just finished signup, which is
// what attaches its credit line. A number still on the WhatsApp Business app
// (coexistence) binds as smb; a fresh number binds as tp and is then registered.
func (c *Client) bindPartner(ctx context.Context, wabaID, phoneID string, onBizApp bool) error {
	if !onBizApp {
		var out struct {
			PaymentMethodAttached bool `json:"paymentMethodAttached"`
		}
		if err := c.ycloud(ctx, "/whatsapp/businessAccounts/"+wabaID+"/tp/bind", nil, &out); err != nil {
			return err
		}
		if !out.PaymentMethodAttached {
			return errors.New("the WhatsApp account has no billing attached — pick \"Create a new WhatsApp Business account\" in Meta's popup and try again")
		}
		return c.ycloud(ctx, "/whatsapp/phoneNumbers/"+wabaID+"/"+phoneID+"/register", nil, nil)
	}
	return c.ycloud(ctx, "/whatsapp/businessAccounts/"+wabaID+"/smb/bind", nil, nil)
}

// sendPartner delivers a text reply through YCloud. It addresses both sides by
// number in E.164 and returns Meta's message id, which the echo check matches.
func (c *Client) sendPartner(ctx context.Context, from, to, text string) (string, error) {
	var id string
	for _, part := range chunks(text, 4096) {
		var out struct {
			Wamid string `json:"wamid"`
		}
		err := c.ycloud(ctx, "/whatsapp/messages/sendDirectly", map[string]any{
			"from": e164(from), "to": e164(to), "type": "text", "text": map[string]string{"body": part},
		}, &out)
		if err != nil {
			return "", err
		}
		id = out.Wamid
	}
	return id, nil
}

// partnerTemplate is a message template's review status on the seller's
// WhatsApp account (APPROVED, PENDING, REJECTED, PAUSED…); found is false
// when the account has no template of that name and language.
func (c *Client) partnerTemplate(ctx context.Context, wabaID, name, lang string) (status string, found bool, err error) {
	var out struct {
		Status string `json:"status"`
	}
	err = c.ycloudDo(ctx, http.MethodGet, "/whatsapp/templates/"+wabaID+"/"+name+"/"+lang, nil, &out)
	if st := (*partnerStatus)(nil); errors.As(err, &st) && st.code == http.StatusNotFound {
		return "", false, nil
	}
	return out.Status, err == nil, err
}

// createPartnerTemplate submits a MARKETING template with a body for Meta's
// review and returns its status (normally PENDING).
func (c *Client) createPartnerTemplate(ctx context.Context, wabaID, name, lang, body string, example []string) (string, error) {
	var out struct {
		Status string `json:"status"`
	}
	err := c.ycloud(ctx, "/whatsapp/templates", map[string]any{
		"wabaId": wabaID, "name": name, "language": lang, "category": "MARKETING",
		"components": []map[string]any{{"type": "BODY", "text": body,
			"example": map[string]any{"body_text": [][]string{example}}}},
	}, &out)
	return out.Status, err
}

// sendPartnerTemplate delivers an approved template with its body
// parameters. YCloud answers once WhatsApp has the message; a "failed"
// answer is a refusal, not a send. It returns Meta's message id; a refusal is
// a *refusal carrying Meta's code.
func (c *Client) sendPartnerTemplate(ctx context.Context, from, to, name, lang string, params []string) (string, error) {
	ps := make([]map[string]string, len(params))
	for i, p := range params {
		ps[i] = map[string]string{"type": "text", "text": p}
	}
	var out struct {
		Wamid        string `json:"wamid"`
		Status       string `json:"status"`
		ErrorCode    any    `json:"errorCode"`
		ErrorMessage string `json:"errorMessage"`
	}
	err := c.ycloud(ctx, "/whatsapp/messages/sendDirectly", map[string]any{
		"from": e164(from), "to": e164(to), "type": "template",
		"template": map[string]any{"name": name, "language": map[string]string{"code": lang},
			"components": []map[string]any{{"type": "body", "parameters": ps}}},
	}, &out)
	if err == nil && out.Status == "failed" {
		return "", &refusal{code: codeOf(out.ErrorCode), msg: out.ErrorMessage}
	}
	if st := (*partnerStatus)(nil); errors.As(err, &st) {
		var e struct {
			Error struct {
				Code     any    `json:"code"`
				Message  string `json:"message"`
				WhatsApp struct {
					Code    any    `json:"code"`
					Message string `json:"message"`
				} `json:"whatsappApiError"`
			} `json:"error"`
		}
		json.Unmarshal(st.body, &e)
		r := &refusal{http: st.code, code: codeOf(e.Error.WhatsApp.Code), msg: e.Error.Message}
		if r.code == "" {
			r.code = codeOf(e.Error.Code)
		}
		return "", r
	}
	return out.Wamid, err
}

// refusal is WhatsApp (or the partner) turning one message down.
type refusal struct {
	http int    // the partner's HTTP status, 0 when it accepted the call
	code string // Meta's error code when there is one
	msg  string
}

func (r *refusal) Error() string {
	return fmt.Sprintf("ycloud refused: http %d code %s %s", r.http, r.code, r.msg)
}
func (r *refusal) Unwrap() error { return errPartner }

// codeOf reads an error code sent as a number or as text.
func codeOf(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case float64:
		return strconv.Itoa(int(c))
	}
	return ""
}

// partnerReport is WhatsApp's word on a message sent earlier.
type partnerReport struct {
	Wamid, Status, Code, Message string
}

// parseReport reads a YCloud whatsapp.message.updated event.
func parseReport(body []byte) (partnerReport, bool) {
	var ev struct {
		Type string `json:"type"`
		M    struct {
			Wamid        string `json:"wamid"`
			Status       string `json:"status"`
			ErrorCode    any    `json:"errorCode"`
			ErrorMessage string `json:"errorMessage"`
		} `json:"whatsappMessage"`
	}
	if json.Unmarshal(body, &ev) != nil || ev.Type != "whatsapp.message.updated" || ev.M.Wamid == "" {
		return partnerReport{}, false
	}
	return partnerReport{ev.M.Wamid, ev.M.Status, codeOf(ev.M.ErrorCode), ev.M.ErrorMessage}, true
}

// partnerNumbers is how many WhatsApp numbers YCloud holds for CartHedge,
// which is what its plan's channel limit counts. YCloud has no API to remove
// one: a number leaves only from its console (WhatsApp Accounts).
func (c *Client) partnerNumbers(ctx context.Context) (int, error) {
	var out struct {
		Total int `json:"total"`
	}
	err := c.ycloudDo(ctx, http.MethodGet, "/whatsapp/phoneNumbers?limit=1&includeTotal=true", nil, &out)
	return out.Total, err
}

func (c *Client) ycloud(ctx context.Context, path string, body, dst any) error {
	return c.ycloudDo(ctx, http.MethodPost, path, body, dst)
}

func (c *Client) ycloudDo(ctx context.Context, method, path string, body, dst any) error {
	if c.YCloudKey == "" {
		return errors.New("CartHedge-paid WhatsApp is not set up on this server")
	}
	var raw []byte // the bind and register calls take no body
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, ycloudAPI+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", c.YCloudKey)
	res, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", errPartner, err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	if res.StatusCode >= 300 {
		return &partnerStatus{code: res.StatusCode, body: out, msg: fmt.Sprintf("%v: %s returned %d: %s", errPartner, path, res.StatusCode, out)}
	}
	if dst == nil {
		return nil
	}
	return json.Unmarshal(out, dst)
}

// e164 turns "+91 98765 43210" or a WhatsApp id "919876543210" into "+919876543210".
func e164(number string) string {
	var b strings.Builder
	b.WriteByte('+')
	for _, r := range number {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
