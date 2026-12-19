package messaging

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func ycloudSign(body []byte, secret string, at time.Time) string {
	ts := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	return "t=" + ts + ",s=" + hex.EncodeToString(mac.Sum(nil))
}

// Only a fresh request signed with our secret over the exact body gets in.
func TestVerifyYCloud(t *testing.T) {
	body := []byte(`{"id":"evt_1","type":"whatsapp.inbound_message.received"}`)
	now := time.Now()
	good := ycloudSign(body, "whsec_a", now)
	if !VerifyYCloud(body, good, "whsec_a", now) {
		t.Fatal("valid signature refused")
	}
	for name, tc := range map[string]struct {
		body   []byte
		header string
		secret string
	}{
		"other secret":    {body, good, "whsec_b"},
		"no secret set":   {body, good, ""},
		"changed body":    {[]byte(strings.Replace(string(body), "evt_1", "evt_2", 1)), good, "whsec_a"},
		"stale":           {body, ycloudSign(body, "whsec_a", now.Add(-10*time.Minute)), "whsec_a"},
		"from the future": {body, ycloudSign(body, "whsec_a", now.Add(10*time.Minute)), "whsec_a"},
		"missing header":  {body, "", "whsec_a"},
		"two timestamps":  {body, good + ",t=1", "whsec_a"},
		"garbage":         {body, "t=abc,s=zz", "whsec_a"},
	} {
		if VerifyYCloud(tc.body, tc.header, tc.secret, now) {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A YCloud inbound becomes the same Inbound a Meta webhook gives: the buyer as
// wa_id digits (so both feeds share one thread) and the business number as
// the key the service resolves.
func TestParseYCloud(t *testing.T) {
	in := parseYCloud([]byte(`{"id":"evt_1","type":"whatsapp.inbound_message.received","whatsappInboundMessage":{
		"id":"m1","wamid":"wamid.ABC","wabaId":"W1","from":"+919812345670","to":"+919000000000",
		"customerProfile":{"name":"Priya"},"type":"text","text":{"body":"pink kurti M hai?"}}}`))
	if len(in) != 1 || in[0].Channel != "whatsapp" || in[0].ExternalID != "+919000000000" || in[0].ContactID != "919812345670" ||
		in[0].MessageID != "wamid.ABC" || in[0].Name != "Priya" || in[0].Text != "pink kurti M hai?" || in[0].Echo {
		t.Fatalf("inbound: %+v", in)
	}
	photo := parseYCloud([]byte(`{"type":"whatsapp.inbound_message.received","whatsappInboundMessage":{
		"wamid":"wamid.P","from":"+919812345670","to":"+919000000000","type":"image","image":{"caption":"ye wala"}}}`))
	if len(photo) != 1 || photo[0].Text != "[sent a photo] ye wala" {
		t.Fatalf("photo caption: %+v", photo)
	}
	echo := parseYCloud([]byte(`{"type":"whatsapp.smb.message.echoes","whatsappMessage":{
		"wamid":"wamid.E","from":"+919000000000","to":"+919812345670","type":"text","text":{"body":"main dekh leti hoon"}}}`))
	if len(echo) != 1 || !echo[0].Echo || echo[0].ExternalID != "+919000000000" || echo[0].ContactID != "919812345670" {
		t.Fatalf("echo: %+v", echo)
	}
	for name, body := range map[string]string{
		"status update": `{"type":"whatsapp.message.updated","whatsappMessage":{"wamid":"w","from":"+1","to":"+2","status":"delivered"}}`,
		"no text":       `{"type":"whatsapp.inbound_message.received","whatsappInboundMessage":{"wamid":"w","from":"+1","to":"+2","type":"sticker"}}`,
		"username only": `{"type":"whatsapp.inbound_message.received","whatsappInboundMessage":{"wamid":"w","to":"+2","type":"text","text":{"body":"hi"}}}`,
		"not json":      `nope`,
		"group message": `{"type":"whatsapp.group.inbound_message.received","whatsappInboundMessage":{"wamid":"w","from":"+1","to":"+2","text":{"body":"hi"}}}`,
	} {
		if got := parseYCloud([]byte(body)); len(got) != 0 {
			t.Errorf("%s: want nothing, got %+v", name, got)
		}
	}
}

// Without a secret, or with a bad signature, the route refuses before any
// work; the service is never reached (it is nil here).
func TestYCloudWebhookRefusesUnsigned(t *testing.T) {
	for _, secret := range []string{"", "whsec_a"} {
		h := NewHandler(HandlerDeps{YCloudWebhookSecret: secret})
		r := httptest.NewRequest(http.MethodPost, "/webhooks/ycloud", strings.NewReader(`{"type":"x"}`))
		r.Header.Set("YCloud-Signature", "t=1,s=00")
		w := httptest.NewRecorder()
		h.YCloudWebhook(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("secret %q: want 401, got %d", secret, w.Code)
		}
	}
}

// With a partner solution set, a request asking for the seller's own Meta
// billing still goes the CartHedge-pays way, so a plan without waManaged is
// refused before Meta is called.
func TestEmbeddedConnectAlwaysPartnerWithSolution(t *testing.T) {
	h := NewHandler(HandlerDeps{WhatsAppSellers: true,
		OAuth: OAuthConfig{AppID: "a", AppSecret: "s", WAConfigID: "c", WASolutionID: "sol"}})
	r := httptest.NewRequest(http.MethodPost, "/api/v1/channels/whatsapp/embedded", strings.NewReader(`{"code":"x","billing":""}`))
	w := httptest.NewRecorder()
	h.EmbeddedConnect(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("want 403 without waManaged, got %d %s", w.Code, w.Body)
	}
}
