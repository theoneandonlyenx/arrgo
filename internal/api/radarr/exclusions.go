package radarr

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/exclusions"
)

type radarrExclusion struct {
	ID         int    `json:"id"`
	TmdbID     int    `json:"tmdbId"`
	MovieTitle string `json:"movieTitle"`
	MovieYear  int    `json:"movieYear"`
}

func toRadarrExclusion(e exclusions.Exclusion) radarrExclusion {
	return radarrExclusion{ID: e.ID, TmdbID: e.TmdbID, MovieTitle: e.Title, MovieYear: e.Year}
}

func (h *Handler) movieExclusions() ([]radarrExclusion, error) {
	out := []radarrExclusion{}
	if h.services.Exclusions == nil {
		return out, nil
	}
	list, err := h.services.Exclusions.List(exclusions.Movie)
	for _, e := range list {
		out = append(out, toRadarrExclusion(e))
	}
	return out, err
}

func (h *Handler) handleListExclusions(w http.ResponseWriter, r *http.Request) {
	out, err := h.movieExclusions()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handleListExclusionsPaged serves GET /exclusions/paged, which arrapi (and so Kometa) reads.
func (h *Handler) handleListExclusionsPaged(w http.ResponseWriter, r *http.Request) {
	out, err := h.movieExclusions()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, arrcommon.Paginate(r, out, "id", "ascending", 0))
}

func (h *Handler) addExclusion(in radarrExclusion) (radarrExclusion, error) {
	e, err := h.services.Exclusions.Add(exclusions.Exclusion{MediaType: exclusions.Movie, TmdbID: in.TmdbID, Title: in.MovieTitle, Year: in.MovieYear})
	if err != nil {
		return radarrExclusion{}, err
	}
	return toRadarrExclusion(*e), nil
}

func (h *Handler) handleAddExclusion(w http.ResponseWriter, r *http.Request) {
	if h.services.Exclusions == nil {
		http.Error(w, "exclusions unavailable", http.StatusServiceUnavailable)
		return
	}
	var in radarrExclusion
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if in.TmdbID <= 0 {
		http.Error(w, "tmdbId is required", http.StatusBadRequest)
		return
	}
	out, err := h.addExclusion(in)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (h *Handler) handleAddExclusions(w http.ResponseWriter, r *http.Request) {
	if h.services.Exclusions == nil {
		http.Error(w, "exclusions unavailable", http.StatusServiceUnavailable)
		return
	}
	var in []radarrExclusion
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	for _, e := range in {
		if e.TmdbID <= 0 {
			http.Error(w, "tmdbId is required", http.StatusBadRequest)
			return
		}
	}
	out := make([]radarrExclusion, 0, len(in))
	for _, e := range in {
		added, err := h.addExclusion(e)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out = append(out, added)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) handleDeleteExclusion(w http.ResponseWriter, r *http.Request) {
	if h.services.Exclusions == nil {
		http.Error(w, "exclusions unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid exclusion ID", http.StatusBadRequest)
		return
	}
	// Only movie entries are visible here; a show exclusion id must not be deletable from Radarr.
	e, err := h.services.Exclusions.Get(id)
	if err == nil && e.MediaType != exclusions.Movie {
		err = exclusions.ErrNotFound
	}
	if err == nil {
		err = h.services.Exclusions.Delete(id)
	}
	switch {
	case errors.Is(err, exclusions.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		writeJSON(w, http.StatusOK, map[string]any{})
	}
}
