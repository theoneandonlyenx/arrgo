package admin

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/auth"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"
	"github.com/theoneandonlyenx/arrgo/internal/shows"

	"github.com/go-chi/chi/v5"
)

type AddMovieRequest struct {
	TmdbID           int    `json:"tmdbId"`
	Title            string `json:"title"`
	Year             int    `json:"year"`
	Monitored        bool   `json:"monitored"`
	QualityProfileID int    `json:"qualityProfileId"`
	RootFolderPath   string `json:"rootFolderPath"`
	AddOptions       struct {
		SearchForMovie bool `json:"searchForMovie"`
	} `json:"addOptions"`
}

type removalExecuteRequest struct {
	ConfirmationToken string `json:"confirmationToken"`
}

type movieOperationRequest struct {
	Version        *int   `json:"version"`
	IdempotencyKey string `json:"idempotencyKey"`
	CandidateRank  int    `json:"candidateRank"`
}

func (h *Handler) handleListMovies(w http.ResponseWriter, r *http.Request) {
	movies, err := h.movieService.List()
	if err != nil {
		http.Error(w, "Failed to list movies", http.StatusInternalServerError)
		return
	}
	renderJSON(w, movies)
}

func (h *Handler) handleGetMovie(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "Invalid movie ID", http.StatusBadRequest)
		return
	}

	movie, err := h.movieService.Get(id)
	if err != nil {
		http.Error(w, "Failed to get movie", http.StatusInternalServerError)
		return
	}
	if movie == nil {
		http.Error(w, "Movie not found", http.StatusNotFound)
		return
	}

	renderJSON(w, movie)
}

