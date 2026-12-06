package radarr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

type countingSearch struct {
	mu      sync.Mutex
	intents []int64
}

func (s *countingSearch) Search(_ context.Context, intentID int64, _ fulfillment.SearchTrigger, _ fulfillment.Actor, _ string) (*fulfillment.SearchResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.intents = append(s.intents, intentID)
	return &fulfillment.SearchResult{}, nil
}

type commandFixture struct {
	router http.Handler
	svc    *movies.Service
	search *countingSearch
	repo   *movies.Repository
	fulfil *fulfillment.Repository
}

func newCommandFixture(t *testing.T) *commandFixture {
	t.Helper()
	db := newTestDB(t)
	t.Cleanup(func() { db.Close() })
	cfg := &config.Config{Media: config.MediaConfig{MoviesPath: "/media/movies"}}
	qualitySvc := quality.NewService(quality.NewRepository(db))
	svc := movies.NewService(db, cfg, emptyQueueDownloader{}, nil, qualitySvc, nil, nil, nil)
	repo := fulfillment.NewRepository(db.DB)
	clock := fulfillment.RealClock{}
	search := &countingSearch{}
	if err := svc.ConfigureFulfillment(fulfillment.NewEngine(repo, clock, nil), fulfillment.NewScheduler(repo, clock), search, clock); err != nil {
		t.Fatal(err)
	}
	api := New(&Config{APIKey: "test-api-key", MoviesPath: cfg.Media.MoviesPath}, svc, qualitySvc)
	return &commandFixture{router: setupPublicRouter(api), svc: svc, search: search, repo: movies.NewRepository(db), fulfil: repo}
}

// addMovie stores a movie that the lifecycle considers search-eligible.
func (f *commandFixture) addMovie(t *testing.T, tmdbID int, monitored, hasFile bool) *movies.Movie {
	t.Helper()
	movie := &movies.Movie{TmdbID: tmdbID, Title: "Movie " + strconv.Itoa(tmdbID), Year: 2020, Monitored: monitored, QualityProfileID: 1, RootFolderPath: "/media/movies"}
	if err := f.svc.Add(movie, false); err != nil {
		t.Fatal(err)
	}
	movie.MetadataStatus, movie.IsAvailable = "tmdb", true
	if err := f.repo.Update(movie); err != nil {
		t.Fatal(err)
	}
	if hasFile {
		seedRadarrCanonicalImport(t, f.svc, f.fulfil, movie, time.Now().UTC())
	}
	return movie
}

func (f *commandFixture) post(body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	f.router.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/command", strings.NewReader(body)))
	return rr
}

