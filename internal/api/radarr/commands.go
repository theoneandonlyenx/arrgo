package radarr

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

type CommandRequest struct {
	Name     string `json:"name"`
	MovieIDs []int  `json:"movieIds,omitempty"`
}

// commandNames maps the lowercase form to the canonical name: Radarr matches
// command names case-insensitively and clients such as Requestrr send "moviesSearch".
var commandNames = func() map[string]string {
	m := map[string]string{}
	for _, name := range []string{
		"MoviesSearch", "MovieSearch", "RefreshMovie", "RescanMovie", "MissingMoviesSearch",
		"CutoffUnmetMoviesSearch", "RssSync", "RefreshMonitoredDownloads",
	} {
		m[strings.ToLower(name)] = name
	}
	return m
}()

func (h *Handler) handleCommand(w http.ResponseWriter, r *http.Request) {
	var raw map[string]any
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	var req CommandRequest
	if data, err := json.Marshal(raw); err != nil || json.Unmarshal(data, &req) != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	name, ok := commandNames[strings.ToLower(strings.TrimSpace(req.Name))]
	if !ok {
		http.Error(w, "unsupported command", http.StatusBadRequest)
		return
	}

	switch name {
	case "MoviesSearch", "MovieSearch":
		if len(req.MovieIDs) == 0 {
			http.Error(w, "movie IDs are required", http.StatusBadRequest)
			return
		}
		for _, movieID := range req.MovieIDs {
			movie, err := h.movieService.Get(movieID)
			if err != nil || movie == nil {
				http.Error(w, "movie not found", http.StatusNotFound)
				return
			}
		}
		for _, movieID := range req.MovieIDs {
			if err := h.movieService.RequestDurableSearch(r.Context(), movieID); err != nil {
				http.Error(w, "movie search unavailable", http.StatusServiceUnavailable)
				return
			}
		}
	case "MissingMoviesSearch":
		if err := h.searchMissingMovies(r); err != nil {
			http.Error(w, "movie search unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	// The remaining commands are acknowledged: ArrGo's reconciliation already refreshes metadata,
	// rescans disks and syncs RSS, and cutoff searching belongs to the upgrade workstream.
	// RefreshMonitoredDownloads is a no-op: ArrGo owns download monitoring and re-syncs its own
	// queue. Seerr's download tracker issues it before every queue poll, so it must succeed for
	// Seerr to read /queue at all.

	arrcommon.WriteJSON(w, http.StatusCreated, arrcommon.NewCommand(name, raw, time.Now()))
}

// searchMissingMovies asks for a durable search of each monitored movie without a file. Movies
// whose intent is already searching or attempting are skipped, so repeating the command adds no
// duplicate work; the lifecycle itself ignores movies that are not search-eligible.
func (h *Handler) searchMissingMovies(r *http.Request) error {
	list, err := h.movieService.List()
	if err != nil {
		return err
	}
	for _, movie := range list {
		if !movie.Monitored || movie.HasFile || !movie.SearchEligible || movieSearchInFlight(movie) {
			continue
		}
		if err := h.movieService.RequestDurableSearch(r.Context(), movie.ID); err != nil {
			return err
		}
	}
	return nil
}

func movieSearchInFlight(movie movies.Movie) bool {
	return movie.IntentState == string(fulfillment.IntentSearching) || movie.IntentState == string(fulfillment.IntentAttempting) || movie.IntentState == string(fulfillment.IntentVerifying)
}

func (h *Handler) handleListCommands(w http.ResponseWriter, r *http.Request) {
	arrcommon.WriteJSON(w, http.StatusOK, []arrcommon.CommandResource{})
}

func (h *Handler) handleGetCommand(w http.ResponseWriter, r *http.Request) {
	cmd, ok := arrcommon.CommandByID(chi.URLParam(r, "id"), time.Now())
	if !ok {
		http.Error(w, "invalid command id", http.StatusBadRequest)
		return
	}
	arrcommon.WriteJSON(w, http.StatusOK, cmd)
}