func (h *Handler) handleUpdateMovieAvailability(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid movie ID", http.StatusBadRequest)
		return
	}
	var body struct {
		MinimumAvailability string `json:"minimumAvailability"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid minimum availability", http.StatusBadRequest)
		return
	}
	movie, err := h.movieService.SetMinimumAvailability(id, body.MinimumAvailability)
	switch {
	case errors.Is(err, movies.ErrInvalidAvailability):
		http.Error(w, "Minimum availability must be announced, inCinemas or released", http.StatusBadRequest)
	case err != nil:
		http.Error(w, "Failed to update minimum availability", http.StatusInternalServerError)
	case movie == nil:
		http.Error(w, "Movie not found", http.StatusNotFound)
	default:
		renderJSON(w, movie)
	}
}

func (h *Handler) handleMovieTimeline(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid movie ID", http.StatusBadRequest)
		return
	}
	timeline, err := h.movieService.Timeline(id)
	if err != nil {
		http.Error(w, "Failed to load movie timeline", http.StatusInternalServerError)
		return
	}
	if timeline == nil {
		http.Error(w, "Movie not found", http.StatusNotFound)
		return
	}
	renderJSON(w, timeline)
}

func (h *Handler) downloadHealth() *fulfillment.DownloaderHealth {
	var health *fulfillment.DownloaderHealth
	if h.reconciliation != nil {
		var err error
		health, err = h.reconciliation.DownloaderHealth()
		if err != nil {
			health = &fulfillment.DownloaderHealth{Name: "downloader", State: "degraded", Reason: "Downloader health is unavailable."}
		}
	}
	return health
}

func (h *Handler) movieOperations(id int) (*movies.Operations, error) {
	return h.movieService.Operations(id, h.fulfillmentControl != nil, h.downloadHealth())
}

func (h *Handler) handleMovieOperations(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid movie ID", http.StatusBadRequest)
		return
	}
	operations, err := h.movieOperations(id)
	if err != nil {
		http.Error(w, "Failed to load movie operations", http.StatusInternalServerError)
		return
	}
	if operations == nil {
		http.Error(w, "Movie not found", http.StatusNotFound)
		return
	}
	renderJSON(w, operations)
}

func (h *Handler) handleMovieDownloads(w http.ResponseWriter, r *http.Request) {
	scope := r.URL.Query().Get("scope")
	rows, err := h.movieService.Downloads(scope, h.fulfillmentControl != nil, h.downloadHealth())
	if err != nil {
		http.Error(w, "Failed to load downloads", http.StatusInternalServerError)
		return
	}
	combined := make([]any, 0, len(rows))
	for i := range rows {
		combined = append(combined, rows[i])
	}
	if h.showsService != nil {
		episodes, err := h.showsService.Downloads(scope, h.fulfillmentControl != nil, h.downloadHealth())
		if err != nil {
			http.Error(w, "Failed to load downloads", http.StatusInternalServerError)
			return
		}
		for i := range episodes {
			combined = append(combined, episodes[i])
		}
	}
	sort.SliceStable(combined, func(i, j int) bool {
		left := downloadRowOrder(combined[i])
		right := downloadRowOrder(combined[j])
		if left.active != right.active {
			return left.active
		}
		if left.active {
			if left.activity.Equal(right.activity) {
				return left.attemptID > right.attemptID
			}
			return left.activity.After(right.activity)
		}
		if left.finished.Equal(right.finished) {
			return left.attemptID > right.attemptID
		}
		return left.finished.After(right.finished)
	})
	renderJSON(w, combined)
}

type downloadOrder struct {
	active    bool
	activity  time.Time
	finished  time.Time
	attemptID int64
}

func downloadRowOrder(row any) downloadOrder {
	switch row := row.(type) {
	case movies.DownloadRow:
		active, activity, finished, attemptID := row.DownloadOrder()
		return downloadOrder{active: active, activity: activity, finished: finished, attemptID: attemptID}
	case shows.DownloadRow:
		return downloadOrder{active: row.Active, activity: row.LastActivity, finished: row.FinishedTime, attemptID: row.AttemptID}
	default:
		return downloadOrder{}
	}
}

func (h *Handler) handleMovieOperation(w http.ResponseWriter, r *http.Request) {
	if h.fulfillmentControl == nil {
		http.Error(w, "fulfillment control is unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid movie ID", http.StatusBadRequest)
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	var request movieOperationRequest
	if err := decoder.Decode(&request); err != nil || decoder.Decode(&struct{}{}) != io.EOF || request.Version == nil || request.IdempotencyKey == "" {
		http.Error(w, "invalid movie operation request", http.StatusBadRequest)
		return
	}
	operations, err := h.movieOperations(id)
	if err != nil {
		http.Error(w, "Failed to load movie operations", http.StatusInternalServerError)
		return
	}
	if operations == nil {
		http.Error(w, "Movie not found", http.StatusNotFound)
		return
	}
	if operations.Version != *request.Version {
		renderMovieOperationConflict(w, operations)
		return
	}
	command, err := operations.Command(chi.URLParam(r, "action"), request.CandidateRank)
	if err != nil {
		renderMovieOperationConflict(w, operations)
		return
	}
	actor := fulfillment.ActorSystem
	if userID, ok := auth.GetUserIDFromContext(r.Context()); ok {
		actor = fulfillment.Actor(string(fulfillment.ActorUserPrefix) + strconv.Itoa(userID))
	}
	_, err = h.fulfillmentControl.Execute(r.Context(), actor, fulfillment.InterventionCommand{IntentID: command.IntentID, Version: *request.Version, IdempotencyKey: request.IdempotencyKey, Action: command.Action, AttemptID: command.AttemptID, CandidateID: command.CandidateID})
	if err != nil {
		var commandErr *fulfillment.CommandError
		if errors.As(err, &commandErr) {
			refreshed, refreshErr := h.movieOperations(id)
			if refreshErr != nil || refreshed == nil {
				http.Error(w, "movie operation target changed and refresh failed", http.StatusServiceUnavailable)
				return
			}
			renderMovieOperationConflict(w, refreshed)
			return
		}
		http.Error(w, "movie operation unavailable", http.StatusServiceUnavailable)
		return
	}
	operations, err = h.movieOperations(id)
	if err != nil {
		http.Error(w, "operation applied but refresh failed", http.StatusServiceUnavailable)
		return
	}
	renderJSON(w, operations)
}

func renderMovieOperationConflict(w http.ResponseWriter, operations *movies.Operations) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	renderJSON(w, operations)
}

func (h *Handler) handleAddMovie(w http.ResponseWriter, r *http.Request) {
	var req AddMovieRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	if req.TmdbID == 0 {
		http.Error(w, "tmdbId is required", http.StatusBadRequest)
		return
	}
	root, ok := h.resolveRoot(w, r, rootfolders.Movie, req.RootFolderPath)
	if !ok {
		return
	}

	// Preserve the existing response code, but route duplicate delivery through
	// the lifecycle so metadata and durable work remain current.
	existing, err := h.movieService.GetByTmdbID(req.TmdbID)
	if err != nil {
		http.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	movie := &movies.Movie{
		TmdbID:           req.TmdbID,
		Title:            req.Title,
		Year:             req.Year,
		Monitored:        req.Monitored,
		QualityProfileID: req.QualityProfileID,
		RootFolderPath:   root,
	}

	if existing != nil {
		err = h.movieService.RefreshIntake(movie)
	} else {
		err = h.movieService.Add(movie, req.AddOptions.SearchForMovie)
	}
	if err != nil {
		http.Error(w, "Failed to add movie: "+err.Error(), http.StatusInternalServerError)
		return
	}

	if existing != nil {
		w.WriteHeader(http.StatusOK)
	} else {
		w.WriteHeader(http.StatusCreated)
	}
	renderJSON(w, movie)
}

// handleDeleteMovie stays disabled so every removal goes through preview and execute,
// which show each local and downloader effect before confirmation.
func (h *Handler) handleDeleteMovie(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "legacy movie deletion is disabled; use removal preview and execute", http.StatusGone)
}

func (h *Handler) handleMovieRemovalPreview(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid movie ID", http.StatusBadRequest)
		return
	}
	var options movies.RemovalOptions
	if err := json.NewDecoder(r.Body).Decode(&options); err != nil {
		http.Error(w, "Invalid removal options", http.StatusBadRequest)
		return
	}
	op, err := h.movieService.RemovalPreview(id, options)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	renderJSON(w, op)
}

func (h *Handler) handleMovieRemovalExecute(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "operationID"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid operation ID", http.StatusBadRequest)
		return
	}
	var req removalExecuteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid removal confirmation", http.StatusBadRequest)
		return
	}
	op, err := h.movieService.ExecuteRemoval(r.Context(), id, req.ConfirmationToken)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	renderJSON(w, op)
}

func (h *Handler) handleMovieLookup(w http.ResponseWriter, r *http.Request) {
	term := r.URL.Query().Get("term")
	if term == "" {
		http.Error(w, "term parameter is required", http.StatusBadRequest)
		return
	}

	results, err := h.movieService.SearchMetadata(term)
	if err != nil {
		http.Error(w, "Failed to search movies", http.StatusInternalServerError)
		return
	}

	renderJSON(w, results)
}
