package server

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/api/intake"
	"github.com/theoneandonlyenx/arrgo/internal/api/radarr"
	"github.com/theoneandonlyenx/arrgo/internal/api/sonarr"
	"github.com/theoneandonlyenx/arrgo/internal/apikeys"
	"github.com/theoneandonlyenx/arrgo/internal/exclusions"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/library"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
	"github.com/theoneandonlyenx/arrgo/internal/tags"
	"github.com/theoneandonlyenx/arrgo/internal/wanted"

	"github.com/go-chi/chi/v5"
)

// arrAPIRoots are the Radarr/Sonarr API roots. /api/v3 picks the API by Host; the prefixed
// roots let phone apps and dashboards reach either API through one address, using the
// "URL base" field every client has.
var arrAPIRoots = []string{"/api/v3", "/radarr/api/v3", "/sonarr/api/v3"}

// normalizeArrPath puts Radarr/Sonarr API paths in arrcommon.CanonicalPath form.
func normalizeArrPath(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lower := strings.ToLower(r.URL.Path)
		for _, root := range arrAPIRoots {
			if lower == root || strings.HasPrefix(lower, root+"/") {
				r.URL.Path = arrcommon.CanonicalPath(r.URL.Path)
				r.URL.RawPath = ""
				break
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) mountArrAPIs() {
	services := s.arrServices()

	radarrCfg := &radarr.Config{
		LiveMoviesPath: func() string { return s.cfg.MediaPaths().MoviesPath },
	}
	if s.rootFolders != nil {
		radarrCfg.RootFolders = s.rootFolders
	}
	if s.namingStore != nil {
		radarrCfg.LiveNaming = s.namingStore.Load
	}
	radarrAPI := radarr.New(radarrCfg, s.movieService, s.qualityService)
	radarrAPI.SetServices(services)
	radarrRoutes := chi.NewRouter()
	radarrRoutes.Use(arrcommon.VersionHeader(arrcommon.RadarrVersion))
	radarrAPI.RegisterRoutes(radarrRoutes)
	intakeDeps := intake.Deps{Indexers: s.managedIndexers, Releases: s}
	radarr.RegisterIntakeRoutes(radarrRoutes, intakeDeps)

	sonarrAPI := sonarr.New(s.showService, s.qualityService, s.cfg)
	sonarrAPI.SetServices(services)
	if s.rootFolders != nil {
		sonarrAPI.SetRootFolders(s.rootFolders)
	}
	if s.namingStore != nil {
		sonarrAPI.SetNaming(s.namingStore.Load)
	}
	sonarrRoutes := chi.NewRouter()
	sonarrRoutes.Use(arrcommon.VersionHeader(arrcommon.SonarrVersion))
	sonarrAPI.RegisterRoutes(sonarrRoutes)
	sonarr.RegisterIntakeRoutes(sonarrRoutes, intakeDeps)

	mount := func(root string, pick func(*http.Request) http.Handler, scope func(*http.Request) apikeys.Scope) {
		s.router.Route(root, func(r chi.Router) {
			r.Use(s.DBLogger("PublicAPI"))
			r.Use(s.apiKeyMiddleware(scope))
			r.Handle("/*", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				http.StripPrefix(root, pick(req)).ServeHTTP(w, req)
			}))
		})
	}
	// Radarr and Sonarr share several /api/v3 paths (notably /rootfolder), so the bare root
	// picks by Host: Docker aliases "sonarr" or a "sonarr." domain get Sonarr.
	mount("/api/v3", func(req *http.Request) http.Handler {
		if isSonarrHost(req.Host) {
			return sonarrRoutes
		}
		return radarrRoutes
	}, func(req *http.Request) apikeys.Scope {
		if isPushPath(req.URL.Path) {
			return apikeys.ScopePush
		}
		if isSonarrHost(req.Host) {
			return apikeys.ScopeSonarr
		}
		return apikeys.ScopeRadarr
	})
	mount("/radarr/api/v3", func(*http.Request) http.Handler { return radarrRoutes }, func(req *http.Request) apikeys.Scope {
		if isPushPath(req.URL.Path) {
			return apikeys.ScopePush
		}
		return apikeys.ScopeRadarr
	})
	mount("/sonarr/api/v3", func(*http.Request) http.Handler { return sonarrRoutes }, func(req *http.Request) apikeys.Scope {
		if isPushPath(req.URL.Path) {
			return apikeys.ScopePush
		}
		return apikeys.ScopeSonarr
	})
}

// isPushPath reports whether the request targets autobrr's release push endpoint.
func isPushPath(path string) bool {
	return strings.HasSuffix(strings.TrimRight(strings.ToLower(path), "/"), "/release/push")
}

