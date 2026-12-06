package radarr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

type releaseControl struct {
	repo *fulfillment.Repository
	cmds []fulfillment.InterventionCommand
	acts []fulfillment.Actor
	seen map[string]bool
	err  error
}

func (c *releaseControl) Execute(_ context.Context, actor fulfillment.Actor, cmd fulfillment.InterventionCommand) (*fulfillment.InterventionResult, error) {
	c.cmds = append(c.cmds, cmd)
	c.acts = append(c.acts, actor)
	if c.err != nil {
		return nil, c.err
	}
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	applied := !c.seen[cmd.IdempotencyKey]
	c.seen[cmd.IdempotencyKey] = true
	return &fulfillment.InterventionResult{Applied: applied}, nil
}

func (c *releaseControl) Status(id int64) (*fulfillment.Intent, bool, error) {
	intent, err := c.repo.GetIntent(id)
	return intent, false, err
}

type releaseSearch struct {
	calls    int
	trigger  fulfillment.SearchTrigger
	err      error
	onSearch func()
}

func (s *releaseSearch) Search(_ context.Context, _ int64, trigger fulfillment.SearchTrigger, _ fulfillment.Actor, _ string) (*fulfillment.SearchResult, error) {
	s.calls++
	s.trigger = trigger
	if s.onSearch != nil {
		s.onSearch()
	}
	return &fulfillment.SearchResult{}, s.err
}

const torrentRaw = `[{"name":"Movie.2026.1080p.BluRay.x264-GRP","sizeBytes":4000000000,"seeds":42,"leeches":7,"publishedAt":"2026-01-01T00:00:00Z"}]`

func seedReservoir(t *testing.T, repo *fulfillment.Repository, intentID int64, hash, title string, accepted bool, reject string) *fulfillment.CandidateReservoirEntry {
	t.Helper()
	e := &fulfillment.CandidateReservoirEntry{
		IntentID: intentID, InfoHash: hash, Title: title, Indexers: []string{"TestIdx"},
		Sources: []fulfillment.SourceReference{{ConfigurationID: 7, Name: "TestIdx"}},
		Parsed:  []byte(`{"release":{"Resolution":"1080p","Source":"BluRay","Group":"GRP","Revision":2,"IsRepack":true}}`), Raw: torrentRaw,
		Accepted: accepted, RejectReason: reject, FirstSeenAt: time.Now().UTC(), LastSeenAt: time.Now().UTC(),
	}
	if err := repo.UpsertReservoirEntry(e); err != nil {
		t.Fatal(err)
	}
	return e
}

func releaseRequest(router http.Handler, method, url, body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, httptest.NewRequest(method, url, strings.NewReader(body)))
	return rr
}

type releaseEnv struct {
	api     *Handler
	router  http.Handler
	movie   *movies.Movie
	repo    *fulfillment.Repository
	control *releaseControl
	search  *releaseSearch
	svc     *movies.Service
}

func newReleaseEnv(t *testing.T) releaseEnv {
	t.Helper()
	api, svc, db, repo := setupLinkedMovieAPI(t, emptyQueueDownloader{})
	t.Cleanup(func() { db.Close() })
	movie := &movies.Movie{TmdbID: 5001, Title: "Release Movie", Year: 2026, Monitored: true, QualityProfileID: 1, RootFolderPath: "/media/movies"}
	if err := svc.Add(movie, false); err != nil {
		t.Fatal(err)
	}
	ctl, search := &releaseControl{repo: repo}, &releaseSearch{}
	api.SetServices(arrcommon.Services{Fulfillment: repo, Control: ctl, Search: search})
	return releaseEnv{api: api, router: setupPublicRouter(api), movie: movie, repo: repo, control: ctl, search: search, svc: svc}
}

func TestRadarrReleaseListProjectsReservoir(t *testing.T) {
	env := newReleaseEnv(t)
	ok := seedReservoir(t, env.repo, env.movie.FulfillmentIntentID, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "Movie.2026.1080p.BluRay.x264-GRP", true, "")
	bad := seedReservoir(t, env.repo, env.movie.FulfillmentIntentID, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "Movie.2026.CAM", false, "size_too_small,low_seeders")

	rr := releaseRequest(env.router, http.MethodGet, "/release?movieId="+itoa(env.movie.ID), "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rr.Code, rr.Body)
	}
	var got []map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil || len(got) != 2 {
		t.Fatalf("releases = %v (%v)", got, err)
	}
	if env.search.calls != 1 || env.search.trigger != fulfillment.TriggerManual {
		t.Fatalf("search calls=%d trigger=%q, want one manual search", env.search.calls, env.search.trigger)
	}
	first := got[0]
	if first["guid"] != arrcommon.ReleaseGUID(env.movie.FulfillmentIntentID, ok.ID) || first["approved"] != true || first["downloadAllowed"] != true ||
		first["protocol"] != "torrent" || first["seeders"] != float64(42) || first["leechers"] != float64(7) || first["size"] != float64(4_000_000_000) ||
		first["indexer"] != "TestIdx" || first["indexerId"] != float64(7) || first["movieId"] != float64(env.movie.ID) || first["temporarilyRejected"] != false {
		t.Fatalf("first release = %v", first)
	}
	q := first["quality"].(map[string]any)
	if q["quality"].(map[string]any)["name"] != "Bluray-1080p" || q["quality"].(map[string]any)["id"] != float64(7) ||
		q["revision"].(map[string]any)["version"] != float64(2) || q["revision"].(map[string]any)["isRepack"] != true {
		t.Fatalf("quality = %v", q)
	}
	if first["publishDate"] != "2026-01-01T00:00:00Z" {
		t.Fatalf("publishDate = %v", first["publishDate"])
	}
	second := got[1]
	rej := second["rejections"].([]any)
	if second["guid"] != arrcommon.ReleaseGUID(env.movie.FulfillmentIntentID, bad.ID) || second["rejected"] != true || second["downloadAllowed"] != false || len(rej) != 2 || rej[0] != "size_too_small" {
		t.Fatalf("rejected release = %v", second)
	}
}

