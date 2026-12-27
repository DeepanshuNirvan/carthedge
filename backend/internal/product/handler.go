package product

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"carthedge/internal/httpx"
	"carthedge/internal/middleware"
)

type Handler struct {
	svc *Service
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	products, err := h.svc.List(r.Context(), middleware.BusinessID(r.Context()), FilterFrom(r.URL.Query()))
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, "could not load products")
		return
	}
	if products == nil {
		products = []Product{}
	}
	httpx.OK(w, httpx.M{"products": products})
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	p, err := h.svc.Get(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id"))
	if err != nil {
		respondErr(w, err)
		return
	}
	httpx.OK(w, p)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	var in Input
	if !httpx.Bind(w, r, &in) {
		return
	}
	p, err := h.svc.Create(r.Context(), middleware.BusinessID(r.Context()), in)
	if err != nil {
		respondErr(w, err)
		return
	}
	httpx.Created(w, p)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	var in Input
	if !httpx.Bind(w, r, &in) {
		return
	}
	p, err := h.svc.Update(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id"), in)
	if err != nil {
		respondErr(w, err)
		return
	}
	httpx.OK(w, p)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Delete(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id")); err != nil {
		respondErr(w, err)
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}

// SetStock toggles availability and/or sets the counted quantity
// (stockQty: -1 leaves the product untracked).
func (h *Handler) SetStock(w http.ResponseWriter, r *http.Request) {
	var in struct {
		InStock  *bool `json:"inStock"`
		StockQty *int  `json:"stockQty"`
		StockWas *int  `json:"stockWas"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	if in.InStock == nil && in.StockQty == nil {
		httpx.Err(w, http.StatusBadRequest, "inStock or stockQty is required")
		return
	}
	if err := h.svc.SetStock(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id"), in.InStock, in.StockQty, in.StockWas); err != nil {
		respondErr(w, err)
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}

func (h *Handler) SetTrending(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Trending bool `json:"trending"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	if err := h.svc.SetTrending(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id"), in.Trending); err != nil {
		respondErr(w, err)
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}

// Bulk saves products sent as a JSON array, matched on SKU, for programs. A
// seller's sheet goes through ImportPreview and ImportSheet.
func (h *Handler) Bulk(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Products []Input `json:"products"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	res, err := h.svc.Bulk(r.Context(), middleware.BusinessID(r.Context()), in.Products)
	if err != nil {
		httpx.JSON(w, http.StatusBadRequest, httpx.M{"error": err.Error(), "created": res.Created, "updated": res.Updated})
		return
	}
	httpx.Created(w, res)
}

// maxSheet is the largest sheet file. The photos of a big import travel in the
// same request, and the proxy in front takes 6 MB.
const maxSheet = 4 << 20

// sheetFile reads the uploaded sheet; false when it has answered already.
func sheetFile(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSheet+(3<<20)/2)
	err := r.ParseMultipartForm(maxSheet)
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		httpx.Err(w, http.StatusBadRequest, sheetTooBig)
		return nil, false
	}
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, "the sheet did not arrive whole. Try again")
		return nil, false
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, "choose a sheet to upload")
		return nil, false
	}
	defer file.Close()
	if header.Size > maxSheet {
		httpx.Err(w, http.StatusBadRequest, sheetTooBig)
		return nil, false
	}
	data, err := io.ReadAll(file)
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, "the sheet did not arrive whole. Try again")
		return nil, false
	}
	return data, true
}

const sheetTooBig = "this file is over 4 MB, usually because photos are pasted inside it. Delete the photos from the sheet and upload it again: you add them in the next step"

// ImportPreview reads a sheet and answers what importing it would do.
func (h *Handler) ImportPreview(w http.ResponseWriter, r *http.Request) {
	data, ok := sheetFile(w, r)
	if !ok {
		return
	}
	preview, err := h.svc.PreviewImport(r.Context(), middleware.BusinessID(r.Context()), data)
	if err != nil {
		httpx.ErrOrInternal(w, http.StatusBadRequest, err)
		return
	}
	httpx.OK(w, preview)
}

// ImportSheet saves the sheet the seller checked. A long one takes several
// calls: each answers where the next one carries on.
func (h *Handler) ImportSheet(w http.ResponseWriter, r *http.Request) {
	data, ok := sheetFile(w, r)
	if !ok {
		return
	}
	opt := ImportOptions{KeepStock: r.FormValue("keepStock") == "true"}
	opt.From, _ = strconv.Atoi(r.FormValue("from"))
	opt.To, _ = strconv.Atoi(r.FormValue("to"))
	if photos := r.FormValue("photos"); photos != "" {
		if err := json.Unmarshal([]byte(photos), &opt.Photos); err != nil {
			httpx.Err(w, http.StatusBadRequest, "the photos did not arrive whole. Try again")
			return
		}
	}
	res, err := h.svc.ImportSheet(r.Context(), middleware.BusinessID(r.Context()), data, opt)
	if errors.Is(err, ErrImportRunning) {
		httpx.Err(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		httpx.ErrOrInternal(w, http.StatusBadRequest, err)
		return
	}
	httpx.OK(w, res)
}

// ImportTemplate is the empty sheet a seller fills: ?kind=service for services.
func (h *Handler) ImportTemplate(w http.ResponseWriter, r *http.Request) {
	name, kind := "carthedge-products.xlsx", KindProduct
	if r.URL.Query().Get("kind") == KindService {
		name, kind = "carthedge-services.xlsx", KindService
	}
	data, err := Template(kind)
	sendSheet(w, name, data, err)
}

// ExportSheet is the catalog in the same columns: change it and upload it back.
func (h *Handler) ExportSheet(w http.ResponseWriter, r *http.Request) {
	name, kind := "my-products.xlsx", KindProduct
	if r.URL.Query().Get("kind") == KindService {
		name, kind = "my-services.xlsx", KindService
	}
	data, err := h.svc.ExportSheet(r.Context(), middleware.BusinessID(r.Context()), kind)
	sendSheet(w, name, data, err)
}

func sendSheet(w http.ResponseWriter, name string, data []byte, err error) {
	if err != nil {
		httpx.ErrOrInternal(w, http.StatusBadRequest, err)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Write(data)
}

// LowStock powers the restock queue: tracked products at or under ?threshold=.
func (h *Handler) LowStock(w http.ResponseWriter, r *http.Request) {
	threshold := 5
	if n, err := strconv.Atoi(r.URL.Query().Get("threshold")); err == nil && n >= 0 && n <= 1_000_000 {
		threshold = n
	}
	products, err := h.svc.LowStock(r.Context(), middleware.BusinessID(r.Context()), threshold)
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, "could not load low stock")
		return
	}
	if products == nil {
		products = []Product{}
	}
	httpx.OK(w, httpx.M{"products": products, "threshold": threshold})
}

func (h *Handler) CreateOffer(w http.ResponseWriter, r *http.Request) {
	var in Offer
	if !httpx.Bind(w, r, &in) {
		return
	}
	offer, err := h.svc.CreateOffer(r.Context(), middleware.BusinessID(r.Context()), in)
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	httpx.Created(w, offer)
}

func (h *Handler) ListOffers(w http.ResponseWriter, r *http.Request) {
	offers, err := h.svc.ListOffers(r.Context(), middleware.BusinessID(r.Context()))
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, "could not load offers")
		return
	}
	if offers == nil {
		offers = []Offer{}
	}
	httpx.OK(w, httpx.M{"offers": offers})
}

func (h *Handler) UpdateOffer(w http.ResponseWriter, r *http.Request) {
	var in Offer
	if !httpx.Bind(w, r, &in) {
		return
	}
	if err := h.svc.UpdateOffer(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id"), in); err != nil {
		httpx.ErrOrInternal(w, http.StatusBadRequest, err)
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}

func (h *Handler) DeleteOffer(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteOffer(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id")); err != nil {
		httpx.Err(w, http.StatusNotFound, err.Error())
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}

func (h *Handler) SetOfferActive(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Active bool `json:"active"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	if err := h.svc.SetOfferActive(r.Context(), middleware.BusinessID(r.Context()), r.PathValue("id"), in.Active); err != nil {
		httpx.Err(w, http.StatusNotFound, err.Error())
		return
	}
	httpx.OK(w, httpx.M{"ok": true})
}

func respondErr(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotFound) {
		httpx.Err(w, http.StatusNotFound, err.Error())
		return
	}
	httpx.ErrOrInternal(w, http.StatusBadRequest, err)
}