func TestCommandNamesAreCaseInsensitiveAndCanonical(t *testing.T) {
	f := newCommandFixture(t)
	movie := f.addMovie(t, 1, true, false)
	rr := f.post(`{"name":"moviesSearch","movieIds":[` + strconv.Itoa(movie.ID) + `]}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
	}
	var cmd map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &cmd); err != nil {
		t.Fatal(err)
	}
	id, _ := cmd["id"].(float64)
	if cmd["name"] != "MoviesSearch" || cmd["commandName"] != "MoviesSearch" || cmd["status"] != "completed" || cmd["trigger"] != "manual" || cmd["result"] != "successful" || cmd["priority"] != "normal" || id < 1 || id > 1<<31-1 {
		t.Fatalf("command=%v", cmd)
	}
	for _, key := range []string{"message", "body", "queued", "started", "ended", "stateChangeTime", "sendUpdatesToClient", "updateScheduledTask"} {
		if _, ok := cmd[key]; !ok {
			t.Fatalf("command lacks %q: %v", key, cmd)
		}
	}
	if len(f.search.intents) != 1 {
		t.Fatalf("searches=%v, want one durable search", f.search.intents)
	}
}

func TestCommandIDsAreUnique(t *testing.T) {
	f := newCommandFixture(t)
	seen := map[float64]bool{}
	for range 5 {
		var cmd map[string]any
		_ = json.Unmarshal(f.post(`{"name":"RssSync"}`).Body.Bytes(), &cmd)
		id := cmd["id"].(float64)
		if seen[id] {
			t.Fatalf("duplicate command id %v", id)
		}
		seen[id] = true
	}
}

func TestMovieSearchAliasAndValidation(t *testing.T) {
	f := newCommandFixture(t)
	movie := f.addMovie(t, 1, true, false)
	id := strconv.Itoa(movie.ID)
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"alias", `{"name":"MovieSearch","movieIds":[` + id + `]}`, http.StatusCreated},
		{"missing ids", `{"name":"MoviesSearch"}`, http.StatusBadRequest},
		{"unknown movie", `{"name":"MoviesSearch","movieIds":[` + id + `,99999]}`, http.StatusNotFound},
		{"unknown command", `{"name":"Format C"}`, http.StatusBadRequest},
		{"no name", `{}`, http.StatusBadRequest},
		{"malformed", `{`, http.StatusBadRequest},
		{"wrong id type", `{"name":"MoviesSearch","movieIds":"1"}`, http.StatusBadRequest},
		{"refresh without ids", `{"name":"RefreshMovie"}`, http.StatusCreated},
		{"refresh with ids", `{"name":"rescanmovie","movieIds":[` + id + `]}`, http.StatusCreated},
		{"rss sync", `{"name":"RssSync"}`, http.StatusCreated},
		{"cutoff", `{"name":"CutoffUnmetMoviesSearch"}`, http.StatusCreated},
		{"refresh downloads", `{"name":"RefreshMonitoredDownloads"}`, http.StatusCreated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rr := f.post(tc.body); rr.Code != tc.want {
				t.Fatalf("status=%d, want %d (%s)", rr.Code, tc.want, rr.Body)
			}
		})
	}
	if len(f.search.intents) != 1 {
		t.Fatalf("only the alias should search; searches=%v", f.search.intents)
	}
}

func TestMissingMoviesSearchSearchesOnlyMissingMonitoredMovies(t *testing.T) {
	f := newCommandFixture(t)
	missing := f.addMovie(t, 1, true, false)
	f.addMovie(t, 2, false, false)
	f.addMovie(t, 3, true, true)
	if rr := f.post(`{"name":"MissingMoviesSearch"}`); rr.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
	}
	if len(f.search.intents) != 1 {
		t.Fatalf("searches=%v, want exactly the missing monitored movie", f.search.intents)
	}
	got, err := f.svc.Get(missing.ID)
	if err != nil || got == nil || got.FulfillmentIntentID != f.search.intents[0] {
		t.Fatalf("searched intent %v is not the missing movie's %+v", f.search.intents, got)
	}
}

func TestMissingMoviesSearchSkipsUnlinkedMovies(t *testing.T) {
	api, movieSvc, db := setupPublicTestAPI(t)
	defer db.Close()
	movie := &movies.Movie{TmdbID: 1, Title: "A", Year: 2020, Monitored: true, QualityProfileID: 1}
	if err := movieSvc.Add(movie, false); err != nil {
		t.Fatal(err)
	}
	// Unlinked movies are never search-eligible, so there is nothing to refuse and nothing searched.
	rr := httptest.NewRecorder()
	setupPublicRouter(api).ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/command", strings.NewReader(`{"name":"MissingMoviesSearch"}`)))
	if rr.Code != http.StatusCreated {
		t.Fatalf("status=%d, want 201", rr.Code)
	}
}

func TestCommandListAndPoll(t *testing.T) {
	f := newCommandFixture(t)
	get := func(target string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		f.router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, target, nil))
		return rr
	}
	if rr := get("/command"); rr.Code != http.StatusOK || strings.TrimSpace(rr.Body.String()) != "[]" {
		t.Fatalf("list=%d %q", rr.Code, rr.Body)
	}
	var cmd arrcommon.CommandResource
	rr := get("/command/42")
	if err := json.Unmarshal(rr.Body.Bytes(), &cmd); err != nil || rr.Code != http.StatusOK || cmd.ID != 42 || cmd.Status != "completed" {
		t.Fatalf("poll=%d %s", rr.Code, rr.Body)
	}
	for _, bad := range []string{"0", "-3", "abc", "2147483648", "99999999999"} {
		if rr := get("/command/" + bad); rr.Code != http.StatusBadRequest {
			t.Fatalf("/command/%s status=%d, want 400", bad, rr.Code)
		}
	}
}