func TestRadarrReleaseListSurvivesSearchFailureAndNilSearch(t *testing.T) {
	env := newReleaseEnv(t)
	seedReservoir(t, env.repo, env.movie.FulfillmentIntentID, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "Movie", true, "")
	env.search.err = context.DeadlineExceeded
	var got []any
	rr := releaseRequest(env.router, http.MethodGet, "/release?movieId="+itoa(env.movie.ID), "")
	if err := json.Unmarshal(rr.Body.Bytes(), &got); rr.Code != 200 || err != nil || len(got) != 1 {
		t.Fatalf("failed search: %d %s", rr.Code, rr.Body)
	}

	env.api.SetServices(arrcommon.Services{Fulfillment: env.repo})
	rr = releaseRequest(env.router, http.MethodGet, "/release?movieId="+itoa(env.movie.ID), "")
	if err := json.Unmarshal(rr.Body.Bytes(), &got); rr.Code != 200 || err != nil || len(got) != 1 {
		t.Fatalf("nil search: %d %s", rr.Code, rr.Body)
	}
}

func TestRadarrReleaseListEmptyCases(t *testing.T) {
	env := newReleaseEnv(t)
	env.api.SetServices(arrcommon.Services{})
	if rr := releaseRequest(env.router, http.MethodGet, "/release?movieId="+itoa(env.movie.ID), ""); rr.Code != 200 || strings.TrimSpace(rr.Body.String()) != "[]" {
		t.Fatalf("nil services: %d %s", rr.Code, rr.Body)
	}
	if rr := releaseRequest(env.router, http.MethodGet, "/release?movieId=9999", ""); rr.Code != 404 {
		t.Fatalf("unknown movie = %d", rr.Code)
	}
	if rr := releaseRequest(env.router, http.MethodGet, "/release", ""); rr.Code != 400 {
		t.Fatalf("missing movieId = %d", rr.Code)
	}

	// A movie without a fulfillment intent has nothing to search.
	api, svc, db := setupPublicTestAPI(t)
	defer db.Close()
	m := &movies.Movie{TmdbID: 5002, Title: "Unlinked", Year: 2026, Monitored: true, QualityProfileID: 1, RootFolderPath: "/media/movies"}
	if err := svc.Add(m, false); err != nil {
		t.Fatal(err)
	}
	rr := releaseRequest(setupPublicRouter(api), http.MethodGet, "/release?movieId="+itoa(m.ID), "")
	if rr.Code != 200 || strings.TrimSpace(rr.Body.String()) != "[]" {
		t.Fatalf("no intent: %d %s", rr.Code, rr.Body)
	}
}

