package radarr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/exclusions"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"

	"github.com/go-chi/chi/v5"
)

type RadarrMovie struct {
	ID                  int              `json:"id"`
	Title               string           `json:"title"`
	TmdbID              int              `json:"tmdbId"`
	Year                int              `json:"year"`
	Overview            string           `json:"overview,omitempty"`
	Images              []any            `json:"images"`
	Monitored           bool             `json:"monitored"`
	IsAvailable         bool             `json:"isAvailable"`
	Tags                []int            `json:"tags"`
	Status              string           `json:"status"`
	QualityProfileID    int              `json:"qualityProfileId"`
	RootFolderPath      string           `json:"rootFolderPath"`
	Added               time.Time        `json:"added"`
	HasFile             bool             `json:"hasFile"`
	TitleSlug           string           `json:"titleSlug"`
	Path                string           `json:"path,omitempty"`
	MovieFileID         int              `json:"movieFileId"`
	SizeOnDisk          int64            `json:"sizeOnDisk"`
	MovieFile           *RadarrMovieFile `json:"movieFile,omitempty"`
	FulfillmentIntentID int64            `json:"fulfillmentIntentId,omitempty"`
	IntentState         string           `json:"intentState,omitempty"`
	IntentReason        string           `json:"intentReason,omitempty"`
	MetadataStatus      string           `json:"metadataStatus,omitempty"`
	SearchEligible      bool             `json:"searchEligible"`
	NextActionAt        time.Time        `json:"nextActionAt,omitempty"`
}

type RadarrMovieFile struct {
	ID           int    `json:"id"`
	MovieID      int    `json:"movieId"`
	RelativePath string `json:"relativePath,omitempty"`
	Path         string `json:"path,omitempty"`
	Size         int64  `json:"size"`
}

type AddMovieRequest struct {
	Title               string `json:"title"`
	TmdbID              int    `json:"tmdbId"`
	Year                int    `json:"year"`
	QualityProfileID    int    `json:"qualityProfileId"`
	RootFolderPath      string `json:"rootFolderPath"`
	MinimumAvailability string `json:"minimumAvailability"`
	Monitored           bool   `json:"monitored"`
	Tags                []int  `json:"tags"`
	AddOptions          struct {
		SearchForMovie bool   `json:"searchForMovie"`
		Monitor        string `json:"monitor"`
	} `json:"addOptions"`
}

