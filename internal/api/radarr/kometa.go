package radarr

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"

	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

// handleImportMovies serves POST /movie/import, which arrapi uses for bulk adds. Each entry goes
// through the same validation as POST /movie; a repeat refreshes the existing movie, so a retried
// batch never duplicates anything.
func (h *Handler) handleImportMovies(w http.ResponseWriter, r *http.Request) {
	var reqs []AddMovieRequest
	if err := json.NewDecoder(r.Body).Decode(&reqs); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	out := make([]RadarrMovie, 0, len(reqs))
	for _, req := range reqs {
		movie, _, status, err := h.addMovie(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), status)
			return
		}
		out = append(out, h.toRadarrMovie(movie))
	}
	writeJSON(w, http.StatusOK, out)
}

type editMoviesRequest struct {
	MovieIDs         []int  `json:"movieIds"`
	Monitored        *bool  `json:"monitored"`
	QualityProfileID int    `json:"qualityProfileId"`
	RootFolderPath   string `json:"rootFolderPath"`
	Tags             *[]int `json:"tags"`
	ApplyTags        string `json:"applyTags"`
}

// handleEditMovies serves PUT /movie/editor. Like Radarr it skips unknown ids and returns the
// movies it updated. minimumAvailability and moveFiles are accepted and ignored: ArrGo has a
// single movies folder and no per-movie availability setting.
func (h *Handler) handleEditMovies(w http.ResponseWriter, r *http.Request) {
	var req editMoviesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if len(req.MovieIDs) == 0 {
		http.Error(w, "movieIds is required", http.StatusBadRequest)
		return
	}
	if req.RootFolderPath != "" && filepath.Clean(req.RootFolderPath) != filepath.Clean(h.moviesPath()) {
		http.Error(w, "unknown root folder", http.StatusBadRequest)
		return
	}
	if req.QualityProfileID != 0 {
		if h.qualityService == nil {
			http.Error(w, "quality profiles unavailable", http.StatusServiceUnavailable)
			return
		}
		if profile, err := h.qualityService.Get(req.QualityProfileID); err != nil || profile == nil {
			http.Error(w, "unknown quality profile", http.StatusBadRequest)
			return
		}
	}
	if req.Tags != nil {
		if h.services.Tags == nil {
			http.Error(w, "tags unavailable", http.StatusServiceUnavailable)
			return
		}
		if !slices.Contains([]string{"", "add", "remove", "replace"}, req.ApplyTags) {
			http.Error(w, "applyTags must be add, remove or replace", http.StatusBadRequest)
			return
		}
	}

	out := []RadarrMovie{}
	for _, id := range req.MovieIDs {
		movie, err := h.movieService.UpdateCompat(id, req.Monitored, req.QualityProfileID)
		if errors.Is(err, movies.ErrMovieNotFound) {
			continue
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if req.Tags != nil {
			if err := h.applyMovieTags(movie.ID, *req.Tags, req.ApplyTags); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		out = append(out, h.toRadarrMovie(movie))
	}
	writeJSON(w, http.StatusAccepted, out)
}

func (h *Handler) applyMovieTags(movieID int, tagIDs []int, mode string) error {
	if mode == "replace" {
		return h.services.Tags.SetMovieTags(movieID, tagIDs)
	}
	current, err := h.services.Tags.MovieTags(movieID)
	if err != nil {
		return err
	}
	if mode == "remove" {
		current = slices.DeleteFunc(slices.Clone(current), func(id int) bool { return slices.Contains(tagIDs, id) })
	} else {
		for _, id := range tagIDs {
			if !slices.Contains(current, id) {
				current = append(current, id)
			}
		}
	}
	return h.services.Tags.SetMovieTags(movieID, current)
}

// handleDeleteMovies serves DELETE /movie/editor. Unknown ids are skipped so a retried call is
// harmless; each known movie goes through the same removal as DELETE /movie/{id}.
func (h *Handler) handleDeleteMovies(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MovieIDs           []int `json:"movieIds"`
		DeleteFiles        bool  `json:"deleteFiles"`
		AddImportExclusion bool  `json:"addImportExclusion"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if len(req.MovieIDs) == 0 {
		http.Error(w, "movieIds is required", http.StatusBadRequest)
		return
	}
	for _, id := range req.MovieIDs {
		if err := h.removeMovie(r.Context(), id, req.DeleteFiles, req.AddImportExclusion); err != nil && !errors.Is(err, errMovieNotFound) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
