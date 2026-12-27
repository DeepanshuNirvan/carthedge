package plan

import (
	"net/http"
	"strings"

	"carthedge/internal/audit"
	"carthedge/internal/httpx"
	"carthedge/internal/invoice"
	"carthedge/internal/middleware"
)

type Handler struct {
	svc *Service
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// List is the public price list: plans before GST, the GST CartHedge adds
// (0 while not registered), the WhatsApp add-on and the top-up packs.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	plans, err := h.svc.List(r.Context())
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, "could not load plans")
		return
	}
	httpx.OK(w, httpx.M{"plans": plans, "gstRate": invoice.PlatformGSTRate(r.Context(), h.svc.pool),
		"whatsappAddon": WhatsAppAddon, "whatsappAddonChats": WhatsAppAddonChats, "packs": h.svc.Packs()})
}

func (h *Handler) Current(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	bizID := middleware.BusinessID(ctx)
	sub, err := h.svc.Current(ctx, bizID)
	if err != nil {
		httpx.Err(w, http.StatusNotFound, "no subscription found")
		return
	}
	// a helper's app needs what the plan opens, not what it costs
	if !middleware.Who(ctx).Admin() {
		httpx.OK(w, httpx.M{"subscription": httpx.M{"planCode": sub.PlanCode, "planName": sub.PlanName, "status": sub.Status,
			"startsAt": sub.StartsAt, "endsAt": sub.EndsAt, "resetsAt": sub.ResetsAt, "capabilities": sub.Capabilities,
			"aiStopped": sub.AIStopped, "aiDraftsStopped": sub.AIDraftsStopped}})
		return
	}
	// surface what renewal will actually cost, quota overage and GST included
	o, _ := h.svc.Overage(ctx, bizID)
	out := httpx.M{"subscription": sub, "overageFee": o.Fee, "overageOrders": o.Orders}
	if q, err := h.svc.Quote(ctx, bizID, sub.PlanCode, sub.WhatsAppAddon); err == nil {
		out["renewal"] = q
	}
	httpx.OK(w, out)
}

// Quote prices a plan (and the WhatsApp add-on) for this seller before they pay.
func (h *Handler) Quote(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q, err := h.svc.Quote(ctx, middleware.BusinessID(ctx), r.URL.Query().Get("plan"), r.URL.Query().Get("whatsapp") == "1")
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	httpx.OK(w, q)
}

func (h *Handler) Checkout(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PlanCode string `json:"planCode"`
		WhatsApp bool   `json:"whatsapp"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	out, err := h.svc.Checkout(r.Context(), middleware.BusinessID(r.Context()), in.PlanCode, in.WhatsApp)
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	audit.Target(r.Context(), "", in.PlanCode)
	httpx.OK(w, out)
}

// Topup starts a one-time pack payment; Verify settles it like a plan.
func (h *Handler) Topup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Pack string `json:"pack"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	out, err := h.svc.TopupCheckout(r.Context(), middleware.BusinessID(r.Context()), in.Pack)
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	audit.Target(r.Context(), "", in.Pack)
	httpx.OK(w, out)
}

func (h *Handler) Verify(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RazorpayOrderID   string `json:"razorpayOrderId"`
		RazorpayPaymentID string `json:"razorpayPaymentId"`
		Signature         string `json:"signature"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	if err := h.svc.VerifyCheckout(r.Context(), middleware.BusinessID(r.Context()), in.RazorpayOrderID, in.RazorpayPaymentID, in.Signature); err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}

func (h *Handler) StartAutopay(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PlanCode string `json:"planCode"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	out, err := h.svc.StartAutopay(r.Context(), middleware.BusinessID(r.Context()), in.PlanCode)
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	httpx.OK(w, out)
}

func (h *Handler) VerifyAutopay(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RazorpayPaymentID      string `json:"razorpayPaymentId"`
		RazorpaySubscriptionID string `json:"razorpaySubscriptionId"`
		Signature              string `json:"signature"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	if err := h.svc.VerifyAutopay(r.Context(), middleware.BusinessID(r.Context()), in.RazorpayPaymentID,
		in.RazorpaySubscriptionID, in.Signature); err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}

func (h *Handler) CancelAutopay(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.CancelAutopay(r.Context(), middleware.BusinessID(r.Context())); err != nil {
		httpx.Err(w, http.StatusBadGateway, err.Error())
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}

func (h *Handler) Cancel(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Cancel(r.Context(), middleware.BusinessID(r.Context())); err != nil {
		httpx.Err(w, http.StatusInternalServerError, "could not cancel")
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}

func (h *Handler) CustomRequest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Message        string `json:"message"`
		ExpectedOrders int    `json:"expectedOrders"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	in.Message = strings.TrimSpace(in.Message)
	if n := len([]rune(in.Message)); n < 10 || n > 2000 || in.ExpectedOrders < 0 {
		httpx.Err(w, http.StatusBadRequest, "tell us what you need in 10 to 2000 characters")
		return
	}
	if err := h.svc.CustomRequest(r.Context(), middleware.BusinessID(r.Context()), in.Message, in.ExpectedOrders); err != nil {
		httpx.Err(w, http.StatusInternalServerError, "could not submit request")
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}
