package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/theoneandonlyenx/arrgo/internal/wanted"
)

// WantedSource is implemented by *wanted.Service.
type WantedSource interface {
	Cutoff(wanted.Kind) ([]wanted.Record, error)
	SearchAll(wanted.Kind) (int, error)
	Search(context.Context, int64) (bool, error)
}

func (h *Handler) SetWanted(source WantedSource) { h.wanted = source }

func (h *Handler) handleWantedCutoff(w http.ResponseWriter, r *http.Request) {
	if h.wanted == nil {
		http.Error(w, "cutoff unmet list unavailable", http.StatusServiceUnavailable)
		return
	}
	kind, err := wanted.ParseKind(r.URL.Query().Get("kind"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	records, err := h.wanted.Cutoff(kind)
	if err != nil {
		http.Error(w, "cutoff unmet list failed", http.StatusInternalServerError)
		return
	}
	if records == nil {
		records = []wanted.Record{}
	}
	renderJSON(w, map[string]any{"records": records, "total": len(records)})
}

func (h *Handler) handleWantedCutoffSearch(w http.ResponseWriter, r *http.Request) {
	if h.wanted == nil {
		http.Error(w, "cutoff unmet search unavailable", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		IntentID int64  `json:"intentId"`
		All      bool   `json:"all"`
		Kind     string `json:"kind"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if body.All {
		kind, err := wanted.ParseKind(body.Kind)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		queued, err := h.wanted.SearchAll(kind)
		if err != nil {
			http.Error(w, "cutoff unmet search failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]int{"queued": queued})
		return
	}
	if body.IntentID <= 0 {
		http.Error(w, "intentId or all is required", http.StatusBadRequest)
		return
	}
	grabbed, err := h.wanted.Search(r.Context(), body.IntentID)
	if errors.Is(err, wanted.ErrNotCutoffUnmet) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, "cutoff unmet search failed", http.StatusInternalServerError)
		return
	}
	renderJSON(w, map[string]bool{"grabbed": grabbed})
}

var _ WantedSource = (*wanted.Service)(nil)
