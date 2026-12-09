package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/apikeys"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

// handleGetAPIKey keeps the old route, now returning key metadata only.
func (h *Handler) handleGetAPIKey(w http.ResponseWriter, r *http.Request) {
	h.handleListAPIKeys(w, r)
}

func (h *Handler) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	if h.apiKeys == nil {
		http.Error(w, "API keys are unavailable", http.StatusServiceUnavailable)
		return
	}
	keys, err := h.apiKeys.List(r.Context())
	if err != nil {
		http.Error(w, "Failed to list API keys", http.StatusInternalServerError)
		return
	}
	renderJSON(w, map[string]any{"apiKeys": keys})
}

func (h *Handler) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	if h.apiKeys == nil {
		http.Error(w, "API keys are unavailable", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Name   string          `json:"name"`
		Scopes []apikeys.Scope `json:"scopes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "Invalid API key", http.StatusBadRequest)
		return
	}
	apiKey, key, err := h.apiKeys.Create(r.Context(), body.Name, body.Scopes)
	if errors.Is(err, apikeys.ErrInvalidScope) {
		http.Error(w, "Choose at least one valid scope", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, "Failed to create API key", http.StatusInternalServerError)
		return
	}
	renderJSON(w, map[string]any{"apiKey": apiKey, "key": key})
}

// handleBootstrapAPIKey creates the first key for the setup wizard. It never
// rotates: if any non-revoked key exists it returns no key.
func (h *Handler) handleBootstrapAPIKey(w http.ResponseWriter, r *http.Request) {
	if h.apiKeys == nil {
		http.Error(w, "API keys are unavailable", http.StatusServiceUnavailable)
		return
	}
	apiKey, key, created, err := h.apiKeys.Bootstrap(r.Context(), apikeys.LegacyName, apikeys.LegacyScopes)
	if err != nil {
		http.Error(w, "Failed to create API key", http.StatusInternalServerError)
		return
	}
	if !created {
		renderJSON(w, map[string]any{"created": false})
		return
	}
	renderJSON(w, map[string]any{"created": true, "apiKey": apiKey, "key": key})
}

func (h *Handler) handleRevokeAPIKey(w http.ResponseWriter, r *http.Request) {
	if h.apiKeys == nil {
		http.Error(w, "API keys are unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid API key", http.StatusBadRequest)
		return
	}
	if err := h.apiKeys.Revoke(r.Context(), id); errors.Is(err, apikeys.ErrKeyNotFound) {
		http.Error(w, "API key not found", http.StatusNotFound)
		return
	} else if err != nil {
		http.Error(w, "Failed to revoke API key", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleRegenerateAPIKey rotates the migrated Seerr key, or creates one on a
// fresh install, and returns the new plaintext exactly once.
func (h *Handler) handleRegenerateAPIKey(w http.ResponseWriter, r *http.Request) {
	if h.apiKeys == nil {
		http.Error(w, "API keys are unavailable", http.StatusServiceUnavailable)
		return
	}
	apiKey, key, err := h.apiKeys.Rotate(r.Context(), apikeys.LegacyName, apikeys.LegacyScopes)
	if err != nil {
		http.Error(w, "Failed to regenerate API key", http.StatusInternalServerError)
		return
	}
	renderJSON(w, map[string]any{"apiKey": apiKey, "key": key})
}

func (h *Handler) handleGetMediaSettings(w http.ResponseWriter, r *http.Request) {
	media := h.config.MediaPaths()
	renderJSON(w, map[string]string{
		"moviesPath": media.MoviesPath,
		"showsPath":  media.ShowsPath,
	})
}

// handleUpdateMediaSettings creates the folders before saving, so a path ArrGo
// cannot write to is refused instead of breaking later imports.
func (h *Handler) handleUpdateMediaSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MoviesPath string `json:"moviesPath"`
		ShowsPath  string `json:"showsPath"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid media folders", http.StatusBadRequest)
		return
	}
	moviesPath, showsPath := strings.TrimSpace(body.MoviesPath), strings.TrimSpace(body.ShowsPath)
	if !filepath.IsAbs(moviesPath) || !filepath.IsAbs(showsPath) {
		http.Error(w, "Both folders must be full paths, starting with /", http.StatusBadRequest)
		return
	}
	moviesPath, showsPath = filepath.Clean(moviesPath), filepath.Clean(showsPath)
	if moviesPath == showsPath {
		http.Error(w, "Movies and TV shows need different folders", http.StatusBadRequest)
		return
	}
	if errs := movies.EnsureRootFolders(moviesPath, showsPath); len(errs) > 0 {
		http.Error(w, "ArrGo cannot use that folder: "+errors.Join(errs...).Error(), http.StatusBadRequest)
		return
	}
	if err := h.settingsService.Set(settings.KeyMoviesPath, moviesPath); err != nil {
		http.Error(w, "Failed to save media folders", http.StatusInternalServerError)
		return
	}
	if err := h.settingsService.Set(settings.KeyShowsPath, showsPath); err != nil {
		http.Error(w, "Failed to save media folders", http.StatusInternalServerError)
		return
	}
	renderJSON(w, map[string]string{"moviesPath": moviesPath, "showsPath": showsPath})
}

