package team

import (
	"errors"
	"net/http"

	"carthedge/internal/httpx"
	"carthedge/internal/middleware"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func fail(w http.ResponseWriter, err error) {
	var full NoSeat
	switch {
	case errors.As(err, &full):
		httpx.JSON(w, http.StatusConflict, httpx.M{"error": string(full), "code": "noSeat"})
	case errors.Is(err, ErrNotFound):
		httpx.Err(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errAdminOnly):
		httpx.JSON(w, http.StatusForbidden, httpx.M{"error": err.Error(), "code": "notAllowed"})
	default:
		httpx.ErrOrInternal(w, http.StatusBadRequest, err)
	}
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	v, err := h.svc.List(r.Context(), middleware.BusinessID(r.Context()))
	if err != nil {
		httpx.ErrOrInternal(w, http.StatusInternalServerError, err)
		return
	}
	httpx.OK(w, v)
}

func (h *Handler) Add(w http.ResponseWriter, r *http.Request) {
	var in Input
	if !httpx.Bind(w, r, &in) {
		return
	}
	m, link, err := h.svc.Add(r.Context(), middleware.BusinessID(r.Context()), in)
	if err != nil {
		fail(w, err)
		return
	}
	httpx.Created(w, httpx.M{"member": m, "link": link})
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	var in Input
	if !httpx.Bind(w, r, &in) {
		return
	}
	m, err := h.svc.Update(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id"), in)
	if err != nil {
		fail(w, err)
		return
	}
	httpx.OK(w, m)
}

func (h *Handler) Pause(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Paused bool `json:"paused"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	m, err := h.svc.Pause(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id"), in.Paused)
	if err != nil {
		fail(w, err)
		return
	}
	httpx.OK(w, m)
}

func (h *Handler) NewLink(w http.ResponseWriter, r *http.Request) {
	m, link, err := h.svc.NewLink(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	httpx.OK(w, httpx.M{"member": m, "link": link})
}

func (h *Handler) SetPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	m, err := h.svc.SetPassword(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id"), in.Password)
	if err != nil {
		fail(w, err)
		return
	}
	httpx.OK(w, httpx.M{"member": m})
}

func (h *Handler) Remove(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Remove(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}
