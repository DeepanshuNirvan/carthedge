package messaging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"carthedge/internal/audit"
	"carthedge/internal/httpx"
	"carthedge/internal/middleware"
	"carthedge/internal/secure"

	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
)

type Handler struct {
	svc         *Service
	client      *Client
	rdb         *redis.Client
	verifyToken string
	jwtSecret   string
	appBaseURL  string
	oauth       OAuthConfig
	// whatsappSellers: sellers may connect their own WhatsApp (config
	// WHATSAPP_SELLER_CHANNEL); off, WhatsApp is assisted and only
	// Instagram connects
	whatsappSellers bool
	// ycloudSecret signs YCloud's webhook (YCLOUD_WEBHOOK_SECRET)
	ycloudSecret string
	// maxSellers is YCloud's channel limit (WHATSAPP_MAX_SELLERS); 0 = none
	maxSellers int
	activity   *audit.Service
}

type HandlerDeps struct {
	Service             *Service
	Client              *Client
	Rdb                 *redis.Client
	VerifyToken         string
	JWTSecret           string
	AppBaseURL          string
	OAuth               OAuthConfig
	WhatsAppSellers     bool
	YCloudWebhookSecret string
	WhatsAppMaxSellers  int
	Activity            *audit.Service
}

func NewHandler(d HandlerDeps) *Handler {
	return &Handler{svc: d.Service, client: d.Client, rdb: d.Rdb, verifyToken: d.VerifyToken,
		jwtSecret: d.JWTSecret, appBaseURL: d.AppBaseURL, oauth: d.OAuth, whatsappSellers: d.WhatsAppSellers,
		ycloudSecret: d.YCloudWebhookSecret, maxSellers: d.WhatsAppMaxSellers, activity: d.Activity}
}

// errSlotsFull: every CartHedge-pays WhatsApp slot on the partner plan is taken.
var errSlotsFull = errors.New("WhatsApp connections are full right now. We have been told and will open more soon. Your store and Instagram keep working")

const ycloudCountKey = "ycloud:numbers"

// slotsUsed is how many CartHedge-pays numbers fill YCloud's plan: YCloud's
// own count (it still holds numbers no store uses), never below the stores
// connected here. YCloud's answer is cached a minute; Settings asks per load.
func (h *Handler) slotsUsed(ctx context.Context) int {
	used := h.svc.connectedPartners(ctx)
	n, err := h.rdb.Get(ctx, ycloudCountKey).Int()
	if err != nil {
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if n, err = h.client.partnerNumbers(c); err != nil {
			h.svc.log.Warn("ycloud number count failed", "err", err)
		} else {
			h.rdb.Set(ctx, ycloudCountKey, n, time.Minute)
		}
	}
	return max(used, n)
}

// slotsFull says a seller cannot take a new CartHedge-pays slot. A seller who
// holds one already can always reconnect.
func (h *Handler) slotsFull(ctx context.Context, bizID string) bool {
	if h.maxSellers <= 0 || h.oauth.WASolutionID == "" || h.svc.PartnerPhone(ctx, bizID) != "" {
		return false
	}
	return h.slotsUsed(ctx) >= h.maxSellers
}

// WhatsAppBlocked says why this seller could not connect a CartHedge-paid
// WhatsApp number right now; nil when they can. Billing asks before selling
// the add-on.
func (h *Handler) WhatsAppBlocked(ctx context.Context, bizID string) error {
	if h.closed("whatsapp") {
		return errWhatsAppClosed
	}
	if h.slotsFull(ctx, bizID) {
		return errors.New("WhatsApp numbers are full on CartHedge right now. We are adding more; try again in a few days")
	}
	return nil
}

// errWhatsAppClosed: sellers cannot connect WhatsApp yet.
var errWhatsAppClosed = errors.New("Connecting WhatsApp opens soon. Until then, reply to buyers from your WhatsApp Business app")

// closed says a channel cannot be connected on this deployment.
func (h *Handler) closed(channel string) bool {
	return channel == "whatsapp" && !h.whatsappSellers
}

