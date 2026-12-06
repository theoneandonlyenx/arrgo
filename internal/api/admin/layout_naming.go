package admin

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/naming"
)

type NamingSource interface {
	Load() (naming.Config, error)
	Save(naming.Config) error
}

func (h *Handler) SetNaming(s NamingSource) { h.layout.naming = s }

func (h *Handler) registerNamingRoutes(r chi.Router) {
	r.Get("/naming", h.handleGetNaming)
	r.Put("/naming", h.handlePutNaming)
	r.Post("/naming/preview", h.handlePreviewNaming)
}

func (h *Handler) handleGetNaming(w http.ResponseWriter, r *http.Request) {
	if h.layout.naming == nil {
		http.Error(w, "Naming is unavailable", http.StatusServiceUnavailable)
		return
	}
	cfg, err := h.layout.naming.Load()
	if err != nil {
		http.Error(w, "Failed to load naming", http.StatusInternalServerError)
		return
	}
	renderJSON(w, map[string]any{
		"config":  cfg,
		"presets": naming.Presets(),
		"tokens":  map[string][]string{"movie": naming.MovieTokens, "series": naming.SeriesTokens},
	})
}

func writeNamingErrors(w http.ResponseWriter, errs naming.FieldErrors) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": "Invalid naming config", "errors": errs})
}

func (h *Handler) handlePutNaming(w http.ResponseWriter, r *http.Request) {
	if h.layout.naming == nil {
		http.Error(w, "Naming is unavailable", http.StatusServiceUnavailable)
		return
	}
	var cfg naming.Config
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if err := h.layout.naming.Save(cfg); err != nil {
		var errs naming.FieldErrors
		if errors.As(err, &errs) {
			writeNamingErrors(w, errs)
			return
		}
		http.Error(w, "Failed to save naming", http.StatusInternalServerError)
		return
	}
	renderJSON(w, cfg)
}

type namingPreview struct {
	Movie           string `json:"movie"`
	StandardEpisode string `json:"standardEpisode"`
	MultiEpisode    string `json:"multiEpisode"`
	DailyEpisode    string `json:"dailyEpisode"`
	AnimeEpisode    string `json:"animeEpisode"`
}

// handlePreviewNaming renders sample paths for a config without saving it.
func (h *Handler) handlePreviewNaming(w http.ResponseWriter, r *http.Request) {
	var cfg naming.Config
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	errs := cfg.Validate()
	out := map[string]any{"errors": errs}
	if errs == nil {
		out["errors"] = naming.FieldErrors{}
		rel := naming.Release{QualityFull: "WEBDL-1080p", QualityTitle: "WEBDL", VideoCodec: "x265", AudioCodec: "DTS", Group: "GROUP"}
		ep := naming.Episode{SeriesTitle: "The Show", SeriesYear: 2019, TmdbID: 1234, TvdbID: 5678, ImdbID: "tt0903747",
			Season: 2, Episodes: []int{3}, Absolute: []int{27}, EpisodeTitle: "Pilot Part 1", AirDate: "2024-03-15", Release: rel}
		multi := ep
		multi.Episodes = []int{3, 4}
		daily := ep
		daily.SeriesType = naming.SeriesDaily
		anime := ep
		anime.SeriesType = naming.SeriesAnime
		out["preview"] = namingPreview{
			Movie:           cfg.MoviePath(naming.Movie{Title: "The Movie", Year: 2021, TmdbID: 603, ImdbID: "tt0133093", Release: rel}, ".mkv"),
			StandardEpisode: cfg.EpisodePath(ep, ".mkv"), MultiEpisode: cfg.EpisodePath(multi, ".mkv"),
			DailyEpisode: cfg.EpisodePath(daily, ".mkv"), AnimeEpisode: cfg.EpisodePath(anime, ".mkv"),
		}
	}
	renderJSON(w, out)
}
