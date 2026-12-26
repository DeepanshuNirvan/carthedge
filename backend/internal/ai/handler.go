package ai

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"carthedge/internal/httpx"
	"carthedge/internal/middleware"
)

// input caps for the paid model calls
const (
	maxPaste    = 12000
	maxQuestion = 1000
)

type Handler struct {
	svc *Service
	// meter is the plan's AI allowance: the seller's own AI desk tools count
	// like drafts; nil = no cap
	meter Meter
}

// Meter is the plan's AI allowance (plan.Service).
type Meter interface {
	AIDraft(ctx context.Context, bizID, convID string) bool
	ChargeAI(ctx context.Context, bizID, convID string, halves int)
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// SetMeter caps the AI desk tools at the plan's AI allowance.
func (h *Handler) SetMeter(m Meter) { h.meter = m }

// errAIUsedUp answers a desk tool once the period's AI chats are spent.
const errAIUsedUp = "your AI chats for this period are used up: add a chat pack in Billing or upgrade your plan"

// allowed checks the allowance before a paid model call.
func (h *Handler) allowed(ctx context.Context, w http.ResponseWriter, bizID string) bool {
	if h.meter == nil || h.meter.AIDraft(ctx, bizID, "") {
		return true
	}
	// 429, not 402: 402 is the lapsed-plan paywall
	httpx.JSON(w, http.StatusTooManyRequests, httpx.M{"error": errAIUsedUp, "code": "aiAllowanceUsed"})
	return false
}

// used books one model call (half a reply) after it succeeded. A practice
// answer is two calls and books a whole reply.
func (h *Handler) used(ctx context.Context, bizID string) {
	if h.meter != nil {
		h.meter.ChargeAI(ctx, bizID, "", 1)
	}
}

// failed answers a desk tool the model could not serve. The reason is for the
// log: "openai api error (500)" tells a seller nothing.
func (h *Handler) failed(w http.ResponseWriter, err error) {
	h.svc.log.Error("ai desk tool failed", "err", err)
	httpx.Err(w, http.StatusBadGateway, "the assistant could not answer just now. Try again")
}

// Parse drafts an order card from a pasted DM conversation.
func (h *Handler) Parse(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Conversation string `json:"conversation"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	// every character is paid for at the model; a chat this long is a paste of
	// the whole history, and the order is in the last part of it
	if strings.TrimSpace(in.Conversation) == "" {
		httpx.Err(w, http.StatusBadRequest, "paste the chat first")
		return
	}
	if len([]rune(in.Conversation)) > maxPaste {
		httpx.Err(w, http.StatusBadRequest, "that chat is too long. Paste just the part with the order (12,000 characters max)")
		return
	}
	ctx, bizID := r.Context(), middleware.BusinessID(r.Context())
	if !h.allowed(ctx, w, bizID) {
		return
	}
	draft, err := h.svc.ParseOrder(ctx, bizID, in.Conversation)
	if err != nil {
		h.failed(w, err)
		return
	}
	h.used(ctx, bizID)
	httpx.Created(w, draft)
}

func (h *Handler) ListDrafts(w http.ResponseWriter, r *http.Request) {
	limit, offset := httpx.Page(r)
	drafts, err := h.svc.ListDrafts(r.Context(), middleware.BusinessID(r.Context()), limit, offset)
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, "could not load drafts")
		return
	}
	if drafts == nil {
		drafts = []Draft{}
	}
	httpx.OK(w, httpx.M{"drafts": drafts})
}

// Confirm is the one-tap: draft becomes a live order. Body may carry the
// seller-edited draft as overrides.
func (h *Handler) Confirm(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Overrides *DraftData `json:"overrides"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	o, err := h.svc.ConfirmDraft(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id"), in.Overrides)
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	httpx.Created(w, o)
}

func (h *Handler) Discard(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DiscardDraft(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id")); err != nil {
		httpx.Err(w, http.StatusNotFound, err.Error())
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}

// Practice is the seller chatting with their own assistant before letting it
// loose on buyers: a real turn on the live catalog and settings that places
// nothing. The client carries the cart and stage between turns.
func (h *Handler) Practice(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Messages []struct {
			Who  string `json:"who"` // buyer | shop
			Text string `json:"text"`
		} `json:"messages"`
		Cart        Cart   `json:"cart"`
		Stage       string `json:"stage"`
		SummaryHash string `json:"summaryHash"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	if len(in.Messages) == 0 || len(in.Messages) > 40 {
		httpx.Err(w, http.StatusBadRequest, "send 1 to 40 messages")
		return
	}
	p := PracticeInput{Cart: in.Cart, Stage: in.Stage, SummaryHash: in.SummaryHash}
	for _, m := range in.Messages {
		if m.Who != "buyer" && m.Who != "shop" {
			httpx.Err(w, http.StatusBadRequest, "who must be buyer or shop")
			return
		}
		if len([]rune(m.Text)) > 1000 {
			httpx.Err(w, http.StatusBadRequest, "keep each message under 1,000 characters")
			return
		}
		p.Transcript = append(p.Transcript, ChatLine{Who: m.Who, Text: m.Text})
	}
	if !slices.Contains([]string{"", "open", "confirming", "awaiting_seller", "handoff"}, p.Stage) {
		httpx.Err(w, http.StatusBadRequest, "unknown stage")
		return
	}
	ctx, bizID := r.Context(), middleware.BusinessID(r.Context())
	if !h.allowed(ctx, w, bizID) {
		return
	}
	res, err := h.svc.Practice(ctx, bizID, p)
	if err != nil {
		h.failed(w, err)
		return
	}
	// a practice answer is a real one at the model: it counts like a reply
	if h.meter != nil {
		h.meter.ChargeAI(ctx, bizID, "", 2)
	}
	note := ""
	switch res.Action {
	case ActPlace:
		if len(res.Messages) == 0 {
			note = "In a real chat the order is placed now (auto-confirm is on) and the buyer gets the order link."
		} else {
			note = "In a real chat this order now waits on your AI desk for one tap."
		}
	case ActLead:
		note = "In a real chat this enquiry now lands on your Enquiries page and you get an alert."
	case ActHandoff:
		note = "In a real chat the assistant pauses here and alerts you: " + res.Handoff
	case ActSilent:
		note = "The assistant would stay quiet on this message."
	}
	httpx.OK(w, httpx.M{"messages": orEmptyStrings(res.Messages), "cart": res.Cart, "stage": res.Stage,
		"summaryHash": res.SummaryHash, "action": res.Action, "note": note})
}

func orEmptyStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// Reply suggests an answer to a buyer's pre-sales question.
func (h *Handler) Reply(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Question string `json:"question"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Question) == "" {
		httpx.Err(w, http.StatusBadRequest, "type the buyer's question first")
		return
	}
	if len([]rune(in.Question)) > maxQuestion {
		httpx.Err(w, http.StatusBadRequest, "keep the question under 1,000 characters")
		return
	}
	ctx, bizID := r.Context(), middleware.BusinessID(r.Context())
	if !h.allowed(ctx, w, bizID) {
		return
	}
	reply, err := h.svc.Reply(ctx, bizID, in.Question)
	if err != nil {
		h.failed(w, err)
		return
	}
	h.used(ctx, bizID)
	httpx.OK(w, httpx.M{"reply": reply})
}