func (h *Handler) handleSetupComplete(w http.ResponseWriter, r *http.Request) {
	if err := h.settingsService.Set(settings.KeySetupCompleted, "true"); err != nil {
		http.Error(w, "Failed to finish setup", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type availabilitySettings struct {
	DelayDays int `json:"delayDays"`
}

func (h *Handler) handleGetAvailabilitySettings(w http.ResponseWriter, r *http.Request) {
	days, err := h.movieService.AvailabilityDelayDays()
	if err != nil {
		http.Error(w, "Failed to read availability settings", http.StatusInternalServerError)
		return
	}
	renderJSON(w, availabilitySettings{DelayDays: days})
}

func (h *Handler) handleUpdateAvailabilitySettings(w http.ResponseWriter, r *http.Request) {
	var body availabilitySettings
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "Delay must be a whole number of days", http.StatusBadRequest)
		return
	}
	if err := h.movieService.SetAvailabilityDelayDays(body.DelayDays); errors.Is(err, movies.ErrInvalidAvailability) {
		http.Error(w, "Delay must be between 0 and 365 days", http.StatusBadRequest)
		return
	} else if err != nil {
		http.Error(w, "Failed to save availability settings", http.StatusInternalServerError)
		return
	}
	renderJSON(w, body)
}

func (h *Handler) handleGetTMDBSettings(w http.ResponseWriter, r *http.Request) {
	key, err := h.settingsService.Get(settings.KeyTMDBAPIKey)
	if err != nil {
		http.Error(w, "Failed to read TMDb settings", http.StatusInternalServerError)
		return
	}
	renderJSON(w, map[string]bool{"configured": key != ""})
}

// handleUpdateTMDBSettings saves a key only after TMDb accepts it.
func (h *Handler) handleUpdateTMDBSettings(w http.ResponseWriter, r *http.Request) {
	if h.tmdb == nil {
		http.Error(w, "TMDb is unavailable", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		APIKey string `json:"apiKey"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid TMDb settings", http.StatusBadRequest)
		return
	}
	key := strings.TrimSpace(body.APIKey)
	if key == "" {
		http.Error(w, "Enter your TMDb API key", http.StatusBadRequest)
		return
	}
	if err := h.tmdb.CheckAPIKey(r.Context(), key); errors.Is(err, tmdb.ErrInvalidAPIKey) {
		http.Error(w, "TMDb did not accept that key. Copy the \"API Key\" (not the Read Access Token) from themoviedb.org.", http.StatusBadRequest)
		return
	} else if err != nil {
		http.Error(w, "Could not check the key with TMDb, so it was not saved: "+err.Error(), http.StatusBadGateway)
		return
	}
	if err := h.settingsService.Set(settings.KeyTMDBAPIKey, key); err != nil {
		http.Error(w, "Failed to save the TMDb key", http.StatusInternalServerError)
		return
	}
	renderJSON(w, map[string]bool{"configured": true})
}
