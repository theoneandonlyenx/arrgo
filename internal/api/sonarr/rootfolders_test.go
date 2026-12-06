package sonarr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

type rootsFixture struct {
	router     http.Handler
	svc        *shows.Service
	dir        string
	def, extra rootfolders.Folder
}

func newRootsFixture(t *testing.T) *rootsFixture {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	dir := t.TempDir()
	cfg := &config.Config{Media: config.MediaConfig{MoviesPath: filepath.Join(dir, "movies"), ShowsPath: filepath.Join(dir, "tv")}}
	for _, path := range []string{cfg.Media.MoviesPath, cfg.Media.ShowsPath, filepath.Join(dir, "anime")} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	roots := rootfolders.New(db, cfg.MediaPaths)
	ctx := context.Background()
	if err := roots.SyncDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	extra, err := roots.Create(ctx, rootfolders.Show, filepath.Join(dir, "anime"))
	if err != nil {
		t.Fatal(err)
	}
	list, err := roots.List(ctx, rootfolders.Show)
	if err != nil {
		t.Fatal(err)
	}

	tmdbServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tv/1396":
			_ = json.NewEncoder(w).Encode(tmdb.TVShowDetails{ID: 1396, Name: "Breaking Bad", Seasons: []tmdb.TVSeasonSummary{{SeasonNumber: 1, EpisodeCount: 1}}})
		case "/tv/1396/external_ids":
			_ = json.NewEncoder(w).Encode(tmdb.TVExternalIDs{ID: 1396})
		case "/tv/1396/season/1":
			_ = json.NewEncoder(w).Encode(tmdb.TVSeasonDetails{SeasonNumber: 1, Episodes: []tmdb.TVEpisode{{ID: 1, SeasonNumber: 1, EpisodeNumber: 1, AirDate: "2008-01-20"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(tmdbServer.Close)
	client := tmdb.NewClient("test")
	client.SetBaseURL(tmdbServer.URL)

	svc := shows.NewService(db, cfg, client, nil, nil, nil, nil)
	repo := fulfillment.NewRepository(db.DB)
	clock := fixedClock{time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	if err := svc.ConfigureFulfillment(fulfillment.NewEngine(repo, clock, nil), fulfillment.NewScheduler(repo, clock), nil, clock); err != nil {
		t.Fatal(err)
	}
	h := New(svc, nil, cfg)
	h.SetRootFolders(roots)
	router := chi.NewRouter()
	h.RegisterRoutes(router)
	return &rootsFixture{router: router, svc: svc, dir: dir, def: list[0], extra: extra}
}

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time { return c.now }

func (f *rootsFixture) do(method, path, body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	f.router.ServeHTTP(rr, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rr
}

func TestRootFoldersListsEveryShowRoot(t *testing.T) {
	f := newRootsFixture(t)

	var folders []RootFolder
	rr := f.do(http.MethodGet, "/rootfolder", "")
	if err := json.Unmarshal(rr.Body.Bytes(), &folders); err != nil {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
	if len(folders) != 2 || folders[0].Path != f.def.Path || folders[1].ID != int(f.extra.ID) || !folders[1].Accessible || folders[1].FreeSpace == 0 {
		t.Fatalf("folders = %+v", folders)
	}
	var one RootFolder
	rr = f.do(http.MethodGet, "/rootfolder/"+strconv.FormatInt(f.extra.ID, 10), "")
	if err := json.Unmarshal(rr.Body.Bytes(), &one); err != nil || one.Path != f.extra.Path {
		t.Fatalf("get: %d %s", rr.Code, rr.Body.String())
	}
	if rr := f.do(http.MethodGet, "/rootfolder/999", ""); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown id: %d", rr.Code)
	}
}

func TestCreateRootFolderGoesThroughService(t *testing.T) {
	f := newRootsFixture(t)
	path := filepath.Join(f.dir, "kids")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	var created RootFolder
	rr := f.do(http.MethodPost, "/rootfolder", `{"path":"`+path+`"}`)
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil || rr.Code != http.StatusOK || created.Path != path || created.ID == 0 {
		t.Fatalf("create: %d %s", rr.Code, rr.Body.String())
	}
	for _, bad := range []string{filepath.Join(f.dir, "missing"), filepath.Join(f.dir, "movies")} {
		rr := f.do(http.MethodPost, "/rootfolder", `{"path":"`+bad+`"}`)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "errorMessage") {
			t.Fatalf("%s: %d %s", bad, rr.Code, rr.Body.String())
		}
	}
}

func TestAddSeriesUsesKnownShowRoots(t *testing.T) {
	f := newRootsFixture(t)

	rr := f.do(http.MethodPost, "/series", `{"title":"X","tmdbId":1396,"qualityProfileId":1,"rootFolderPath":"`+filepath.Join(f.dir, "movies")+`"}`)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "unknown root folder") {
		t.Fatalf("movie root: %d %s", rr.Code, rr.Body.String())
	}
	rr = f.do(http.MethodPost, "/series", `{"title":"Breaking Bad","tmdbId":1396,"qualityProfileId":1,"rootFolderPath":"`+f.extra.Path+`/"}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("second root: %d %s", rr.Code, rr.Body.String())
	}
	show, err := f.svc.GetByTmdbID(1396)
	if err != nil || show == nil || show.RootFolderPath != f.extra.Path {
		t.Fatalf("stored = %+v, %v", show, err)
	}

	rr = f.do(http.MethodPost, "/series", `{"title":"Breaking Bad","tmdbId":1396,"qualityProfileId":1,"rootFolderPath":"`+f.def.Path+`"}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("re-add: %d %s", rr.Code, rr.Body.String())
	}
	if show, _ := f.svc.GetByTmdbID(1396); show.RootFolderPath != f.extra.Path {
		t.Fatalf("re-add moved the show to %q", show.RootFolderPath)
	}
}
