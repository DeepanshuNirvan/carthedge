package messaging

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Instagram orders usually start as a story reply or a shared post, not a plain
// text DM. Those events used to be dropped, so the AI desk never saw them.
func TestParseWebhookInstagram(t *testing.T) {
	body := []byte(`{"object":"instagram","entry":[{"id":"SELLER_IG","messaging":[
		{"sender":{"id":"BUYER1","username":"priya"},"recipient":{"id":"SELLER_IG"},
		 "message":{"mid":"m1","text":"ye wala M size me hai?","reply_to":{"story":{"id":"s1"}}}},
		{"sender":{"id":"BUYER2"},"recipient":{"id":"SELLER_IG"},
		 "message":{"mid":"m2","attachments":[{"type":"share","payload":{"title":"Pink Kurti"}}]}},
		{"sender":{"id":"SELLER_IG"},"recipient":{"id":"BUYER1"},
		 "message":{"mid":"m3","text":"haan hai","is_echo":true}},
		{"sender":{"id":"BUYER3"},"recipient":{"id":"SELLER_IG"},
		 "message":{"mid":"m4","text":"oops","is_deleted":true}}]}]}`)

	got := parseWebhook(body)
	// the deleted message is dropped; the seller's echo comes back flagged
	if len(got) != 3 || got[0].Echo || got[1].Echo || !got[2].Echo {
		t.Fatalf("want 2 buyer messages then 1 echo: %+v", got)
	}
	if got[0].Text != "[replying to your story] ye wala M size me hai?" {
		t.Errorf("story reply lost its context: %q", got[0].Text)
	}
	if got[0].Name != "priya" || got[0].ExternalID != "SELLER_IG" || got[0].ContactID != "BUYER1" {
		t.Errorf("bad routing fields: %+v", got[0])
	}
	if got[1].Text != "[shared a post: Pink Kurti]" {
		t.Errorf("shared post lost its context: %q", got[1].Text)
	}
}

// WhatsApp image captions carry the order as often as a text body does.
func TestParseWebhookWhatsApp(t *testing.T) {
	body := []byte(`{"object":"whatsapp_business_account","entry":[{"id":"WABA","changes":[{"field":"messages","value":{
		"metadata":{"phone_number_id":"PN1"},
		"contacts":[{"profile":{"name":"Anita"},"wa_id":"919812345670"}],
		"messages":[
			{"from":"919812345670","id":"w1","type":"text","text":{"body":"kurti bhejo COD"}},
			{"from":"919812345670","id":"w2","type":"image","image":{"caption":"ye wala"}},
			{"from":"919812345670","id":"w3","type":"audio"},
			{"from":"919812345670","id":"w4","type":"image"},
			{"from":"919812345670","id":"w5","type":"reaction"}]}}]}]}`)

	got := parseWebhook(body)
	// a voice note or a bare photo still needs an answer; a reaction does not
	if len(got) != 4 {
		t.Fatalf("got %d inbound messages, want 4: %+v", len(got), got)
	}
	if got[2].Text != "[sent a voice note]" || got[3].Text != "[sent a photo]" {
		t.Errorf("media without words lost: %q, %q", got[2].Text, got[3].Text)
	}
	if got[0].Name != "Anita" || got[0].ExternalID != "PN1" {
		t.Errorf("bad routing fields: %+v", got[0])
	}
	if got[1].Text != "[sent a photo] ye wala" {
		t.Errorf("image caption lost: %q", got[1].Text)
	}
}

func TestPreviewKeepsValidUTF8(t *testing.T) {
	long := ""
	for i := 0; i < 200; i++ {
		long += "क"
	}
	got := preview(long)
	for _, r := range got {
		if r == '�' {
			t.Fatal("preview sliced through a multi-byte rune")
		}
	}
	if len([]rune(got)) != 121 { // 120 runes + the ellipsis
		t.Errorf("got %d runes, want 121", len([]rune(got)))
	}
}

