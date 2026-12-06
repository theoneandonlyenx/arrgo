package radarr

import (
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

// MovieFileResource is Radarr's file object, built only from verified imported media. No
// mediaInfo is reported: ArrGo keeps no probe data for imported files.
type MovieFileResource struct {
	ID                  int                       `json:"id"`
	MovieID             int                       `json:"movieId"`
	RelativePath        string                    `json:"relativePath"`
	Path                string                    `json:"path"`
	Size                int64                     `json:"size"`
	DateAdded           time.Time                 `json:"dateAdded"`
	Quality             arrcommon.QualityResource `json:"quality"`
	Languages           []any                     `json:"languages"`
	QualityCutoffNotMet bool                      `json:"qualityCutoffNotMet"`
}

func movieFileResource(movie *movies.Movie, f *fulfillment.ImportedMediaFile) MovieFileResource {
	rel, err := filepath.Rel(filepath.Join(movie.RootFolderPath, movie.FolderName()), f.Path)
	if err != nil || strings.HasPrefix(rel, "..") {
		rel = filepath.Base(f.Path)
	}
	return MovieFileResource{
		ID: int(f.ID), MovieID: movie.ID, RelativePath: rel, Path: f.Path, Size: f.SizeBytes, DateAdded: f.ImportedAt,
		Quality: arrcommon.QualityFromFileName(f.Path, true), Languages: []any{},
	}
}

// intentTmdbID reads the TMDb id of a movie intent key, "tmdb:<id>".
func intentTmdbID(key string) (int, bool) {
	rest, ok := strings.CutPrefix(key, "tmdb:")
	id, err := strconv.Atoi(rest)
	return id, ok && err == nil
}

func (h *Handler) movieForIntent(intentID int64) *movies.Movie {
	if h.movieService == nil || h.services.Fulfillment == nil {
		return nil
	}
	intent, err := h.services.Fulfillment.GetIntent(intentID)
	if err != nil || intent.MediaType != fulfillment.MediaTypeMovie {
		return nil
	}
	id, ok := intentTmdbID(intent.ExternalKey)
	if !ok {
		return nil
	}
	movie, err := h.movieService.GetByTmdbID(id)
	if err != nil {
		return nil
	}
	return movie
}

func (h *Handler) movieFileByID(id int64) (*MovieFileResource, bool) {
	if h.services.Fulfillment == nil || id <= 0 {
		return nil, false
	}
	f, err := h.services.Fulfillment.GetImportedMedia(id)
	if err != nil || f == nil || !f.RemovedAt.IsZero() {
		return nil, false
	}
	movie := h.movieForIntent(f.IntentID)
	if movie == nil {
		return nil, false
	}
	res := movieFileResource(movie, f)
	return &res, true
}

func (h *Handler) handleListMovieFiles(w http.ResponseWriter, r *http.Request) {
	out := []MovieFileResource{}
	if h.movieService == nil {
		arrcommon.WriteJSON(w, http.StatusOK, out)
		return
	}
	q := r.URL.Query()
	if raw := q.Get("movieId"); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil || id <= 0 {
			http.Error(w, "Invalid movieId", http.StatusBadRequest)
			return
		}
		movie, err := h.movieService.Get(id)
		if err != nil {
			http.Error(w, "Failed to get movie", http.StatusInternalServerError)
			return
		}
		if movie != nil {
			if f, err := h.movieService.ImportedFile(id); err == nil && f != nil {
				out = append(out, movieFileResource(movie, f))
			}
		}
		arrcommon.WriteJSON(w, http.StatusOK, out)
		return
	}
	for _, v := range q["movieFileIds"] {
		for _, part := range strings.Split(v, ",") {
			id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if err != nil {
				http.Error(w, "Invalid movieFileIds", http.StatusBadRequest)
				return
			}
			if res, ok := h.movieFileByID(id); ok {
				out = append(out, *res)
			}
		}
	}
	arrcommon.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) handleGetMovieFile(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid movie file ID", http.StatusBadRequest)
		return
	}
	res, ok := h.movieFileByID(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	arrcommon.WriteJSON(w, http.StatusOK, res)
}
