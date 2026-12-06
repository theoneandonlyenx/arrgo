package sonarr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

type releaseControl struct {
	repo *fulfillment.Repository
	cmds []fulfillment.InterventionCommand
	seen map[string]bool
	err  error
}

func (c *releaseControl) Execute(_ context.Context, _ fulfillment.Actor, cmd fulfillment.InterventionCommand) (*fulfillment.InterventionResult, error) {
	c.cmds = append(c.cmds, cmd)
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
	intents []int64
	err     error
}

func (s *releaseSearch) Search(_ context.Context, id int64, _ fulfillment.SearchTrigger, _ fulfillment.Actor, _ string) (*fulfillment.SearchResult, error) {
	s.intents = append(s.intents, id)
	return &fulfillment.SearchResult{}, s.err
}

const torrentRaw = `[{"name":"Show.S01E01.1080p.WEB-DL","sizeBytes":1500000000,"seeds":11,"leeches":2}]`

func (e dashEnv) episodeIntent(t *testing.T, tmdb, season, episode int) *fulfillment.Intent {
	t.Helper()
	now := time.Now().UTC()
	in := &fulfillment.Intent{MediaType: fulfillment.MediaTypeEpisode, ExternalKey: "tmdb:" + strconv.Itoa(tmdb) + ":s" + strconv.Itoa(season) + "e" + strconv.Itoa(episode),
		Title: "ep", State: fulfillment.IntentWanted, PolicyVersion: 3, CreatedAt: now, UpdatedAt: now}
	if err := e.repo.CreateIntent(in); err != nil {
		t.Fatal(err)
	}
	return in
}

func (e dashEnv) candidate(t *testing.T, intentID int64, hash string, accepted bool, reject string) *fulfillment.CandidateReservoirEntry {
	t.Helper()
	c := &fulfillment.CandidateReservoirEntry{IntentID: intentID, InfoHash: hash, Title: "Show.S01E01.1080p.WEB-DL", Indexers: []string{"Idx"},
		Sources: []fulfillment.SourceReference{{ConfigurationID: 4, Name: "Idx"}}, Parsed: []byte(`{"release":{"Resolution":"1080p","Source":"WEB-DL"}}`),
		Raw: torrentRaw, Accepted: accepted, RejectReason: reject, FirstSeenAt: time.Now().UTC(), LastSeenAt: time.Now().UTC()}
	if err := e.repo.UpsertReservoirEntry(c); err != nil {
		t.Fatal(err)
	}
	return c
}

func (e dashEnv) do(method, url, body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	e.router.ServeHTTP(rr, httptest.NewRequest(method, url, strings.NewReader(body)))
	return rr
}