func sign(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// WhatsApp signs with the Meta app secret, Instagram Login with the Instagram
// app secret. Both must pass; anything else must not.
func TestVerifySignatureEitherSecret(t *testing.T) {
	c := NewClient("", "metaSecret", "", "igSecret")
	body := `{"object":"instagram"}`
	if !c.VerifySignature([]byte(body), sign("metaSecret", body)) || !c.VerifySignature([]byte(body), sign("igSecret", body)) {
		t.Fatal("a webhook signed by one of our secrets was rejected")
	}
	if c.VerifySignature([]byte(body), sign("other", body)) || c.VerifySignature([]byte(body), "") {
		t.Fatal("a forged webhook was accepted")
	}
}

func TestSignedUser(t *testing.T) {
	c := NewClient("", "igSecret")
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"algorithm":"HMAC-SHA256","user_id":17841400000000001}`))
	mac := hmac.New(sha256.New, []byte("igSecret"))
	mac.Write([]byte(payload))
	good := base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) + "." + payload
	if id, ok := c.SignedUser(good); !ok || id != "17841400000000001" {
		t.Fatalf("got %q %v", id, ok)
	}
	if _, ok := c.SignedUser("AAAA." + payload); ok {
		t.Fatal("unsigned request accepted")
	}
}

// Webhooks route on user_id; id is app-scoped and matches nothing.
func TestIgMeUsesProfessionalID(t *testing.T) {
	for _, raw := range []string{
		`{"user_id":"1784","username":"shop","id":"999"}`,
		`{"user_id":1784,"username":"shop"}`,
		`{"data":[{"user_id":"1784","username":"shop"}]}`,
	} {
		var m igMe
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if id, name := m.account(); id != "1784" || name != "shop" {
			t.Errorf("%s: got %q %q", raw, id, name)
		}
	}
}

// Meta's dashboard "Test" (and some subscriptions) send a DM as one bare event
// under changes[].value instead of entry[].messaging[].
func TestParseWebhookInstagramChangesShape(t *testing.T) {
	body := []byte(`{"object":"instagram","entry":[{"id":"SELLER_IG","changes":[{"field":"messages","value":{
		"sender":{"id":"BUYER1"},"recipient":{"id":"SELLER_IG"},"timestamp":"1527459824",
		"message":{"mid":"m9","text":"pink kurti M size COD"}}}]}]}`)
	got := parseWebhook(body)
	if len(got) != 1 || got[0].Text != "pink kurti M size COD" || got[0].ContactID != "BUYER1" || got[0].ExternalID != "SELLER_IG" {
		t.Fatalf("changes-shaped DM lost: %+v", got)
	}
}

// The seller replying from the Instagram app arrives as an echo. It must be
// kept (addressed to the buyer) so the assistant can step back, not dropped.
func TestParseWebhookKeepsSellerEchoes(t *testing.T) {
	body := []byte(`{"object":"instagram","entry":[{"id":"SELLER_IG","messaging":[
		{"sender":{"id":"SELLER_IG"},"recipient":{"id":"BUYER1"},"message":{"mid":"e1","text":"haan M available hai","is_echo":true}}]}]}`)
	got := parseWebhook(body)
	if len(got) != 1 || !got[0].Echo || got[0].ContactID != "BUYER1" || got[0].Text != "haan M available hai" {
		t.Fatalf("echo lost or misrouted: %+v", got)
	}
}

func TestChunksRespectInstagramLimit(t *testing.T) {
	long := strings.Repeat("a", 900) + "\n\n" + strings.Repeat("b", 900)
	parts := chunks(long, 1000)
	if len(parts) != 2 || len([]rune(parts[0])) > 1000 || !strings.HasPrefix(parts[1], "b") {
		t.Fatalf("bad split: %d parts", len(parts))
	}
	if got := chunks("short", 1000); len(got) != 1 || got[0] != "short" {
		t.Fatalf("short text split: %v", got)
	}
}

func TestWhatsAppConnectClosedUntilSwitchedOn(t *testing.T) {
	h := NewHandler(HandlerDeps{OAuth: OAuthConfig{AppID: "a", AppSecret: "s", RedirectURL: "https://x.test/cb"}})
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/channels/whatsapp/connect-url", ""},
		{http.MethodPost, "/api/v1/channels", `{"channel":"whatsapp","externalId":"1","accessToken":"t"}`},
	} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		r.SetPathValue("channel", "whatsapp")
		w := httptest.NewRecorder()
		if tc.method == http.MethodGet {
			h.ConnectURL(w, r)
		} else {
			h.Connect(w, r)
		}
		if w.Code != http.StatusConflict {
			t.Errorf("%s %s: want 409 while WhatsApp is assisted, got %d", tc.method, tc.path, w.Code)
		}
	}
	if !h.closed("whatsapp") || h.closed("instagram") {
		t.Fatal("only WhatsApp waits for the switch")
	}
	if (&Handler{whatsappSellers: true}).closed("whatsapp") {
		t.Fatal("switched on, sellers connect WhatsApp")
	}
}

// A seller on coexistence types in the WhatsApp Business app: the echo must
// reach recordEcho (which pauses the assistant), routed to the buyer it went to.
// The partner addresses both sides in E.164 whatever shape the number came in.
func TestParseWhatsAppEchoAndE164(t *testing.T) {
	body := []byte(`{"object":"whatsapp_business_account","entry":[{"id":"WABA","changes":[{"field":"smb_message_echoes","value":{
		"metadata":{"phone_number_id":"PN1"},
		"message_echoes":[{"from":"919000000000","to":"919812345670","id":"e1","type":"text","text":{"body":"main dekh leti hoon"}}]}}]}]}`)
	got := parseWebhook(body)
	if len(got) != 1 || !got[0].Echo || got[0].ContactID != "919812345670" || got[0].ExternalID != "PN1" {
		t.Fatalf("echo not parsed for the buyer: %+v", got)
	}
	for in, want := range map[string]string{"+91 98765 43210": "+919876543210", "919812345670": "+919812345670"} {
		if e164(in) != want {
			t.Errorf("e164(%q) = %q, want %q", in, e164(in), want)
		}
	}
}

// Reconnecting must let a seller pick another Instagram account, not silently
// reuse whichever one the browser is logged into.
func TestInstagramAuthorizeForcesLogin(t *testing.T) {
	u, err := OAuthConfig{AppID: "a", AppSecret: "s", RedirectURL: "https://x/cb", Version: "v25.0"}.AuthorizeURL("instagram", "st")
	if err != nil || !strings.Contains(u, "force_reauth=true") {
		t.Fatalf("instagram authorize url lacks force_reauth: %q %v", u, err)
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection refused")
}

// Meta's token calls carry the app secret and access tokens in the URL, and Go
// prints the URL in a network error: neither may reach a seller or a log.
func TestNetworkErrorHidesSecrets(t *testing.T) {
	c := NewClient("", "s")
	c.hc = &http.Client{Transport: failingTransport{}}
	_, err := c.exchangeWhatsApp(context.Background(), OAuthConfig{AppID: "1", AppSecret: "topsecret", Version: "v25.0"}, "code", "")
	if err == nil || strings.Contains(err.Error(), "topsecret") || strings.Contains(err.Error(), "http") {
		t.Fatalf("network error reads %q", err)
	}
}