func TestRadarrReleaseGrab(t *testing.T) {
	env := newReleaseEnv(t)
	intentID := env.movie.FulfillmentIntentID
	good := seedReservoir(t, env.repo, intentID, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "Movie.2026.1080p.BluRay.x264-GRP", true, "")
	bad := seedReservoir(t, env.repo, intentID, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "Movie.2026.CAM", false, "cam_source")
	intent, _ := env.repo.GetIntent(intentID)
	guid := arrcommon.ReleaseGUID(intentID, good.ID)

	for i := 0; i < 2; i++ {
		rr := releaseRequest(env.router, http.MethodPost, "/release", `{"guid":"`+guid+`","indexerId":7}`)
		if rr.Code != 200 {
			t.Fatalf("grab %d: %d %s", i, rr.Code, rr.Body)
		}
		var rel map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &rel)
		if rel["guid"] != guid || rel["movieId"] != float64(env.movie.ID) {
			t.Fatalf("grab response = %v", rel)
		}
	}
	if len(env.control.cmds) != 2 {
		t.Fatalf("commands = %d", len(env.control.cmds))
	}
	cmd := env.control.cmds[0]
	if cmd.Action != fulfillment.InterventionChooseCandidate || cmd.CandidateID != good.ID || cmd.IntentID != intentID ||
		cmd.Version != intent.PolicyVersion || cmd.IdempotencyKey != "radarr-grab:"+guid || env.control.cmds[1].IdempotencyKey != cmd.IdempotencyKey {
		t.Fatalf("command = %+v", cmd)
	}

	rr := releaseRequest(env.router, http.MethodPost, "/release", `{"guid":"`+arrcommon.ReleaseGUID(intentID, bad.ID)+`"}`)
	if rr.Code != 400 || !strings.Contains(rr.Body.String(), "cam_source") || len(env.control.cmds) != 2 {
		t.Fatalf("rejected grab: %d %s (commands %d)", rr.Code, rr.Body, len(env.control.cmds))
	}
	for body, want := range map[string]int{
		`{"guid":"nonsense"}`:  400,
		`{"guid":"arrgo:x:1"}`: 400,
		`{}`:                   400,
		`not json`:             400,
		`{"guid":"arrgo:` + itoa(int(intentID)) + `:99999"}`: 404,
		`{"guid":"arrgo:99999:1"}`:                           404,
	} {
		if rr := releaseRequest(env.router, http.MethodPost, "/release", body); rr.Code != want {
			t.Errorf("POST %s = %d, want %d", body, rr.Code, want)
		}
	}

	env.control.err = &fulfillment.CommandError{Kind: fulfillment.ErrKindConflict, Message: "intent version is stale"}
	if rr := releaseRequest(env.router, http.MethodPost, "/release", `{"guid":"`+guid+`"}`); rr.Code != 409 {
		t.Fatalf("conflict = %d", rr.Code)
	}
	env.control.err = fulfillment.ErrInterventionUnavailable
	if rr := releaseRequest(env.router, http.MethodPost, "/release", `{"guid":"`+guid+`"}`); rr.Code != 503 {
		t.Fatalf("unavailable = %d", rr.Code)
	}
	env.api.SetServices(arrcommon.Services{})
	if rr := releaseRequest(env.router, http.MethodPost, "/release", `{"guid":"`+guid+`"}`); rr.Code != 503 {
		t.Fatalf("nil services = %d", rr.Code)
	}
}

func TestRadarrMovieFiles(t *testing.T) {
	env := newReleaseEnv(t)
	seedRadarrCanonicalImport(t, env.svc, env.repo, env.movie, time.Now().UTC())
	other := &movies.Movie{TmdbID: 5003, Title: "No File", Year: 2026, Monitored: true, QualityProfileID: 1, RootFolderPath: "/media/movies"}
	if err := env.svc.Add(other, false); err != nil {
		t.Fatal(err)
	}

	var files []map[string]any
	rr := releaseRequest(env.router, http.MethodGet, "/moviefile?movieId="+itoa(env.movie.ID), "")
	if err := json.Unmarshal(rr.Body.Bytes(), &files); rr.Code != 200 || err != nil || len(files) != 1 {
		t.Fatalf("by movieId: %d %s", rr.Code, rr.Body)
	}
	f := files[0]
	if f["movieId"] != float64(env.movie.ID) || f["relativePath"] != "movie.mkv" || f["path"] != "/media/movies/Release Movie (2026)/movie.mkv" ||
		f["size"] != float64(100) || f["qualityCutoffNotMet"] != false || f["dateAdded"] == nil || len(f["languages"].([]any)) != 0 {
		t.Fatalf("file = %v", f)
	}
	id := itoa(int(f["id"].(float64)))

	var byIDs []map[string]any
	rr = releaseRequest(env.router, http.MethodGet, "/moviefile?movieFileIds="+id+"&movieFileIds=9999", "")
	if err := json.Unmarshal(rr.Body.Bytes(), &byIDs); rr.Code != 200 || err != nil || len(byIDs) != 1 {
		t.Fatalf("by ids: %d %s", rr.Code, rr.Body)
	}
	if rr := releaseRequest(env.router, http.MethodGet, "/moviefile/"+id, ""); rr.Code != 200 {
		t.Fatalf("get = %d", rr.Code)
	}
	if rr := releaseRequest(env.router, http.MethodGet, "/moviefile/9999", ""); rr.Code != 404 {
		t.Fatalf("unknown = %d", rr.Code)
	}
	rr = releaseRequest(env.router, http.MethodGet, "/moviefile?movieId="+itoa(other.ID), "")
	if rr.Code != 200 || strings.TrimSpace(rr.Body.String()) != "[]" {
		t.Fatalf("no file: %d %s", rr.Code, rr.Body)
	}
	if rr := releaseRequest(env.router, http.MethodGet, "/moviefile?movieId=abc", ""); rr.Code != 400 {
		t.Fatalf("bad id = %d", rr.Code)
	}
}

func TestRadarrMovieFileNilServices(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()
	router := setupPublicRouter(api)
	if rr := releaseRequest(router, http.MethodGet, "/moviefile/1", ""); rr.Code != 404 {
		t.Fatalf("nil fulfillment = %d", rr.Code)
	}
}
