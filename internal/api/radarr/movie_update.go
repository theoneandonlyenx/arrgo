package radarr

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/theoneandonlyenx/arrgo/internal/movies"

	"github.com/go-chi/chi/v5"
)

// handleUpdateMovie serves PUT /movie (id in the body) and PUT /movie/{id} (the path id wins).
// ArrGo applies the monitored flag, quality profile and tags; the rest of the resource Radarr
// clients echo back is metadata ArrGo owns.
func (h *Handler) handleUpdateMovie(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID               int    `json:"id"`
		Monitored        *bool  `json:"monitored"`
		QualityProfileID int    `json:"qualityProfileId"`
		Tags             *[]int `json:"tags"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	id := body.ID
	if v := chi.URLParam(r, "id"); v != "" {
		var err error
		if id, err = strconv.Atoi(v); err != nil {
			http.Error(w, "invalid movie ID", http.StatusBadRequest)
			return
		}
	}
	if id <= 0 {
		http.Error(w, "movie id is required", http.StatusBadRequest)
		return
	}
	if body.QualityProfileID != 0 {
		if h.qualityService == nil {
			http.Error(w, "quality profiles unavailable", http.StatusServiceUnavailable)
			return
		}
		if profile, err := h.qualityService.Get(body.QualityProfileID); err != nil || profile == nil {
			http.Error(w, "unknown quality profile", http.StatusBadRequest)
			return
		}
	}
	if body.Tags != nil && h.services.Tags == nil {
		http.Error(w, "tags unavailable", http.StatusServiceUnavailable)
		return
	}
	movie, err := h.movieService.UpdateCompat(id, body.Monitored, body.QualityProfileID)
	if errors.Is(err, movies.ErrMovieNotFound) {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if body.Tags != nil {
		if err := h.services.Tags.SetMovieTags(movie.ID, *body.Tags); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(h.toRadarrMovie(movie))
}
