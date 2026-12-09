package sonarr

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
	"github.com/theoneandonlyenx/arrgo/internal/tags"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

// fakeTrioTMDb serves a three-season show (tvdb 7777, tmdb 5000) with two aired episodes a season,
// plus an empty specials season.
func fakeTrioTMDb(t *testing.T) *tmdb.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/find/7777":
			_ = enc.Encode(tmdb.TVFindResult{TVResults: []tmdb.TVShowResult{{ID: 5000, Name: "Trio", FirstAirDate: "2020-01-01"}}})
		case "/tv/5000":
			_ = enc.Encode(tmdb.TVShowDetails{ID: 5000, Name: "Trio", FirstAirDate: "2020-01-01", Status: "Ended", Seasons: []tmdb.TVSeasonSummary{
				{SeasonNumber: 0}, {SeasonNumber: 1, EpisodeCount: 2}, {SeasonNumber: 2, EpisodeCount: 2}, {SeasonNumber: 3, EpisodeCount: 2},
			}})
		case "/tv/5000/external_ids":
			_ = enc.Encode(tmdb.TVExternalIDs{ID: 5000, TvdbID: 7777})
		case "/tv/5000/season/0":
			_ = enc.Encode(tmdb.TVSeasonDetails{SeasonNumber: 0})
		case "/tv/5000/season/1", "/tv/5000/season/2", "/tv/5000/season/3":
			season := int(r.URL.Path[len(r.URL.Path)-1] - '0')
			_ = enc.Encode(tmdb.TVSeasonDetails{SeasonNumber: season, Episodes: []tmdb.TVEpisode{
				{SeasonNumber: season, EpisodeNumber: 1, AirDate: "2020-01-01"}, {SeasonNumber: season, EpisodeNumber: 2, AirDate: "2020-01-08"},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	client := tmdb.NewClient("test-key")
	client.SetBaseURL(srv.URL)
	return client
}

type seerrTV struct {
	router *chi.Mux
	db     *database.DB
	svc    *shows.Service
	tags   *tags.Store
}

func newSeerrTV(t *testing.T) *seerrTV {
	t.Helper()
	db := newSeriesTestDB(t)
	t.Cleanup(func() { db.Close() })
	cfg := &config.Config{}
	cfg.Media.ShowsPath = "/data/shows"
	svc := shows.NewService(db, cfg, fakeTrioTMDb(t), nil, nil, nil, nil)
	frepo := fulfillment.NewRepository(db.DB)
	clock := fulfillment.RealClock{}
	if err := svc.ConfigureFulfillment(fulfillment.NewEngine(frepo, clock, nil), fulfillment.NewScheduler(frepo, clock), nil, clock); err != nil {
		t.Fatal(err)
	}
	h := New(svc, nil, cfg)
	store := tags.NewStore(db.DB)
	h.SetServices(arrcommon.Services{Tags: store})
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	return &seerrTV{router: r, db: db, svc: svc, tags: store}
}

func (s *seerrTV) do(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	rr := httptest.NewRecorder()
	s.router.ServeHTTP(rr, req)
	return rr
}

func (s *seerrTV) intentState(t *testing.T, key string) string {
	t.Helper()
	var state string
	if err := s.db.QueryRow(`SELECT state FROM fulfillment_intents WHERE media_type='episode' AND external_key=?`, key).Scan(&state); err != nil {
		return ""
	}
	return strings.TrimPrefix(state, "intent.")
}

func seasonFlags(t *testing.T, body []byte) map[int]bool {
	t.Helper()
	var list []SonarrSeries
	if err := json.Unmarshal(body, &list); err != nil || len(list) != 1 {
		t.Fatalf("decode series list: %v %s", err, body)
	}
	flags := map[int]bool{}
	for _, season := range list[0].Seasons {
		flags[season.SeasonNumber] = season.Monitored
	}
	return flags
}

// Replays Seerr's partial-season request (seasons 1 and 3 of a three-season show): lookup by
// tvdb id, POST /series without a monitor value, then the follow-up PUT /series and
// PUT /episode/monitor it sends when the show already exists.
func TestSeerrPartialSeasonRequest(t *testing.T) {
	s := newSeerrTV(t)
	tag, _ := s.tags.Create("requester")

	rr := s.do(t, "GET", "/series/lookup?term=tvdb:7777", nil)
	flags := seasonFlags(t, rr.Body.Bytes())
	if len(flags) != 4 || flags[1] || flags[2] || flags[3] {
		t.Fatalf("lookup seasons = %v, want seasons 0-3 all unmonitored", flags)
	}
	var lookedUp []map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &lookedUp)
	if lookedUp[0]["id"] != float64(0) {
		t.Fatalf("a show ArrGo does not hold must have id 0: %v", lookedUp[0]["id"])
	}
	if tg, ok := lookedUp[0]["tags"].([]any); !ok || len(tg) != 0 {
		t.Fatalf("tags = %#v, want an empty array", lookedUp[0]["tags"])
	}

	post := map[string]any{
		"tvdbId": 7777, "title": "Trio", "qualityProfileId": 1,
		"seasons": []map[string]any{
			{"seasonNumber": 0, "monitored": false}, {"seasonNumber": 1, "monitored": true},
			{"seasonNumber": 2, "monitored": false}, {"seasonNumber": 3, "monitored": true},
		},
		"tags": []int{tag.ID}, "seasonFolder": true, "monitored": true, "rootFolderPath": "/data/shows", "seriesType": "standard",
		"addOptions": map[string]any{"ignoreEpisodesWithFiles": true, "searchForMissingEpisodes": true},
	}
	rr = s.do(t, "POST", "/series", post)
	if rr.Code != http.StatusCreated {
		t.Fatalf("POST /series = %d %s", rr.Code, rr.Body.String())
	}
	var created SonarrSeries
	_ = json.Unmarshal(rr.Body.Bytes(), &created)
	if created.ID == 0 || !slices.Equal(created.Tags, []int{tag.ID}) {
		t.Fatalf("created = %+v", created)
	}

	for key, want := range map[string]string{"tmdb:5000:s1e1": "wanted", "tmdb:5000:s1e2": "wanted", "tmdb:5000:s3e1": "wanted", "tmdb:5000:s3e2": "wanted", "tmdb:5000:s2e1": "cancelled", "tmdb:5000:s2e2": "cancelled"} {
		if got := s.intentState(t, key); got != want {
			t.Errorf("intent %s = %q, want %q", key, got, want)
		}
	}
	episodes, _ := s.svc.Repo().Episodes(created.ID)
	for _, ep := range episodes {
		if want := ep.SeasonNumber == 1 || ep.SeasonNumber == 3; ep.Monitored != want {
			t.Errorf("episode s%de%d monitored = %t, want %t", ep.SeasonNumber, ep.EpisodeNumber, ep.Monitored, want)
		}
	}

	// Filters and the lookup of the now-existing show.
	var hit []SonarrSeries
	rr = s.do(t, "GET", "/series?tvdbId=7777", nil)
	if _ = json.Unmarshal(rr.Body.Bytes(), &hit); len(hit) != 1 || hit[0].ID != created.ID {
		t.Fatalf("GET /series?tvdbId=7777 = %d %s", rr.Code, rr.Body.String())
	}
	if rr := s.do(t, "GET", "/series?tvdbId=1", nil); rr.Body.String() != "[]\n" {
		t.Fatalf("filter miss = %q", rr.Body.String())
	}
	rr = s.do(t, "GET", "/series/lookup?term=tvdb:7777", nil)
	flags = seasonFlags(t, rr.Body.Bytes())
	if !flags[1] || flags[2] || !flags[3] {
		t.Fatalf("lookup of an existing show = %v, want its stored season flags", flags)
	}
	var existing []SonarrSeries
	_ = json.Unmarshal(rr.Body.Bytes(), &existing)
	if existing[0].ID != created.ID || !slices.Equal(existing[0].Tags, []int{tag.ID}) {
		t.Fatalf("existing lookup = %+v, want the stored id and tags", existing[0])
	}

	// Seerr then PUTs the looked-up series (id only in the body) with season 2 switched on.
	put := map[string]any{"id": created.ID, "monitored": true, "tags": []int{tag.ID}, "monitor": "seasons",
		"seasons": []map[string]any{{"seasonNumber": 1, "monitored": true}, {"seasonNumber": 2, "monitored": true}, {"seasonNumber": 3, "monitored": true}}}
	if rr := s.do(t, "PUT", "/series", put); rr.Code != http.StatusOK {
		t.Fatalf("PUT /series = %d %s", rr.Code, rr.Body.String())
	}
	if got := s.intentState(t, "tmdb:5000:s2e1"); got != "wanted" {
		t.Fatalf("season 2 intent after PUT = %q, want wanted", got)
	}

	// PUT /episode/monitor unmonitors then re-monitors one episode; unknown ids are ignored.
	episodes, _ = s.svc.Repo().Episodes(created.ID)
	var target int
	for _, ep := range episodes {
		if ep.SeasonNumber == 1 && ep.EpisodeNumber == 1 {
			target = ep.ID
		}
	}
	if rr := s.do(t, "PUT", "/episode/monitor", map[string]any{"episodeIds": []int{target, 99999}, "monitored": false}); rr.Code != http.StatusAccepted {
		t.Fatalf("unmonitor = %d %s", rr.Code, rr.Body.String())
	}
	if got := s.intentState(t, "tmdb:5000:s1e1"); got != "cancelled" {
		t.Fatalf("s1e1 intent after unmonitor = %q, want cancelled", got)
	}
	if got := s.intentState(t, "tmdb:5000:s1e2"); got != "wanted" {
		t.Fatalf("s1e2 intent = %q, want it untouched", got)
	}
	if rr := s.do(t, "PUT", "/episode/monitor", map[string]any{"episodeIds": []int{target}, "monitored": true}); rr.Code != http.StatusAccepted {
		t.Fatalf("monitor = %d", rr.Code)
	}
	if got := s.intentState(t, "tmdb:5000:s1e1"); got != "wanted" {
		t.Fatalf("s1e1 intent after re-monitor = %q, want wanted", got)
	}
	if rr := s.do(t, "PUT", "/episode/monitor", "not an object"); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad body = %d", rr.Code)
	}
}

