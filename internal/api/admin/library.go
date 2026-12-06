package admin

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
)

func (h *Handler) handleLibraryHealth(w http.ResponseWriter, _ *http.Request) {
	if h.library == nil {
		http.Error(w, "library reconciliation is not configured", http.StatusServiceUnavailable)
		return
	}
	health, err := h.library.Health()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	renderJSON(w, health)
}

func (h *Handler) handleLibraryScan(w http.ResponseWriter, r *http.Request) {
	if h.library == nil {
		http.Error(w, "library reconciliation is not configured", http.StatusServiceUnavailable)
		return
	}
	scan, err := h.library.Scan(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	renderJSON(w, scan)
}

func (h *Handler) handleLibraryObservations(w http.ResponseWriter, r *http.Request) {
	if h.library == nil {
		http.Error(w, "library reconciliation is not configured", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid scan ID", http.StatusBadRequest)
		return
	}
	items, err := h.library.Observations(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	renderJSON(w, items)
}

func (h *Handler) handleLibraryAdopt(w http.ResponseWriter, r *http.Request) {
	if h.library == nil {
		http.Error(w, "library reconciliation is not configured", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid observation ID", http.StatusBadRequest)
		return
	}
	var request struct {
		IdempotencyKey string `json:"idempotencyKey"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "invalid adoption request", http.StatusBadRequest)
		return
	}
	observation, err := h.library.Adopt(id, request.IdempotencyKey)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	renderJSON(w, observation)
}
