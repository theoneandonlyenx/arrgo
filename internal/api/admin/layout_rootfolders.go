package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"
)

type RootFolderSource interface {
	List(ctx context.Context, mediaType string) ([]rootfolders.Folder, error)
	ListAll(ctx context.Context) ([]rootfolders.Folder, error)
	Create(ctx context.Context, mediaType, path string) (rootfolders.Folder, error)
	Delete(ctx context.Context, id int64) error
	Resolve(ctx context.Context, mediaType, path string) (string, error)
}

func (h *Handler) SetRootFolders(s RootFolderSource) { h.layout.roots = s }

func (h *Handler) registerRootFolderRoutes(r chi.Router) {
	r.Get("/rootfolders", h.handleListRootFolders)
	r.Post("/rootfolders", h.handleCreateRootFolder)
	r.Delete("/rootfolders/{id}", h.handleDeleteRootFolder)
}

// writeRootFolderError maps service refusals to their status; the error text
// is written for the person who made the request.
func writeRootFolderError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, rootfolders.ErrInvalid), errors.Is(err, rootfolders.ErrUnknown):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, rootfolders.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, rootfolders.ErrConflict):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		http.Error(w, "Root folders are unavailable", http.StatusInternalServerError)
	}
}

func (h *Handler) handleListRootFolders(w http.ResponseWriter, r *http.Request) {
	if h.layout.roots == nil {
		http.Error(w, "Root folders are unavailable", http.StatusServiceUnavailable)
		return
	}
	var folders []rootfolders.Folder
	var err error
	if mediaType := r.URL.Query().Get("mediaType"); mediaType != "" {
		folders, err = h.layout.roots.List(r.Context(), mediaType)
	} else {
		folders, err = h.layout.roots.ListAll(r.Context())
	}
	if err != nil {
		writeRootFolderError(w, err)
		return
	}
	renderJSON(w, folders)
}

func (h *Handler) handleCreateRootFolder(w http.ResponseWriter, r *http.Request) {
	if h.layout.roots == nil {
		http.Error(w, "Root folders are unavailable", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		MediaType string `json:"mediaType"`
		Path      string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	folder, err := h.layout.roots.Create(r.Context(), body.MediaType, body.Path)
	if err != nil {
		writeRootFolderError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	renderJSON(w, folder)
}

func (h *Handler) handleDeleteRootFolder(w http.ResponseWriter, r *http.Request) {
	if h.layout.roots == nil {
		http.Error(w, "Root folders are unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid root folder ID", http.StatusBadRequest)
		return
	}
	if err := h.layout.roots.Delete(r.Context(), id); err != nil {
		writeRootFolderError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// resolveRoot validates a requested root folder; without a root folder
// source the request passes through unchanged.
func (h *Handler) resolveRoot(w http.ResponseWriter, r *http.Request, mediaType, path string) (string, bool) {
	if h.layout.roots == nil {
		return path, true
	}
	resolved, err := h.layout.roots.Resolve(r.Context(), mediaType, path)
	if err != nil {
		writeRootFolderError(w, err)
		return "", false
	}
	return resolved, true
}
