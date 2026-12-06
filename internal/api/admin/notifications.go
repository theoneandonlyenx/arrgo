package admin

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/theoneandonlyenx/arrgo/internal/notifications"

	"github.com/go-chi/chi/v5"
)

// notificationView is the read model returned to the UI. Secrets are write-only:
// the stored values are never echoed back, and savedSecrets names the secret
// config keys already set so the form can offer blank-to-keep semantics.
type notificationView struct {
	notifications.Notification
	SavedSecrets []string `json:"savedSecrets"`
}

func toNotificationView(n notifications.Notification) notificationView {
	view := notificationView{Notification: n, SavedSecrets: []string{}}
	secrets := notifications.SecretKeys(n.Implementation)
	if len(secrets) == 0 {
		return view
	}
	var cfg map[string]any
	if json.Unmarshal(n.Config, &cfg) != nil || cfg == nil {
		view.Config = json.RawMessage("{}")
		return view
	}
	for _, key := range secrets {
		if v, _ := cfg[key].(string); v != "" {
			view.SavedSecrets = append(view.SavedSecrets, key)
		}
		if _, ok := cfg[key]; ok {
			cfg[key] = ""
		}
	}
	if b, err := json.Marshal(cfg); err == nil {
		view.Config = b
	}
	return view
}

// decodeNotification validates the channel at the API boundary.
func decodeNotification(w http.ResponseWriter, r *http.Request) (*notifications.Notification, bool) {
	var n notifications.Notification
	if err := json.NewDecoder(r.Body).Decode(&n); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return nil, false
	}
	if _, err := notifications.GetProvider(n.Implementation); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return nil, false
	}
	if len(n.Config) == 0 || n.Config[0] != '{' {
		http.Error(w, "config must be a JSON object", http.StatusBadRequest)
		return nil, false
	}
	return &n, true
}

func (h *Handler) handleListNotifications(w http.ResponseWriter, r *http.Request) {
	n, err := h.notificationService.GetAll()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	views := make([]notificationView, 0, len(n))
	for _, item := range n {
		views = append(views, toNotificationView(*item))
	}
	renderJSON(w, views)
}

func (h *Handler) handleGetNotification(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "Invalid ID", http.StatusBadRequest)
		return
	}

	n, err := h.notificationService.Get(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if n == nil {
		http.Error(w, "Notification not found", http.StatusNotFound)
		return
	}
	renderJSON(w, toNotificationView(*n))
}

func (h *Handler) handleCreateNotification(w http.ResponseWriter, r *http.Request) {
	n, ok := decodeNotification(w, r)
	if !ok {
		return
	}
	if err := h.notificationService.Create(n); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	renderJSON(w, toNotificationView(*n))
}

func (h *Handler) handleUpdateNotification(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "Invalid ID", http.StatusBadRequest)
		return
	}

	n, ok := decodeNotification(w, r)
	if !ok {
		return
	}
	n.ID = id

	if err := h.notificationService.Update(n); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	renderJSON(w, toNotificationView(*n))
}

func (h *Handler) handleDeleteNotification(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "Invalid ID", http.StatusBadRequest)
		return
	}

	if err := h.notificationService.Delete(id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	renderJSON(w, map[string]string{"status": "success"})
}

// handleTestNotification sends a test with the form's values. A blank secret
// on a saved channel means "use the stored one", as on save.
func (h *Handler) handleTestNotification(w http.ResponseWriter, r *http.Request) {
	n, ok := decodeNotification(w, r)
	if !ok {
		return
	}
	if err := h.notificationService.Test(r.Context(), n); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	renderJSON(w, map[string]string{"status": "success"})
}

func (h *Handler) handleDispatchNotification(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "Invalid ID", http.StatusBadRequest)
		return
	}

	var req struct {
		EventType notifications.EventType `json:"eventType"`
		MovieID   int                     `json:"movieId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var payload *notifications.NotificationPayload
	if req.MovieID != 0 {
		movie, err := h.movieService.Get(req.MovieID)
		if err == nil && movie != nil {
			payload = &notifications.NotificationPayload{
				MovieID:    movie.ID,
				MovieTitle: movie.Title,
				MovieYear:  movie.Year,
				TmdbID:     movie.TmdbID,
				MoviePath:  movie.RootFolderPath + "/" + movie.FolderName(),
			}
		}
	}

	if err := h.notificationService.Dispatch(r.Context(), id, req.EventType, payload); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	renderJSON(w, map[string]string{"status": "success"})
}