// Verify answers Meta's webhook subscription handshake.
func (h *Handler) Verify(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("hub.mode") == "subscribe" && h.verifyToken != "" && q.Get("hub.verify_token") == h.verifyToken {
		// echoed back as text: never let a browser sniff it into a page
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte(q.Get("hub.challenge")))
		return
	}
	http.Error(w, "verification failed", http.StatusForbidden)
}

// Webhook ingests inbound DMs from Meta. A fast 200 is required, so parsing is
// best-effort after the signature check.
func (h *Handler) Webhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 3<<20))
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, "unreadable body")
		return
	}
	if !h.client.VerifySignature(body, r.Header.Get("X-Hub-Signature-256")) {
		httpx.Err(w, http.StatusUnauthorized, "bad signature")
		return
	}
	h.svc.Receive(r.Context(), body)
	httpx.OK(w, httpx.M{"ok": true})
}

// YCloudWebhook ingests buyer messages for sellers on "CartHedge pays", as
// YCloud forwards them. Without a signing secret it refuses everything.
func (h *Handler) YCloudWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, "unreadable body")
		return
	}
	if !VerifyYCloud(body, r.Header.Get("YCloud-Signature"), h.ycloudSecret, time.Now()) {
		httpx.Err(w, http.StatusUnauthorized, "bad signature")
		return
	}
	h.svc.ReceivePartner(r.Context(), body)
	w.WriteHeader(http.StatusNoContent)
}

// Deauthorize runs when a seller removes CartHedge in Instagram's settings.
func (h *Handler) Deauthorize(w http.ResponseWriter, r *http.Request) {
	h.forget(w, r, false)
}

// DataDeletion runs when a seller asks Meta to delete their data. Meta needs a
// status URL and a confirmation code back.
func (h *Handler) DataDeletion(w http.ResponseWriter, r *http.Request) {
	if !h.forget(w, r, true) {
		return
	}
	code := secure.Token(8)
	httpx.OK(w, httpx.M{"url": h.appBaseURL + "/data-deletion?code=" + code, "confirmation_code": code})
}

func (h *Handler) forget(w http.ResponseWriter, r *http.Request, purge bool) bool {
	igID, ok := h.client.SignedUser(r.FormValue("signed_request"))
	if !ok {
		httpx.Err(w, http.StatusBadRequest, "bad signed request")
		return false
	}
	if err := h.svc.ForgetInstagram(r.Context(), igID, purge); err != nil {
		httpx.Err(w, http.StatusInternalServerError, "could not process the request")
		return false
	}
	if !purge {
		httpx.OK(w, httpx.M{"ok": true})
	}
	return true
}

// --- seller (authed) ---

func (h *Handler) ListChannels(w http.ResponseWriter, r *http.Request) {
	ctx, bizID := r.Context(), middleware.BusinessID(r.Context())
	items, err := h.svc.ListChannels(ctx, bizID)
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, "could not load channels")
		return
	}
	signup := h.signup()
	if signup != nil && !h.svc.can(ctx, bizID, "ai") {
		signup = nil // lapsed: Connect asks them to renew before Meta's popup, not after it
	}
	if signup != nil {
		signup["full"] = h.slotsFull(ctx, bizID)
	}
	httpx.OK(w, httpx.M{"channels": items,
		// the UI offers manual entry when a channel has no app credentials yet
		"oauth":           httpx.M{"whatsapp": h.oauth.enabled("whatsapp") && h.whatsappSellers, "instagram": h.oauth.enabled("instagram")},
		"whatsappChannel": h.whatsappSellers, "whatsappSignup": signup})
}

// signup is what Settings needs to open Meta's Embedded Signup popup; nil
// when it is not configured. solutionId is set only when "CartHedge pays" is.
func (h *Handler) signup() httpx.M {
	if !h.whatsappSellers || h.oauth.WAConfigID == "" || h.oauth.AppID == "" {
		return nil
	}
	return httpx.M{"appId": h.oauth.AppID, "configId": h.oauth.WAConfigID, "version": h.oauth.Version,
		"solutionId": h.oauth.WASolutionID}
}