func (s *Server) arrServices() arrcommon.Services {
	services := arrcommon.Services{Control: s, Downloader: s.downloader, Health: s.arrHealth, Host: s.arrHostInfo}
	if search := s.fulfillmentSearch(); search != nil {
		services.Search = search
	}
	services.Cutoff = arrCutoff{s}
	if s.db != nil {
		services.Fulfillment = fulfillment.NewRepository(s.db.DB)
		services.Tags = tags.NewStore(s.db.DB)
		services.Exclusions = exclusions.NewStore(s.db.DB)
	}
	return services
}

func (s *Server) arrHostInfo() arrcommon.HostInfo {
	// No stored key exists to echo back; clients configure their own key.
	return arrcommon.HostInfo{BindAddress: s.cfg.Server.Host, Port: s.cfg.Server.Port, ShowsPath: s.cfg.MediaPaths().ShowsPath}
}

const healthWiki = "https://wiki.servarr.com/radarr/system#health"

// arrHealth turns ArrGo's own checks into Radarr/Sonarr health items; healthy is empty.
func (s *Server) arrHealth(ctx context.Context) []arrcommon.HealthCheck {
	checks := []arrcommon.HealthCheck{}
	add := func(source, kind, msg string) {
		checks = append(checks, arrcommon.HealthCheck{Source: source, Type: kind, Message: msg, WikiURL: healthWiki})
	}

	if s.reconciliation != nil {
		if h, err := s.reconciliation.DownloaderHealth(); err != nil {
			add("DownloadClientCheck", "warning", "Unable to read download client health: "+err.Error())
		} else if h != nil && h.State != "" && h.State != "healthy" {
			add("DownloadClientCheck", "error", "Unable to communicate with the download client ("+h.State+"): "+h.Reason)
		}
	}

	if s.library != nil {
		if h, err := s.library.Health(); err == nil && h != nil {
			if n := h.Counts[library.StateMissing]; n > 0 {
				add("ImportedFilesCheck", "warning", fmt.Sprintf("%d imported files are missing from disk", n))
			}
		}
	}

	if s.cfg != nil {
		media := s.cfg.MediaPaths()
		for _, root := range []struct{ label, path string }{{"Movies", media.MoviesPath}, {"Shows", media.ShowsPath}} {
			switch {
			case root.path == "":
			case !dirExists(root.path):
				add("RootFolderCheck", "error", fmt.Sprintf("%s root folder is missing: %s", root.label, root.path))
			case syscall.Access(root.path, 2) != nil:
				add("RootFolderCheck", "error", fmt.Sprintf("%s root folder is not writable: %s", root.label, root.path))
			}
		}
	}

	if s.settingsService != nil {
		key, err := s.settingsService.Get(settings.KeyTMDBAPIKey)
		if err == nil && key == "" && (s.cfg == nil || s.cfg.TMDB.APIKey == "") {
			add("MetadataCheck", "error", "TMDb API key is not configured")
		}
	}

	if s.managedIndexers != nil {
		if list, err := s.managedIndexers.ListConfigurations(ctx); err == nil {
			enabled := false
			for _, c := range list {
				enabled = enabled || c.Enabled
			}
			if !enabled {
				add("IndexerCheck", "warning", "No indexers are enabled, so searches cannot find releases")
			}
		}
	}
	return checks
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isSonarrHost(host string) bool {
	host = strings.TrimSpace(strings.ToLower(host))
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	return host == "sonarr" || strings.HasPrefix(host, "sonarr.")
}

// arrCutoff serves /wanted/cutoff from the upgrades service. It reads s.wanted per call
// because routes are built before SetWanted runs.
type arrCutoff struct{ s *Server }

func (c arrCutoff) records(kind wanted.Kind) ([]wanted.Record, error) {
	if c.s.wanted == nil {
		return nil, nil
	}
	return c.s.wanted.Cutoff(kind)
}

func (c arrCutoff) CutoffUnmetMovieIDs(context.Context) ([]int, error) {
	records, err := c.records(wanted.KindMovie)
	ids := make([]int, 0, len(records))
	for _, r := range records {
		ids = append(ids, r.MovieID)
	}
	return ids, err
}

// CutoffUnmetEpisodeIDs maps each record's show, season and episode to the episode row ID.
func (c arrCutoff) CutoffUnmetEpisodeIDs(context.Context) ([]int, error) {
	records, err := c.records(wanted.KindEpisode)
	if err != nil || c.s.showService == nil {
		return nil, err
	}
	ids := []int{}
	details := map[int]*shows.ShowDetail{}
	for _, r := range records {
		detail, ok := details[r.ShowID]
		if !ok {
			if detail, err = c.s.showService.Get(r.ShowID); err != nil || detail == nil {
				continue
			}
			details[r.ShowID] = detail
		}
		for _, sd := range detail.Seasons {
			for _, ep := range sd.Episodes {
				if ep.SeasonNumber == r.Season && ep.EpisodeNumber == r.Episode {
					ids = append(ids, ep.ID)
				}
			}
		}
	}
	return ids, nil
}
