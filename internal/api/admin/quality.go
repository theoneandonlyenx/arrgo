package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/quality"

	"github.com/go-chi/chi/v5"
)

func (h *Handler) handleListQualityProfiles(w http.ResponseWriter, r *http.Request) {
	profiles, err := h.qualityService.List()
	if err != nil {
		http.Error(w, "Failed to list profiles", http.StatusInternalServerError)
		return
	}
	renderJSON(w, profiles)
}

func (h *Handler) handleGetQualityDefinitions(w http.ResponseWriter, r *http.Request) {
	defs := h.qualityService.GetDefinitions()
	renderJSON(w, defs)
}

func (h *Handler) handleGetQualityProfile(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "Invalid ID", http.StatusBadRequest)
		return
	}

	p, err := h.qualityService.Get(id)
	if err != nil {
		http.Error(w, "Failed to get profile", http.StatusInternalServerError)
		return
	}
	if p == nil {
		http.Error(w, "Profile not found", http.StatusNotFound)
		return
	}

	renderJSON(w, p)
}

func (h *Handler) handleCreateQualityProfile(w http.ResponseWriter, r *http.Request) {
	var p quality.QualityProfile
	if err := decodeQualityProfile(r, &p); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	if err := h.qualityService.Create(&p); err != nil {
		http.Error(w, "Failed to create profile: "+err.Error(), http.StatusBadRequest)
		return
	}

	w.WriteHeader(http.StatusCreated)
	renderJSON(w, p)
}

func (h *Handler) handleUpdateQualityProfile(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "Invalid ID", http.StatusBadRequest)
		return
	}

	var p quality.QualityProfile
	if err := decodeQualityProfile(r, &p); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	p.ID = id
	if err := h.qualityService.Update(&p); err != nil {
		if errors.Is(err, quality.ErrStalePolicyVersion) {
			http.Error(w, "Quality profile was updated by another request", http.StatusConflict)
			return
		}
		if errors.Is(err, quality.ErrNotFound) {
			http.Error(w, "Profile not found", http.StatusNotFound)
			return
		}
		http.Error(w, "Failed to update profile: "+err.Error(), http.StatusBadRequest)
		return
	}
	if h.fulfillmentSearch != nil {
		rrCtx, rrCancel := context.WithTimeout(r.Context(), 30*time.Second)
		if _, rrErr := h.fulfillmentSearch.ReRankStale(rrCtx); rrErr != nil {
			rrCancel()
			slog.Error("re-rank stale reservoirs after profile update", "error", rrErr)
		} else {
			rrCancel()
		}
	}

	renderJSON(w, p)
}

func decodeQualityProfile(r *http.Request, profile *quality.QualityProfile) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(profile); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func (h *Handler) handleDeleteQualityProfile(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "Invalid ID", http.StatusBadRequest)
		return
	}

	if err := h.qualityService.Delete(id); err != nil {
		if errors.Is(err, quality.ErrNotFound) {
			http.Error(w, "Profile not found", http.StatusNotFound)
			return
		}
		if errors.Is(err, quality.ErrInUse) {
			http.Error(w, "Profile is in use", http.StatusConflict)
			return
		}
		http.Error(w, "Failed to delete profile", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