// EmbeddedConnect finishes Embedded Signup. The popup hands back only a code,
// so the number, its account and its state all come from Meta with that code.
// billing is the seller's pick: "" their own Meta billing, "partner" CartHedge
// pays through YCloud (plans with waManaged). One WhatsApp per seller; a new
// signup replaces the old connection.
func (h *Handler) EmbeddedConnect(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code    string `json:"code"`
		Billing string `json:"billing"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	ctx := r.Context()
	if h.signup() == nil {
		httpx.Err(w, http.StatusConflict, errWhatsAppClosed.Error())
		return
	}
	// with a partner solution configured CartHedge pays for every seller:
	// sellers never add a card in Meta, whatever the request says
	partner := in.Billing == "partner" || h.oauth.WASolutionID != ""
	if partner && (h.oauth.WASolutionID == "" || !middleware.HasFeature(ctx, "waManaged")) {
		httpx.Err(w, http.StatusForbidden, "WhatsApp auto-replies are not on your plan. Upgrade in Billing to connect your number.")
		return
	}
	bizID := middleware.BusinessID(ctx)
	// ponytail: two sellers racing for the last slot can both pass; YCloud
	// then refuses the second bind, which fails cleanly below
	if partner && h.slotsFull(ctx, bizID) {
		if ok, _ := h.rdb.SetNX(ctx, "alert:waSlotsFull", "1", 6*time.Hour).Result(); ok {
			h.svc.alertAdmin("YCloud WhatsApp slots are full",
				fmt.Sprintf("A seller could not connect WhatsApp: all %d slots on the YCloud partner plan are in use.\n\n"+
					"Remove numbers no store uses in YCloud → WhatsApp → WhatsApp Accounts, or upgrade the plan "+
					"(Partners → Upgrade to TP Service) and raise WHATSAPP_MAX_SELLERS.", h.maxSellers))
		}
		httpx.Err(w, http.StatusConflict, errSlotsFull.Error())
		return
	}
	if in.Code == "" {
		httpx.Err(w, http.StatusBadRequest, "the WhatsApp signup did not finish. Try again")
		return
	}
	oldPhone := ""
	if partner {
		oldPhone = h.svc.PartnerPhone(ctx, bizID)
	}
	a, err := h.client.exchangeWhatsApp(ctx, h.oauth, in.Code, "")
	if err == nil {
		// refused before the partner bills it or the number is registered
		err = h.svc.Taken(ctx, middleware.BusinessID(ctx), "whatsapp", a.PhoneID, a.Phone)
	}
	billing := ""
	switch {
	case err != nil:
	case partner:
		billing = "partner"
		err = h.client.bindPartner(ctx, a.WabaID, a.PhoneID, a.OnBizApp)
	case !a.OnBizApp && !a.CloudAPI:
		// a fresh number cannot send until it is on the Cloud API; a number
		// kept on the Business app (coexistence) is registered already
		err = h.client.registerNumber(ctx, a.Token, a.PhoneID)
	}
	if err == nil {
		err = h.svc.ConnectChannel(ctx, middleware.BusinessID(ctx), "whatsapp", a.PhoneID, a.Token, a.Label, billing, a.Phone)
	}
	if errors.Is(err, errPartner) {
		h.svc.log.Error("whatsapp partner onboarding failed", "businessId", middleware.BusinessID(ctx), "err", err)
		err = errors.New("our WhatsApp partner did not accept the connection. Try again in a minute")
	}
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	if partner {
		h.afterPartnerConnect(ctx, oldPhone, a.Phone)
		h.svc.SetOfferAccount(middleware.BusinessID(ctx), a.WabaID)
	}
	audit.Target(ctx, "whatsapp", "whatsapp")
	audit.Note(ctx, "account", a.Label)
	httpx.OK(w, httpx.M{"ok": true})
}

// afterPartnerConnect keeps the owner ahead of YCloud's channel limit: a
// replaced number still sits in YCloud, and two slots left is time to act.
func (h *Handler) afterPartnerConnect(ctx context.Context, oldPhone, newPhone string) {
	if oldPhone != "" && oldPhone != newPhone {
		h.svc.FreeSlot(oldPhone, "switched to another WhatsApp number")
	}
	h.rdb.Del(ctx, ycloudCountKey)
	if h.maxSellers <= 0 {
		return
	}
	if used := h.slotsUsed(ctx); used >= h.maxSellers-2 {
		h.svc.alertAdmin(fmt.Sprintf("YCloud WhatsApp slots: %d of %d used", used, h.maxSellers),
			"New sellers cannot connect WhatsApp once every slot is used.\n\n"+
				"Remove numbers no store uses in YCloud → WhatsApp → WhatsApp Accounts, or upgrade the plan "+
				"(Partners → Upgrade to TP Service) and raise WHATSAPP_MAX_SELLERS.")
	}
}

// ConnectURL starts the OAuth handshake. The state is a short-lived signed
// token: the callback arrives as a plain browser redirect with no session, so
// the business id has to travel inside it, and a one-time Redis key stops it
// being replayed.
func (h *Handler) ConnectURL(w http.ResponseWriter, r *http.Request) {
	channel := r.PathValue("channel")
	if h.closed(channel) {
		httpx.Err(w, http.StatusConflict, errWhatsAppClosed.Error())
		return
	}
	nonce := secure.Token(16)
	// who pressed Connect comes back with it, for the shop's activity log
	who := middleware.Who(r.Context())
	state, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": middleware.BusinessID(r.Context()), "channel": channel,
		"jti": nonce, "exp": time.Now().Add(oauthStateTTL).Unix(),
		"staff": who.StaffID, "name": who.Name, "role": who.Role, "sid": who.SessionID,
	}).SignedString([]byte(h.jwtSecret))
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, "could not start the connection")
		return
	}
	authorizeURL, err := h.oauth.AuthorizeURL(channel, state)
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	h.rdb.Set(r.Context(), "oauthState:"+nonce, "1", oauthStateTTL)
	httpx.OK(w, httpx.M{"url": authorizeURL})
}

// OAuthCallback is where Meta returns the seller. It is public by necessity, so
// every claim of identity comes from the signed state.
func (h *Handler) OAuthCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	bizID, channel, who, err := h.readState(r, q.Get("state"))
	if err != nil {
		http.Redirect(w, r, h.settingsURL("", "That connection link expired. Start again from Settings."), http.StatusFound)
		return
	}
	if q.Get("code") == "" {
		reason := q.Get("error_description")
		if reason == "" {
			reason = "The connection was cancelled."
		}
		http.Redirect(w, r, h.settingsURL("", reason), http.StatusFound)
		return
	}
	if h.closed(channel) {
		http.Redirect(w, r, h.settingsURL("", errWhatsAppClosed.Error()), http.StatusFound)
		return
	}
	externalID, token, name, err := h.client.ExchangeCode(r.Context(), h.oauth, channel, q.Get("code"))
	if err == nil {
		err = h.svc.ConnectChannel(r.Context(), bizID, channel, externalID, token, name, "", "")
	}
	if err != nil {
		http.Redirect(w, r, h.settingsURL("", err.Error()), http.StatusFound)
		return
	}
	if h.activity != nil {
		h.activity.Write(r.Context(), bizID, who, r, &audit.Entry{Action: "channel.connect", TargetID: channel, Target: channel,
			Detail: map[string]any{"account": name}})
	}
	http.Redirect(w, r, h.settingsURL(channel, ""), http.StatusFound)
}

func (h *Handler) readState(r *http.Request, raw string) (bizID, channel string, who *middleware.Person, err error) {
	token, err := jwt.Parse(raw, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected signing method")
		}
		return []byte(h.jwtSecret), nil
	}, jwt.WithValidMethods([]string{"HS256"}))
	if err != nil || !token.Valid {
		return "", "", nil, errors.New("invalid state")
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return "", "", nil, errors.New("invalid state")
	}
	nonce, _ := claims["jti"].(string)
	if h.rdb.Del(r.Context(), "oauthState:"+nonce).Val() != 1 {
		return "", "", nil, errors.New("state already used")
	}
	bizID, _ = claims["sub"].(string)
	channel, _ = claims["channel"].(string)
	if bizID == "" || channel == "" {
		return "", "", nil, errors.New("invalid state")
	}
	text := func(k string) string { s, _ := claims[k].(string); return s }
	who = &middleware.Person{StaffID: text("staff"), Name: text("name"), Role: text("role"), SessionID: text("sid")}
	// a login removed or taken over while Meta's page was open connects nothing
	if who.SessionID != "" {
		var live bool
		if h.svc.pool.QueryRow(r.Context(), `select exists(select 1 from login_sessions where id=$1 and business_id=$2)`,
			who.SessionID, bizID).Scan(&live) != nil || !live {
			return "", "", nil, errors.New("signed out")
		}
	}
	return bizID, channel, who, nil
}

func (h *Handler) settingsURL(connected, failure string) string {
	q := url.Values{}
	if connected != "" {
		q.Set("connected", connected)
	}
	if failure != "" {
		q.Set("connectError", failure)
	}
	return h.appBaseURL + "/app/settings?" + q.Encode()
}

func (h *Handler) Connect(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Channel     string `json:"channel"`
		ExternalID  string `json:"externalId"`
		AccessToken string `json:"accessToken"`
		DisplayName string `json:"displayName"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	if h.closed(in.Channel) {
		httpx.Err(w, http.StatusConflict, errWhatsAppClosed.Error())
		return
	}
	// typed by hand, so proven before it becomes a routing key (OAuth reads
	// the id from the token itself)
	if err := h.client.Owns(r.Context(), in.Channel, in.ExternalID, in.AccessToken); err != nil {
		httpx.Err(w, http.StatusBadRequest, "that access token does not belong to this account id: "+err.Error())
		return
	}
	if err := h.svc.ConnectChannel(r.Context(), middleware.BusinessID(r.Context()),
		in.Channel, in.ExternalID, in.AccessToken, in.DisplayName, "", ""); err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	audit.Target(r.Context(), in.Channel, in.Channel)
	audit.Note(r.Context(), "account", in.DisplayName)
	httpx.OK(w, httpx.M{"ok": true})
}

