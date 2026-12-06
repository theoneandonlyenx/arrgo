// Package importlistsapi serves the admin API for import lists, the shared
// exclusion list and the Trakt and Plex accounts the lists use.
package importlistsapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/importlists"
)

const maxBody = 64 << 10

type Handler struct {
	service *importlists.Service
	trakt   importlists.TraktAuth
}

// New takes a nil trakt when Trakt is not wired; its routes then answer 503.
func New(service *importlists.Service, trakt importlists.TraktAuth) *Handler {
	return &Handler{service: service, trakt: trakt}
}

func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/lists", h.listLists)
	r.Post("/lists", h.createList)
	r.Put("/lists/{id}", h.updateList)
	r.Delete("/lists/{id}", h.deleteList)
	r.Post("/lists/{id}/sync", h.syncList)
	r.Get("/exclusions", h.listExclusions)
	r.Post("/exclusions", h.addExclusion)
	r.Delete("/exclusions/{id}", h.deleteExclusion)
	r.Get("/trakt", h.traktCall(importlists.TraktAuth.TraktStatus))
	r.Put("/trakt", h.saveTraktClient)
	r.Post("/trakt/device", h.traktCall(importlists.TraktAuth.StartDevice))
	r.Post("/trakt/device/poll", h.traktCall(importlists.TraktAuth.PollDevice))
	r.Delete("/trakt", h.traktCall(importlists.TraktAuth.Disconnect))
	r.Get("/plex", h.plexStatus)
	r.Put("/plex", h.savePlex)
	r.Delete("/plex", h.deletePlex)
}

func (h *Handler) listLists(w http.ResponseWriter, r *http.Request) {
	lists, err := h.service.Store().ListLists(r.Context())
	write(w, http.StatusOK, lists, err)
}

func (h *Handler) createList(w http.ResponseWriter, r *http.Request) {
	var in importlists.ListInput
	if !decode(w, r, &in) {
		return
	}
	list, err := h.service.Store().CreateList(r.Context(), in)
	write(w, http.StatusCreated, list, err)
}

func (h *Handler) updateList(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in importlists.ListInput
	if !decode(w, r, &in) {
		return
	}
	list, err := h.service.Store().UpdateList(r.Context(), id, in)
	write(w, http.StatusOK, list, err)
}

func (h *Handler) deleteList(w http.ResponseWriter, r *http.Request) {
	if id, ok := pathID(w, r); ok {
		writeNoContent(w, h.service.Store().DeleteList(r.Context(), id))
	}
}

// syncList queues the list; the outcome lands on the list, so the UI polls GET /lists.
func (h *Handler) syncList(w http.ResponseWriter, r *http.Request) {
	if id, ok := pathID(w, r); ok {
		list, err := h.service.RequestSync(r.Context(), id)
		write(w, http.StatusAccepted, list, err)
	}
}

func (h *Handler) listExclusions(w http.ResponseWriter, r *http.Request) {
	mediaType := importlists.MediaType(r.URL.Query().Get("mediaType"))
	if mediaType != "" && mediaType != importlists.MediaMovie && mediaType != importlists.MediaShow {
		http.Error(w, "mediaType must be movie or show", http.StatusBadRequest)
		return
	}
	exclusions, err := h.service.Store().ListExclusions(r.Context(), mediaType)
	write(w, http.StatusOK, exclusions, err)
}

func (h *Handler) addExclusion(w http.ResponseWriter, r *http.Request) {
	var in importlists.Exclusion
	if !decode(w, r, &in) {
		return
	}
	exclusion, err := h.service.Store().AddExclusion(r.Context(), in)
	write(w, http.StatusCreated, exclusion, err)
}

func (h *Handler) deleteExclusion(w http.ResponseWriter, r *http.Request) {
	if id, ok := pathID(w, r); ok {
		writeNoContent(w, h.service.Store().DeleteExclusion(r.Context(), id))
	}
}

func (h *Handler) traktCall(call func(importlists.TraktAuth, context.Context) (importlists.TraktStatus, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.trakt == nil {
			http.Error(w, "Trakt is unavailable", http.StatusServiceUnavailable)
			return
		}
		status, err := call(h.trakt, r.Context())
		write(w, http.StatusOK, status, err)
	}
}

func (h *Handler) saveTraktClient(w http.ResponseWriter, r *http.Request) {
	if h.trakt == nil {
		http.Error(w, "Trakt is unavailable", http.StatusServiceUnavailable)
		return
	}
	var in struct {
		ClientID     string `json:"clientId"`
		ClientSecret string `json:"clientSecret"`
	}
	if !decode(w, r, &in) {
		return
	}
	status, err := h.trakt.SaveClient(r.Context(), in.ClientID, in.ClientSecret)
	write(w, http.StatusOK, status, err)
}

type plexStatus struct {
	Configured bool `json:"configured"`
}

func (h *Handler) plexStatus(w http.ResponseWriter, r *http.Request) {
	creds, err := h.service.Store().GetCredentials(r.Context(), importlists.ProviderPlex)
	if err != nil {
		write(w, 0, nil, err)
		return
	}
	write(w, http.StatusOK, plexStatus{Configured: creds.AccessToken != ""}, nil)
}

func (h *Handler) savePlex(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &in) {
		return
	}
	token := strings.TrimSpace(in.Token)
	if token == "" || len(token) > 200 {
		http.Error(w, "the Plex token must be 1 to 200 characters", http.StatusBadRequest)
		return
	}
	h.setPlexToken(w, r, token)
}

func (h *Handler) deletePlex(w http.ResponseWriter, r *http.Request) {
	h.setPlexToken(w, r, "")
}

func (h *Handler) setPlexToken(w http.ResponseWriter, r *http.Request, token string) {
	creds, err := h.service.Store().GetCredentials(r.Context(), importlists.ProviderPlex)
	if err == nil {
		creds.AccessToken = token
		err = h.service.Store().SaveCredentials(r.Context(), creds)
	}
	write(w, http.StatusOK, plexStatus{Configured: token != ""}, err)
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return false
	}
	return true
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, importlists.ErrNotFound):
		http.Error(w, "not found", http.StatusNotFound)
	case errors.Is(err, importlists.ErrInvalid), errors.Is(err, importlists.ErrTraktClientMissing),
		errors.Is(err, importlists.ErrNoDevicePending):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, importlists.ErrDeviceExpired), errors.Is(err, importlists.ErrDeviceDenied):
		http.Error(w, err.Error(), http.StatusGone)
	default:
		log.Printf("import lists API: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func writeNoContent(w http.ResponseWriter, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func write(w http.ResponseWriter, status int, value any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