func TestSonarrReleaseEpisodeSearchAndGrab(t *testing.T) {
	env := newDashEnv(t)
	show := env.addShow(t, 100, "Alpha", true, "2020-01-01", "2020-01-08")
	eps, _ := env.svc.Repo().Episodes(show.ID)
	in := env.episodeIntent(t, 100, 1, 1)
	good := env.candidate(t, in.ID, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", true, "")
	bad := env.candidate(t, in.ID, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", false, "low_seeders")
	ctl, search := &releaseControl{repo: env.repo}, &releaseSearch{}
	env.h.SetServices(arrcommon.Services{Fulfillment: env.repo, Control: ctl, Search: search})

	var rels []map[string]any
	dashGet(t, env.router, "/release?episodeId="+strconv.Itoa(eps[0].ID), &rels)
	if len(rels) != 2 || len(search.intents) != 1 || search.intents[0] != in.ID {
		t.Fatalf("releases=%v searches=%v", rels, search.intents)
	}
	r := rels[0]
	if r["guid"] != arrcommon.ReleaseGUID(in.ID, good.ID) || r["seriesId"] != float64(show.ID) || r["seasonNumber"] != float64(1) ||
		r["episodeIds"].([]any)[0] != float64(eps[0].ID) || r["seeders"] != float64(11) || r["size"] != float64(1_500_000_000) || r["indexerId"] != float64(4) ||
		r["quality"].(map[string]any)["quality"].(map[string]any)["name"] != "WEBDL-1080p" || r["quality"].(map[string]any)["quality"].(map[string]any)["id"] != float64(3) {
		t.Fatalf("release = %v", r)
	}
	if _, has := r["movieId"]; has {
		t.Fatalf("sonarr release carries movieId: %v", r)
	}
	if rels[1]["guid"] != arrcommon.ReleaseGUID(in.ID, bad.ID) || rels[1]["rejected"] != true || rels[1]["rejections"].([]any)[0] != "low_seeders" {
		t.Fatalf("rejected = %v", rels[1])
	}

	guid := arrcommon.ReleaseGUID(in.ID, good.ID)
	for i := 0; i < 2; i++ {
		var rel map[string]any
		rr := env.do(http.MethodPost, "/release", `{"guid":"`+guid+`","indexerId":4}`)
		if rr.Code != 200 {
			t.Fatalf("grab %d = %d %s", i, rr.Code, rr.Body)
		}
		dashDecode(t, rr, &rel)
		if rel["guid"] != guid || rel["seriesId"] != float64(show.ID) || rel["episodeIds"].([]any)[0] != float64(eps[0].ID) {
			t.Fatalf("grab response = %v", rel)
		}
	}
	cmd := ctl.cmds[0]
	if len(ctl.cmds) != 2 || cmd.Action != fulfillment.InterventionChooseCandidate || cmd.CandidateID != good.ID || cmd.IntentID != in.ID ||
		cmd.Version != 3 || cmd.IdempotencyKey != "sonarr-grab:"+guid || ctl.cmds[1].IdempotencyKey != cmd.IdempotencyKey {
		t.Fatalf("commands = %+v", ctl.cmds)
	}

	if rr := env.do(http.MethodPost, "/release", `{"guid":"`+arrcommon.ReleaseGUID(in.ID, bad.ID)+`"}`); rr.Code != 400 || !strings.Contains(rr.Body.String(), "low_seeders") {
		t.Fatalf("rejected = %d %s", rr.Code, rr.Body)
	}
	for body, want := range map[string]int{`{"guid":"junk"}`: 400, `{}`: 400, `{"guid":"arrgo:` + strconv.FormatInt(in.ID, 10) + `:9999"}`: 404} {
		if rr := env.do(http.MethodPost, "/release", body); rr.Code != want {
			t.Errorf("POST %s = %d, want %d", body, rr.Code, want)
		}
	}
	ctl.err = &fulfillment.CommandError{Kind: fulfillment.ErrKindConflict, Message: "stale"}
	if rr := env.do(http.MethodPost, "/release", `{"guid":"`+guid+`"}`); rr.Code != 409 {
		t.Fatalf("conflict = %d", rr.Code)
	}
	env.h.SetServices(arrcommon.Services{})
	if rr := env.do(http.MethodPost, "/release", `{"guid":"`+guid+`"}`); rr.Code != 503 {
		t.Fatalf("nil services = %d", rr.Code)
	}
}

func TestSonarrReleaseEmptyCases(t *testing.T) {
	env := newDashEnv(t)
	show := env.addShow(t, 100, "Alpha", true, "2020-01-01")
	eps, _ := env.svc.Repo().Episodes(show.ID)
	search := &releaseSearch{err: context.DeadlineExceeded}
	env.h.SetServices(arrcommon.Services{Fulfillment: env.repo, Search: search})

	// No intent for the episode: nothing to search, and the search service is never called.
	var rels []any
	dashGet(t, env.router, "/release?episodeId="+strconv.Itoa(eps[0].ID), &rels)
	if rels == nil || len(rels) != 0 || len(search.intents) != 0 {
		t.Fatalf("no intent: %v searches %v", rels, search.intents)
	}
	if rr := env.do(http.MethodGet, "/release?episodeId=99999", ""); rr.Code != 404 {
		t.Fatalf("unknown episode = %d", rr.Code)
	}
	if rr := env.do(http.MethodGet, "/release", ""); rr.Code != 400 {
		t.Fatalf("no query = %d", rr.Code)
	}

	// A failed search still returns the held reservoir.
	in := env.episodeIntent(t, 100, 1, 1)
	env.candidate(t, in.ID, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", true, "")
	dashGet(t, env.router, "/release?episodeId="+strconv.Itoa(eps[0].ID), &rels)
	if len(rels) != 1 {
		t.Fatalf("after failed search: %v", rels)
	}

	env.h.SetServices(arrcommon.Services{})
	dashGet(t, env.router, "/release?episodeId="+strconv.Itoa(eps[0].ID), &rels)
	if rels == nil || len(rels) != 0 {
		t.Fatalf("nil services: %v", rels)
	}
}

func TestSonarrReleaseSeasonMergesByInfoHash(t *testing.T) {
	env := newDashEnv(t)
	show := env.addShow(t, 100, "Alpha", true, "2020-01-01", "2020-01-08")
	eps, _ := env.svc.Repo().Episodes(show.ID)
	in1, in2 := env.episodeIntent(t, 100, 1, 1), env.episodeIntent(t, 100, 1, 2)
	pack := "cccccccccccccccccccccccccccccccccccccccc"
	env.candidate(t, in1.ID, pack, true, "")
	env.candidate(t, in2.ID, pack, true, "")
	env.candidate(t, in2.ID, "dddddddddddddddddddddddddddddddddddddddd", true, "")
	search := &releaseSearch{}
	env.h.SetServices(arrcommon.Services{Fulfillment: env.repo, Search: search})

	var rels []map[string]any
	dashGet(t, env.router, "/release?seriesId="+strconv.Itoa(show.ID)+"&seasonNumber=1", &rels)
	if len(rels) != 2 || len(search.intents) != 0 {
		t.Fatalf("season = %v searches %v", rels, search.intents)
	}
	merged := rels[0]["episodeIds"].([]any)
	if rels[0]["infoHash"] != pack || len(merged) != 2 || merged[0] != float64(eps[0].ID) || merged[1] != float64(eps[1].ID) {
		t.Fatalf("pack = %v", rels[0])
	}

	// With no held candidates, the first episode is searched once.
	empty := newDashEnv(t)
	other := empty.addShow(t, 200, "Bravo", true, "2020-01-01", "2020-01-08")
	first := empty.episodeIntent(t, 200, 1, 1)
	empty.episodeIntent(t, 200, 1, 2)
	search = &releaseSearch{}
	empty.h.SetServices(arrcommon.Services{Fulfillment: empty.repo, Search: search})
	dashGet(t, empty.router, "/release?seriesId="+strconv.Itoa(other.ID)+"&seasonNumber=1", &rels)
	if len(rels) != 0 || len(search.intents) != 1 || search.intents[0] != first.ID {
		t.Fatalf("empty season: %v searches %v", rels, search.intents)
	}
}

func dashDecode(t *testing.T, rr *httptest.ResponseRecorder, out any) {
	t.Helper()
	if err := json.Unmarshal(rr.Body.Bytes(), out); err != nil {
		t.Fatal(err)
	}
}

func TestSonarrEpisodeListFiltersAndEmbedsFiles(t *testing.T) {
	env := newDashEnv(t)
	a := env.addShow(t, 100, "Alpha", true, "2020-01-01", "2020-01-08")
	b := env.addShow(t, 101, "Bravo", true, "2020-01-01")
	aEps, _ := env.svc.Repo().Episodes(a.ID)
	bEps, _ := env.svc.Repo().Episodes(b.ID)

	var list []map[string]any
	dashGet(t, env.router, "/episode?seriesId="+strconv.Itoa(a.ID), &list)
	if len(list) != 2 {
		t.Fatalf("seriesId filter = %d episodes, want 2", len(list))
	}
	for _, ep := range list {
		if ep["seriesId"] != float64(a.ID) || ep["episodeFileId"] != float64(0) || ep["hasFile"] != false {
			t.Fatalf("episode = %v", ep)
		}
	}
	dashGet(t, env.router, "/episode?seriesId=9999", &list)
	if list == nil || len(list) != 0 {
		t.Fatalf("unknown series = %v", list)
	}
	dashGet(t, env.router, "/episode?seriesId="+strconv.Itoa(a.ID)+"&seasonNumber=2", &list)
	if len(list) != 0 {
		t.Fatalf("seasonNumber filter = %v", list)
	}
	dashGet(t, env.router, "/episode?episodeIds="+strconv.Itoa(aEps[1].ID)+"&episodeIds="+strconv.Itoa(bEps[0].ID), &list)
	if len(list) != 2 {
		t.Fatalf("episodeIds = %v", list)
	}
	dashGet(t, env.router, "/episode", &list)
	if len(list) != 3 {
		t.Fatalf("all = %d, want 3", len(list))
	}
	if rr := env.do(http.MethodGet, "/episode?seriesId=x", ""); rr.Code != 400 {
		t.Fatalf("bad seriesId = %d", rr.Code)
	}

	// A season pack imported under the show intent covers both episodes with one file.
	now := time.Now().UTC()
	si := &fulfillment.Intent{MediaType: fulfillment.MediaTypeShow, ExternalKey: "tmdb:100", Title: "Alpha", State: fulfillment.IntentFulfilled, PolicyVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := env.repo.CreateIntent(si); err != nil {
		t.Fatal(err)
	}
	file := env.importedFile(t, si.ID, "/tv/Alpha (2020)/Season 01/Alpha.S01.1080p.BluRay.mkv", 900, []parser.EpisodeRef{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}})
	dashGet(t, env.router, "/episode?seriesId="+strconv.Itoa(a.ID)+"&includeEpisodeFile=true", &list)
	for _, ep := range list {
		f, _ := ep["episodeFile"].(map[string]any)
		if ep["episodeFileId"] != float64(file.ID) || ep["hasFile"] != true || f == nil || f["size"] != float64(900) {
			t.Fatalf("embedded file = %v", ep)
		}
	}
	dashGet(t, env.router, "/series/"+strconv.Itoa(a.ID)+"/episodes?includeEpisodeFile=true", &list)
	if len(list) != 2 || list[0]["episodeFile"] == nil {
		t.Fatalf("series/{id}/episodes = %v", list)
	}
}

func (e dashEnv) importedFile(t *testing.T, intentID int64, path string, size int64, eps []parser.EpisodeRef) *fulfillment.ImportedMediaFile {
	t.Helper()
	now := time.Now().UTC()
	attempt := &fulfillment.DownloadAttempt{IntentID: intentID, AttemptNumber: 1, State: fulfillment.AttemptImported, Reason: fulfillment.ReasonAttemptImportCompleted, PolicyVersion: 1}
	if err := e.repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	plan := &fulfillment.ImportPlan{IntentID: intentID, AttemptID: attempt.ID, SourcePath: "/dl" + path, DestinationPath: path, RequestedMode: fulfillment.ImportModeCopy, EffectiveMode: fulfillment.ImportModeCopy, SizeBytes: size, State: "committed", CreatedAt: now, UpdatedAt: now}
	if err := e.repo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	f := &fulfillment.ImportedMediaFile{IntentID: intentID, AttemptID: attempt.ID, ImportPlanID: plan.ID, SourcePath: plan.SourcePath, Path: path, SizeBytes: size, Mode: fulfillment.ImportModeCopy, ImportedAt: now, Episodes: eps}
	if err := e.repo.CreateImportedMediaFile(f); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestSonarrEpisodeFiles(t *testing.T) {
	env := newDashEnv(t)
	a := env.addShow(t, 100, "Alpha", true, "2020-01-01", "2020-01-08")
	b := env.addShow(t, 101, "Bravo", true, "2020-01-01")
	aEps, _ := env.svc.Repo().Episodes(a.ID)
	in := env.episodeIntent(t, 100, 1, 1)
	single := env.importedFile(t, in.ID, "/tv/Alpha (2020)/Season 01/Alpha.S01E01.720p.HDTV.mkv", 500, nil)

	var files []map[string]any
	dashGet(t, env.router, "/episodefile?seriesId="+strconv.Itoa(a.ID), &files)
	if len(files) != 1 {
		t.Fatalf("files = %v", files)
	}
	f := files[0]
	ids := f["episodeIds"].([]any)
	if f["id"] != float64(single.ID) || f["seriesId"] != float64(a.ID) || f["seasonNumber"] != float64(1) || f["relativePath"] != "Season 01/Alpha.S01E01.720p.HDTV.mkv" ||
		f["path"] != single.Path || f["size"] != float64(500) || f["dateAdded"] == nil || len(ids) != 1 || ids[0] != float64(aEps[0].ID) ||
		f["quality"].(map[string]any)["quality"].(map[string]any)["name"] != "HDTV-720p" || len(f["languages"].([]any)) != 0 {
		t.Fatalf("file = %v", f)
	}

	id := strconv.FormatInt(single.ID, 10)
	var one map[string]any
	dashGet(t, env.router, "/episodefile/"+id, &one)
	if one["id"] != f["id"] {
		t.Fatalf("get = %v", one)
	}
	dashGet(t, env.router, "/episodefile?episodeFileIds="+id+"&episodeFileIds=9999", &files)
	if len(files) != 1 {
		t.Fatalf("episodeFileIds = %v", files)
	}
	dashGet(t, env.router, "/episodefile?seriesId="+strconv.Itoa(b.ID), &files)
	if files == nil || len(files) != 0 {
		t.Fatalf("other series = %v", files)
	}
	dashGet(t, env.router, "/episodefile", &files)
	if files == nil || len(files) != 0 {
		t.Fatalf("no params = %v", files)
	}
	if rr := env.do(http.MethodGet, "/episodefile/9999", ""); rr.Code != 404 {
		t.Fatalf("unknown = %d", rr.Code)
	}
	if rr := env.do(http.MethodGet, "/episodefile/abc", ""); rr.Code != 400 {
		t.Fatalf("bad id = %d", rr.Code)
	}
	if rr := env.do(http.MethodDelete, "/episodefile/"+id, ""); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("delete = %d", rr.Code)
	}

	env.h.SetServices(arrcommon.Services{})
	dashGet(t, env.router, "/episodefile?seriesId="+strconv.Itoa(a.ID), &files)
	if files == nil || len(files) != 0 {
		t.Fatalf("nil services = %v", files)
	}
	if rr := env.do(http.MethodGet, "/episodefile/"+id, ""); rr.Code != 404 {
		t.Fatalf("nil services get = %d", rr.Code)
	}
}