func (h *Handler) Disconnect(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Disconnect(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("channel")); err != nil {
		httpx.Err(w, http.StatusInternalServerError, "could not disconnect")
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}

func (h *Handler) ListConversations(w http.ResponseWriter, r *http.Request) {
	limit, offset := httpx.Page(r)
	items, err := h.svc.ListConversations(r.Context(), middleware.BusinessID(r.Context()), limit, offset)
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, "could not load conversations")
		return
	}
	httpx.OK(w, httpx.M{"conversations": items})
}

func (h *Handler) Conversation(w http.ResponseWriter, r *http.Request) {
	out, err := h.svc.Conversation(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id"))
	if err != nil {
		httpx.Err(w, http.StatusNotFound, err.Error())
		return
	}
	httpx.OK(w, out)
}

// SetAI pauses or resumes the DM assistant on one chat.
func (h *Handler) SetAI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Paused bool `json:"paused"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	if err := h.svc.SetAIPaused(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id"), in.Paused); err != nil {
		httpx.Err(w, http.StatusNotFound, err.Error())
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}

func (h *Handler) Reply(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text string `json:"text"`
		Seen string `json:"seen"` // id of the newest message on their screen
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	if err := h.svc.Reply(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id"), in.Text, in.Seen); err != nil {
		httpx.ErrOrInternal(w, http.StatusBadRequest, err)
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}