func (h *Handler) handleListMovies(w http.ResponseWriter, r *http.Request) {
	var movieList []movies.Movie
	var err error
	if v := r.URL.Query().Get("tmdbId"); v != "" {
		tmdbID, convErr := strconv.Atoi(v)
		if convErr != nil {
			http.Error(w, "invalid tmdbId", http.StatusBadRequest)
			return
		}
		var one *movies.Movie
		if one, err = h.movieService.GetByTmdbID(tmdbID); one != nil {
			movieList = []movies.Movie{*one}
		}
	} else {
		movieList, err = h.movieService.List()
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	radarrMovies := make([]RadarrMovie, 0, len(movieList))
	for i := range movieList {
		radarrMovies = append(radarrMovies, h.toRadarrMovie(&movieList[i]))
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(radarrMovies)
}

func (h *Handler) handleGetMovie(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "invalid movie ID", http.StatusBadRequest)
		return
	}

	movie, err := h.movieService.Get(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if movie == nil {
		http.Error(w, "movie not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(h.toRadarrMovie(movie))
}

func (h *Handler) handleAddMovie(w http.ResponseWriter, r *http.Request) {
	var req AddMovieRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	movie, created, status, err := h.addMovie(r.Context(), req)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if created {
		w.WriteHeader(http.StatusCreated)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	json.NewEncoder(w).Encode(h.toRadarrMovie(movie))
}

// addMovie validates and adds (or refreshes) one movie, shared by POST /movie and POST
// /movie/import. On failure it returns the HTTP status that fits the error.
func (h *Handler) addMovie(ctx context.Context, req AddMovieRequest) (movie *movies.Movie, created bool, status int, err error) {
	if req.TmdbID == 0 {
		return nil, false, http.StatusBadRequest, errors.New("tmdbId is required")
	}
	if strings.TrimSpace(req.Title) == "" {
		return nil, false, http.StatusBadRequest, errors.New("title is required")
	}
	root, err := h.resolveRoot(ctx, req.RootFolderPath)
	if errors.Is(err, rootfolders.ErrUnknown) {
		return nil, false, http.StatusBadRequest, errors.New("unknown root folder")
	} else if err != nil {
		return nil, false, http.StatusInternalServerError, errors.New("root folders unavailable")
	}
	if h.qualityService == nil {
		return nil, false, http.StatusServiceUnavailable, errors.New("quality profiles unavailable")
	}
	if profile, err := h.qualityService.Get(req.QualityProfileID); err != nil || profile == nil {
		return nil, false, http.StatusBadRequest, errors.New("unknown quality profile")
	}

	// Retain Radarr's duplicate response status, but always delegate intake so
	// TMDb metadata and lifecycle scheduling are refreshed.
	existing, err := h.movieService.GetByTmdbID(req.TmdbID)
	if err != nil {
		return nil, false, http.StatusInternalServerError, err
	}

	movie = &movies.Movie{
		TmdbID:           req.TmdbID,
		Title:            req.Title,
		Year:             req.Year,
		Monitored:        req.Monitored,
		QualityProfileID: req.QualityProfileID,
		RootFolderPath:   root,

		MinimumAvailability: movies.NormalizeMinimumAvailability(req.MinimumAvailability),
	}

	if existing != nil {
		err = h.movieService.RefreshIntake(movie)
	} else {
		err = h.movieService.Add(movie, req.AddOptions.SearchForMovie)
	}
	if err != nil {
		log.Printf("Failed to add movie: %v", err)
		return nil, false, http.StatusInternalServerError, err
	}

	if len(req.Tags) > 0 && h.services.Tags != nil {
		if err := h.services.Tags.SetMovieTags(movie.ID, req.Tags); err != nil {
			return nil, false, http.StatusInternalServerError, err
		}
	}

	log.Printf("Added movie via Public API: %s (TMDb: %d, Search: %v)",
		movie.Title, movie.TmdbID, req.AddOptions.SearchForMovie)
	return movie, existing == nil, http.StatusOK, nil
}

var errMovieNotFound = errors.New("movie not found")

func (h *Handler) handleDeleteMovie(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid movie ID", http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	if err := h.removeMovie(r.Context(), id, q.Get("deleteFiles") == "true", q.Get("addImportExclusion") == "true"); err != nil {
		if errors.Is(err, errMovieNotFound) {
			http.Error(w, err.Error(), http.StatusNotFound)
		} else {
			http.Error(w, err.Error(), http.StatusConflict)
		}
		return
	}
	w.WriteHeader(http.StatusOK)
}

// removeMovie is shared by DELETE /movie/{id} and DELETE /movie/editor. An unknown movie
// returns errMovieNotFound. deleteFiles runs ArrGo's explicit removal (library files, torrents
// and partial data) and keeps the movie as an unmonitored row so a later request can revive it;
// without it only the durable automation is cancelled.
func (h *Handler) removeMovie(ctx context.Context, id int, deleteFiles, addImportExclusion bool) error {
	movie, err := h.movieService.Get(id)
	if err != nil {
		return err
	}
	if movie == nil {
		return errMovieNotFound
	}
	if err := h.removeMovieEffects(ctx, id, deleteFiles); err != nil {
		return err
	}
	if addImportExclusion && h.services.Exclusions != nil {
		_, err := h.services.Exclusions.Add(exclusions.Exclusion{MediaType: exclusions.Movie, TmdbID: movie.TmdbID, Title: movie.Title, Year: movie.Year})
		return err
	}
	return nil
}

func (h *Handler) removeMovieEffects(ctx context.Context, id int, deleteFiles bool) error {
	if !deleteFiles {
		return h.movieService.CancelCompatibility(ctx, id)
	}
	op, err := h.movieService.RemovalPreview(id, movies.RemovalOptions{
		CancelFulfillment: true, Unmonitor: true, DeletePartialData: true, DeleteLibraryFile: true,
	})
	if err != nil {
		return err
	}
	result, err := h.movieService.ExecuteRemoval(ctx, op.ID, op.ConfirmationToken)
	if err != nil {
		return err
	}
	if result.State != "completed" {
		return fmt.Errorf("movie removal is %s; retry the delete", result.State)
	}
	return nil
}

func (h *Handler) handleMovieLookup(w http.ResponseWriter, r *http.Request) {
	term := r.URL.Query().Get("term")
	if term == "" {
		http.Error(w, "term is required", http.StatusBadRequest)
		return
	}

	tmdbResults, err := h.movieService.LookupMetadata(term)
	if err != nil {
		log.Printf("Lookup failed: %v", err)
		http.Error(w, "Lookup failed", http.StatusInternalServerError)
		return
	}

	results := []RadarrMovie{}
	for _, tr := range tmdbResults {
		existing, _ := h.movieService.GetByTmdbID(tr.ID)
		if existing != nil {
			results = append(results, h.toRadarrMovie(existing))
		} else {
			results = append(results, toRadarrMovieFromTmdb(tr))
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(results)
}

func toRadarrMovieFromTmdb(tr tmdb.MovieResult) RadarrMovie {
	year := 0
	if len(tr.Year) >= 4 {
		year, _ = strconv.Atoi(tr.Year[:4])
	}

	return RadarrMovie{
		Title:  tr.Title,
		TmdbID: tr.ID,
		Year:   year,
		Images: []any{
			map[string]string{
				"coverType": "poster",
				"remoteUrl": "https://image.tmdb.org/t/p/w500" + tr.PosterPath,
			},
		},
		Status:    "released",
		Tags:      []int{},
		Monitored: false,
		Overview:  tr.Overview,
	}
}

func (h *Handler) toRadarrMovie(m *movies.Movie) RadarrMovie {
	var movieFile *RadarrMovieFile
	size := int64(0)
	if file, err := h.movieService.ImportedFile(m.ID); err == nil && file != nil {
		size = file.SizeBytes
		movieFile = &RadarrMovieFile{
			ID:      int(file.ID),
			MovieID: m.ID,
			Path:    file.Path,
			Size:    file.SizeBytes,
		}
	}

	// A movie linked to a fulfillment intent is available only once its import is committed;
	// a stale has_file must never mark it available. Unlinked movies still use has_file.
	available := m.HasFile
	if m.FulfillmentIntentID != 0 {
		available = movieFile != nil
	}
	status := "released"
	if !m.IsAvailable && !available {
		status = "unreleased"
	}

	images := []any{}
	if m.PosterPath != "" {
		remoteURL := m.PosterPath
		if !strings.HasPrefix(remoteURL, "http") {
			remoteURL = "https://image.tmdb.org/t/p/w500" + remoteURL
		}
		images = append(images, map[string]string{
			"coverType": "poster",
			"remoteUrl": remoteURL,
		})
	}

	return RadarrMovie{
		ID:                  m.ID,
		Title:               m.Title,
		TmdbID:              m.TmdbID,
		Year:                m.Year,
		Overview:            m.Overview,
		Images:              images,
		Monitored:           m.Monitored,
		IsAvailable:         m.IsAvailable || available,
		Tags:                h.movieTags(m.ID),
		Status:              status,
		QualityProfileID:    m.QualityProfileID,
		RootFolderPath:      m.RootFolderPath,
		Added:               m.AddedAt,
		HasFile:             movieFile != nil,
		TitleSlug:           movieSlug(m.Title, m.Year),
		MovieFileID:         movieFileID(movieFile),
		SizeOnDisk:          size,
		MovieFile:           movieFile,
		FulfillmentIntentID: m.FulfillmentIntentID,
		IntentState:         m.IntentState,
		IntentReason:        m.IntentReason,
		MetadataStatus:      m.MetadataStatus,
		SearchEligible:      m.SearchEligible,
		NextActionAt:        m.NextActionAt,
	}
}

func (h *Handler) movieTags(id int) []int {
	if h.services.Tags != nil {
		if ids, err := h.services.Tags.MovieTags(id); err == nil {
			return ids
		}
	}
	return []int{}
}

func movieFileID(file *RadarrMovieFile) int {
	if file == nil {
		return 0
	}
	return file.ID
}

// movieSlug produces the Radarr-style titleSlug (lowercase, non-alphanumeric
// runs collapsed to dashes) that Seerr stores as the media's
// externalServiceSlug. Seerr only populates downloadStatus when that slug is
// set, so omitting it silently disables queue progress in the request portal.
func movieSlug(title string, year int) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(title) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if year > 0 {
		slug += "-" + strconv.Itoa(year)
	}
	return slug
}
