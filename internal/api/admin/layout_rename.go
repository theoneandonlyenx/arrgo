package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/rename"
)

type RenameSource interface {
	Preview(ctx context.Context, mediaType string, titleID int64) ([]rename.PreviewItem, error)
	Apply(ctx context.Context, mediaType string, titleID int64) (*rename.Job, error)
	Move(ctx context.Context, mediaType string, titleID int64, rootFolderPath string) (*rename.Job, error)
	Job(ctx context.Context, id int64) (*rename.Job, error)
	ActiveJobs(ctx context.Context) ([]rename.Job, error)
}

func (h *Handler) SetRename(s RenameSource) { h.layout.rename = s }

func (h *Handler) registerRenameRoutes(r chi.Router) {
	r.Post("/rename/preview", h.handleRenamePreview)
	r.Post("/rename", h.handleRenameApply)
	r.Get("/rename/jobs", h.handleRenameJobs)
	r.Get("/rename/jobs/{id}", h.handleRenameJob)
	r.Post("/movie/{id}/move", h.handleMoveTitle("movie"))
	r.Post("/shows/{id}/move", h.handleMoveTitle("show"))
}

func writeRenameError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, rename.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, rename.ErrConflict):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, rename.ErrInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, "Renaming is unavailable", http.StatusInternalServerError)
	}
}

func (h *Handler) renameReady(w http.ResponseWriter) bool {
	if h.layout.rename == nil {
		http.Error(w, "Renaming is unavailable", http.StatusServiceUnavailable)
		return false
	}
	return true
}

type renameRequest struct {
	MediaType string `json:"mediaType"`
	TitleID   int64  `json:"titleId"`
}

func decodeRename(w http.ResponseWriter, r *http.Request) (renameRequest, bool) {
	var body renameRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.TitleID < 0 {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return body, false
	}
	return body, true
}

func (h *Handler) handleRenamePreview(w http.ResponseWriter, r *http.Request) {
	if !h.renameReady(w) {
		return
	}
	body, ok := decodeRename(w, r)
	if !ok {
		return
	}
	items, err := h.layout.rename.Preview(r.Context(), body.MediaType, body.TitleID)
	if err != nil {
		writeRenameError(w, err)
		return
	}
	if items == nil {
		items = []rename.PreviewItem{}
	}
	renderJSON(w, struct {
		Items []rename.PreviewItem `json:"items"`
	}{items})
}

func (h *Handler) writeJob(w http.ResponseWriter, job *rename.Job, err error) {
	if err != nil {
		writeRenameError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	renderJSON(w, job)
}

func (h *Handler) handleRenameApply(w http.ResponseWriter, r *http.Request) {
	if !h.renameReady(w) {
		return
	}
	body, ok := decodeRename(w, r)
	if !ok {
		return
	}
	job, err := h.layout.rename.Apply(r.Context(), body.MediaType, body.TitleID)
	h.writeJob(w, job, err)
}

func (h *Handler) handleMoveTitle(mediaType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.renameReady(w) {
			return
		}
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "Invalid title ID", http.StatusBadRequest)
			return
		}
		var body struct {
			RootFolderPath string `json:"rootFolderPath"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "Invalid request body", http.StatusBadRequest)
			return
		}
		job, err := h.layout.rename.Move(r.Context(), mediaType, id, body.RootFolderPath)
		h.writeJob(w, job, err)
	}
}

func (h *Handler) handleRenameJob(w http.ResponseWriter, r *http.Request) {
	if !h.renameReady(w) {
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid job ID", http.StatusBadRequest)
		return
	}
	job, err := h.layout.rename.Job(r.Context(), id)
	if err != nil {
		writeRenameError(w, err)
		return
	}
	renderJSON(w, job)
}

func (h *Handler) handleRenameJobs(w http.ResponseWriter, r *http.Request) {
	if !h.renameReady(w) {
		return
	}
	if r.URL.Query().Get("active") == "" {
		http.Error(w, "Only active=1 is supported", http.StatusBadRequest)
		return
	}
	jobs, err := h.layout.rename.ActiveJobs(r.Context())
	if err != nil {
		writeRenameError(w, err)
		return
	}
	renderJSON(w, jobs)
}
