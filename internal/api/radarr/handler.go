package radarr

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/naming"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"

	"github.com/go-chi/chi/v5"
)

// Handler serves the Radarr-compatible v3 API used by Seerr and other external tools.
type Handler struct {
	config         *Config
	movieService   *movies.Service
	qualityService *quality.Service
	services       arrcommon.Services
}

type Config struct {
	APIKey string
	// LiveAPIKey, when set, wins over APIKey so a regenerated key applies at once.
	LiveAPIKey func() string
	MoviesPath string
	// LiveMoviesPath, when set, wins over MoviesPath so a folder changed in Settings applies without a restart.
	LiveMoviesPath func() string
	// RootFolders, when set, serves every movie root; nil serves only the movies path.
	RootFolders *rootfolders.Service
	// LiveNaming reads the stored naming config; nil serves the defaults.
	LiveNaming func() (naming.Config, error)
}

func (h *Handler) moviesPath() string {
	if h.config.LiveMoviesPath != nil {
		return h.config.LiveMoviesPath()
	}
	return h.config.MoviesPath
}

// resolveRoot maps a requested root to a known movie root. Radarr requires
// rootFolderPath, so an empty one is unknown rather than the default.
func (h *Handler) resolveRoot(ctx context.Context, path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", rootfolders.ErrUnknown
	}
	if h.config.RootFolders != nil {
		return h.config.RootFolders.Resolve(ctx, rootfolders.Movie, path)
	}
	if filepath.Clean(path) != filepath.Clean(h.moviesPath()) {
		return "", rootfolders.ErrUnknown
	}
	return filepath.Clean(h.moviesPath()), nil
}

func New(cfg *Config, movieSvc *movies.Service, qualitySvc *quality.Service) *Handler {
	return &Handler{
		config:         cfg,
		movieService:   movieSvc,
		qualityService: qualitySvc,
	}
}

// SetServices must be called before the routes serve requests.
func (h *Handler) SetServices(services arrcommon.Services) { h.services = services }

// RegisterRoutes mounts the API-key middleware before any route, which chi requires.
func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Use(h.apiKeyMiddleware)

	// The server lowercases /api/v3 paths and trims a trailing slash, as ASP.NET routing
	// tolerates both, so every route here is lowercase.
	r.Get("/system/status", h.handleSystemStatus)
	r.Get("/health", h.handleHealth)
	r.Get("/diskspace", h.handleDiskSpace)
	r.Get("/config/host", h.handleConfigHost)

	r.Get("/qualityprofile", h.handleQualityProfiles)
	r.Get("/config/naming", h.handleNamingConfig)
	r.Get("/rootfolder", h.handleRootFolders)
	r.Get("/rootfolder/{id}", h.handleGetRootFolder)

	r.Get("/movie", h.handleListMovies)
	r.Post("/movie", h.handleAddMovie)
	r.Put("/movie", h.handleUpdateMovie)
	r.Get("/movie/lookup", h.handleMovieLookup)
	r.Post("/movie/import", h.handleImportMovies)
	r.Put("/movie/editor", h.handleEditMovies)
	r.Delete("/movie/editor", h.handleDeleteMovies)
	r.Get("/movie/{id}", h.handleGetMovie)
	r.Put("/movie/{id}", h.handleUpdateMovie)
	r.Delete("/movie/{id}", h.handleDeleteMovie)

	r.Get("/moviefile", h.handleListMovieFiles)
	r.Get("/moviefile/{id}", h.handleGetMovieFile)

	r.Get("/release", h.handleListReleases)
	r.Post("/release", h.handleGrabRelease)

	r.Post("/command", h.handleCommand)
	r.Get("/command", h.handleListCommands)
	r.Get("/command/{id}", h.handleGetCommand)

	r.Get("/tag", h.handleListTags)
	r.Post("/tag", h.handleCreateTag)
	r.Get("/tag/detail", h.handleTagDetails)
	r.Get("/tag/detail/{id}", h.handleTagDetail)
	r.Get("/tag/{id}", h.handleGetTag)
	r.Put("/tag/{id}", h.handleUpdateTag)
	r.Delete("/tag/{id}", h.handleDeleteTag)

	r.Get("/exclusions", h.handleListExclusions)
	r.Post("/exclusions", h.handleAddExclusion)
	r.Post("/exclusions/bulk", h.handleAddExclusions)
	r.Get("/exclusions/paged", h.handleListExclusionsPaged)
	r.Delete("/exclusions/{id}", h.handleDeleteExclusion)

	r.Get("/queue", h.handleQueue)
	r.Get("/queue/status", h.handleQueueStatus)
	r.Get("/queue/details", h.handleQueueDetails)
	r.Delete("/queue/bulk", h.handleDeleteQueueBulk)
	r.Delete("/queue/{id}", h.handleDeleteQueue)

	r.Get("/calendar", h.handleCalendar)
	r.Get("/wanted/missing", h.handleWantedMissing)
	r.Get("/wanted/cutoff", h.handleWantedCutoff)

	r.Get("/history", h.handleHistory)
	r.Get("/history/movie", h.handleMovieHistory)

	registerCustomFormats(r, h.qualityService)
}

// apiKeyMiddleware accepts only the API key, never a session: the web UI uses /api/admin.
func (h *Handler) apiKeyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiKey := r.Header.Get("X-Api-Key")
		if apiKey == "" {
			apiKey = r.URL.Query().Get("apikey")
		}

		want := h.config.APIKey
		if h.config.LiveAPIKey != nil {
			want = h.config.LiveAPIKey()
		}
		if want == "" || subtle.ConstantTimeCompare([]byte(apiKey), []byte(want)) != 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "Unauthorized - API key required"})
			return
		}

		next.ServeHTTP(w, r)
	})
}