func TestMonitoringModeFromSonarrSeasonList(t *testing.T) {
	partial := []SonarrSeason{{SeasonNumber: 1, Monitored: true}, {SeasonNumber: 2}}
	for _, tc := range []struct {
		monitor string
		seasons []SonarrSeason
		want    shows.MonitoringMode
	}{
		{"", partial, shows.MonitoringModeSeasons},
		{"", nil, shows.MonitoringModeAll},
		{"", []SonarrSeason{{SeasonNumber: 1}}, shows.MonitoringModeAll},
		{"all", partial, shows.MonitoringModeAll},
		{"none", nil, shows.MonitoringModeSeasons},
		{"firstSeason", partial, shows.MonitoringModeSeasons},
	} {
		if got := monitoringModeFromSonarr(tc.monitor, tc.seasons); got != tc.want {
			t.Errorf("monitor %q seasons %v = %q, want %q", tc.monitor, tc.seasons, got, tc.want)
		}
	}
}

func TestSonarrTagEndpoints(t *testing.T) {
	s := newSeerrTV(t)
	rr := s.do(t, "POST", "/tag", map[string]string{"label": "Requester"})
	var tag Tag
	_ = json.Unmarshal(rr.Body.Bytes(), &tag)
	if rr.Code != http.StatusCreated || tag.ID != 1 {
		t.Fatalf("create = %d %s", rr.Code, rr.Body.String())
	}
	if rr := s.do(t, "POST", "/tag", map[string]string{"label": "requester"}); !bytes.Contains(rr.Body.Bytes(), []byte(`"id":1`)) {
		t.Fatalf("create is not idempotent by label: %s", rr.Body.String())
	}
	if rr := s.do(t, "PUT", "/tag/1", map[string]any{"id": 1, "label": "renamed"}); rr.Code != 200 {
		t.Fatalf("rename = %d", rr.Code)
	}
	if rr := s.do(t, "PUT", "/tag/9", map[string]any{"label": "x"}); rr.Code != http.StatusNotFound {
		t.Fatalf("rename unknown = %d", rr.Code)
	}
	rr = s.do(t, "GET", "/tag/detail", nil)
	var details []map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &details); err != nil || len(details) != 1 {
		t.Fatalf("detail = %s", rr.Body.String())
	}
	if v, ok := details[0]["seriesIds"].([]any); !ok || len(v) != 0 {
		t.Fatalf("seriesIds = %#v, want an empty array", details[0]["seriesIds"])
	}
	if _, ok := details[0]["movieIds"]; ok {
		t.Fatal("sonarr detail must not carry movieIds")
	}
	if rr := s.do(t, "GET", "/tag/detail/1", nil); rr.Code != 200 {
		t.Fatalf("detail by id = %d", rr.Code)
	}
	if rr := s.do(t, "DELETE", "/tag/1", nil); rr.Code != 200 {
		t.Fatalf("delete = %d", rr.Code)
	}
	if rr := s.do(t, "GET", "/tag/1", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("get deleted = %d", rr.Code)
	}

	// Without a tag store: reads are empty, writes unavailable, and a tagged add is refused.
	h := New(s.svc, nil, &config.Config{})
	rec := httptest.NewRecorder()
	h.handleTags(rec, httptest.NewRequest("GET", "/tag", nil))
	if rec.Body.String() != "[]\n" {
		t.Fatalf("nil store list = %q", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.handleCreateTag(rec, httptest.NewRequest("POST", "/tag", bytes.NewBufferString(`{"label":"x"}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil store create = %d", rec.Code)
	}
}

// Seerr GETs a series and PUTs it back whole; an ArrGo-only mode echoed in
// "monitor" must survive that round trip.
func TestSeriesPutKeepsAnEchoedArrGoMonitoringMode(t *testing.T) {
	s := newSeerrTV(t)
	post := map[string]any{"tvdbId": 7777, "title": "Trio", "qualityProfileId": 1, "monitored": true, "rootFolderPath": "/data/shows", "seriesType": "standard",
		"seasons": []map[string]any{{"seasonNumber": 1, "monitored": true}}}
	rr := s.do(t, "POST", "/series", post)
	if rr.Code != http.StatusCreated {
		t.Fatalf("POST /series = %d %s", rr.Code, rr.Body.String())
	}
	var created SonarrSeries
	_ = json.Unmarshal(rr.Body.Bytes(), &created)
	detail, err := s.svc.Get(created.ID)
	if err != nil || detail == nil {
		t.Fatalf("get show: %v", err)
	}
	show := detail.Show
	show.MonitoringMode = shows.MonitoringModeNext
	if err := s.svc.Repo().Update(&show); err != nil {
		t.Fatal(err)
	}

	rr = s.do(t, "GET", fmt.Sprintf("/series/%d", created.ID), nil)
	var got map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &got)
	if rr := s.do(t, "PUT", "/series", got); rr.Code != http.StatusOK {
		t.Fatalf("PUT /series = %d %s", rr.Code, rr.Body.String())
	}
	after, err := s.svc.Get(created.ID)
	if err != nil || after.Show.MonitoringMode != shows.MonitoringModeNext {
		t.Fatalf("monitoring mode after the echo PUT = %q, %v; want next", after.Show.MonitoringMode, err)
	}
}
