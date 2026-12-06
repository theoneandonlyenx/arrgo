package sonarr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
)

// fakeDownloader implements only what the queue reads; any other call panics on the nil client.
type fakeDownloader struct {
	downloader.Client
	torrents []downloader.Torrent
	err      error
}

func (d *fakeDownloader) Name() string { return "fake-client" }
func (d *fakeDownloader) List(context.Context, downloader.ListFilter) ([]downloader.Torrent, error) {
	return d.torrents, d.err
}

type fakeControl struct {
	version int
	cmds    []fulfillment.InterventionCommand
	err     error
}

func (c *fakeControl) Execute(_ context.Context, _ fulfillment.Actor, cmd fulfillment.InterventionCommand) (*fulfillment.InterventionResult, error) {
	c.cmds = append(c.cmds, cmd)
	return &fulfillment.InterventionResult{Applied: true}, c.err
}

func (c *fakeControl) Status(id int64) (*fulfillment.Intent, bool, error) {
	return &fulfillment.Intent{ID: id, PolicyVersion: c.version}, false, nil
}

type sonarrFixture struct {
	h        *Handler
	router   http.Handler
	dl       *fakeDownloader
	control  *fakeControl
	repo     *fulfillment.Repository
	svc      *shows.Service
	show     *shows.Show
	episodes map[int]shows.Episode // episode number -> episode
	attempts map[int]int64         // episode number -> attempt id
}

// newSonarrFixture seeds a two-season show with three episodes of season 1 and one of season 2.
func newSonarrFixture(t *testing.T) *sonarrFixture {
	t.Helper()
	db := newSeriesTestDB(t)
	t.Cleanup(func() { db.Close() })
	cfg := &config.Config{}
	cfg.Media.ShowsPath = "/data/shows"
	svc := shows.NewService(db, cfg, nil, nil, nil, nil, nil)
	show := &shows.Show{TmdbID: 1396, Title: "Breaking Bad", Year: 2008, QualityProfileID: 1, RootFolderPath: "/data/shows", MonitoringMode: shows.MonitoringModeAll, WatchOrder: shows.WatchOrderStandard, MetadataStatus: "legacy"}
	if err := svc.Repo().Create(show); err != nil {
		t.Fatal(err)
	}
	seasons := []shows.Season{{SeasonNumber: 1}, {SeasonNumber: 2}}
	var episodes []shows.Episode
	for _, key := range [][2]int{{1, 1}, {1, 2}, {1, 3}, {2, 1}} {
		episodes = append(episodes, shows.Episode{SeasonNumber: key[0], EpisodeNumber: key[1], Title: "Episode"})
	}
	if err := svc.Repo().ReplaceInventory(show.ID, seasons, episodes); err != nil {
		t.Fatal(err)
	}
	stored, err := svc.Repo().Episodes(show.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := &sonarrFixture{
		svc: svc, show: show, repo: fulfillment.NewRepository(db.DB), episodes: map[int]shows.Episode{}, attempts: map[int]int64{},
		dl: &fakeDownloader{}, control: &fakeControl{version: 7},
	}
	f.h = New(svc, nil, cfg)
	f.h.SetServices(arrcommon.Services{Control: f.control, Downloader: f.dl, Fulfillment: f.repo})
	router := chi.NewRouter()
	f.h.RegisterRoutes(router)
	f.router = router
	for _, ep := range stored {
		if ep.SeasonNumber == 1 {
			f.episodes[ep.EpisodeNumber] = ep
		}
	}
	return f
}

// download gives season 1's episode number a live attempt on hash, backed by a torrent.
func (f *sonarrFixture) download(t *testing.T, number int, hash string, torrent downloader.Torrent) {
	t.Helper()
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeEpisode, ExternalKey: "tmdb:1396:s1e" + strconv.Itoa(number), Title: "Breaking Bad", State: fulfillment.IntentAttempting, Reason: fulfillment.ReasonCandidateSelected, PolicyVersion: 3, QualityProfileID: 1}
	if err := f.repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, AttemptNumber: 1, State: fulfillment.AttemptActive, DownloaderHash: hash, PolicyVersion: 1}
	if err := f.repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	f.attempts[number] = attempt.ID
	torrent.Hash = hash
	f.dl.torrents = append(f.dl.torrents, torrent)
}

func (f *sonarrFixture) do(method, target, body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	f.router.ServeHTTP(rr, httptest.NewRequest(method, target, strings.NewReader(body)))
	return rr
}

func liveTorrent() downloader.Torrent {
	return downloader.Torrent{Name: "Breaking.Bad.S01E01", State: downloader.StateDownloading, Progress: 0.25, Size: 400, AmountLeft: 300, Speed: 100, ContentPath: "/dl/bb"}
}

func TestQueueRecordsAreEpisodeAttemptsWithStableIDs(t *testing.T) {
	f := newSonarrFixture(t)
	f.download(t, 1, "aaa", liveTorrent())
	f.download(t, 2, "bbb", liveTorrent())
	var first []int64
	for call := 0; call < 2; call++ {
		rr := f.do(http.MethodGet, "/queue?includeSeries=true&includeEpisode=true", "")
		var page arrcommon.Page[QueueRecord]
		if err := json.Unmarshal(rr.Body.Bytes(), &page); err != nil || rr.Code != http.StatusOK {
			t.Fatalf("status=%d err=%v body=%s", rr.Code, err, rr.Body)
		}
		if page.TotalRecords != 2 || len(page.Records) != 2 || page.Records[0].ID >= page.Records[1].ID {
			t.Fatalf("page=%+v", page)
		}
		var ids []int64
		for i, record := range page.Records {
			number := i + 1
			ids = append(ids, record.ID)
			if record.ID != f.attempts[number] || record.SeriesID != f.show.ID || record.EpisodeID != f.episodes[number].ID || record.SeasonNumber != 1 {
				t.Fatalf("record %d = %+v", number, record)
			}
			if record.Series == nil || record.Series.Title != "Breaking Bad" || record.Episode == nil || record.Episode.EpisodeNumber != number {
				t.Fatalf("embeds missing: %+v", record)
			}
			if record.Status != "downloading" || record.Protocol != "torrent" || record.DownloadClient != "fake-client" || record.Size != 400 || record.SizeLeft != 300 || record.TimeLeft != "00:00:03" || record.OutputPath != "/dl/bb" {
				t.Fatalf("record fields = %+v", record.QueueFields)
			}
		}
		if call == 0 {
			first = ids
		} else if ids[0] != first[0] || ids[1] != first[1] {
			t.Fatalf("ids changed between calls: %v vs %v", first, ids)
		}
	}
	// Without include flags the embeds are omitted.
	if body := f.do(http.MethodGet, "/queue", "").Body.String(); strings.Contains(body, `"series"`) || strings.Contains(body, `"episode":`) {
		t.Fatalf("embeds must be opt-in: %s", body)
	}
}

func TestQueueOmitsVanishedTorrentsAndFailsOnOutage(t *testing.T) {
	f := newSonarrFixture(t)
	f.download(t, 1, "aaa", liveTorrent())
	f.dl.torrents = nil
	var page arrcommon.Page[QueueRecord]
	_ = json.Unmarshal(f.do(http.MethodGet, "/queue", "").Body.Bytes(), &page)
	if page.TotalRecords != 0 || page.Records == nil {
		t.Fatalf("page=%+v, want empty array", page)
	}
	f.dl.err = errors.New("down")
	if rr := f.do(http.MethodGet, "/queue", ""); rr.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d, want 500", rr.Code)
	}
}

func TestQueueFallsBackToObservationWithoutDownloader(t *testing.T) {
	f := newSonarrFixture(t)
	f.download(t, 1, "aaa", liveTorrent())
	observed := liveTorrent()
	observed.Hash = "aaa"
	if err := f.repo.UpsertAttemptObservation(&fulfillment.AttemptObservation{AttemptID: f.attempts[1], Status: "present", Torrent: observed, ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	f.h.SetServices(arrcommon.Services{Fulfillment: f.repo})
	var page arrcommon.Page[QueueRecord]
	_ = json.Unmarshal(f.do(http.MethodGet, "/queue", "").Body.Bytes(), &page)
	if page.TotalRecords != 1 || page.Records[0].SizeLeft != 300 {
		t.Fatalf("page=%+v", page)
	}
}

func TestQueueSkipsFulfilledEpisodes(t *testing.T) {
	f := newSonarrFixture(t)
	f.download(t, 1, "aaa", liveTorrent())
	intent, err := f.repo.GetIntent(1)
	if err != nil {
		t.Fatal(err)
	}
	intent.State = fulfillment.IntentFulfilled
	if err := f.repo.UpdateIntent(intent); err != nil {
		t.Fatal(err)
	}
	var page arrcommon.Page[QueueRecord]
	_ = json.Unmarshal(f.do(http.MethodGet, "/queue", "").Body.Bytes(), &page)
	if page.TotalRecords != 0 {
		t.Fatalf("page=%+v, want the imported episode omitted", page)
	}
}

func TestQueueUnavailableWithoutShowService(t *testing.T) {
	h := &Handler{}
	for _, handler := range []http.HandlerFunc{h.handleQueue, h.handleQueueStatus, h.handleQueueDetails} {
		rr := httptest.NewRecorder()
		handler(rr, httptest.NewRequest(http.MethodGet, "/queue", nil))
		if rr.Code != http.StatusServiceUnavailable {
			t.Fatalf("status=%d, want 503", rr.Code)
		}
	}
	rr := httptest.NewRecorder()
	h.handleDeleteQueue(rr, httptest.NewRequest(http.MethodDelete, "/queue/1", nil))
	if rr.Code == http.StatusOK {
		t.Fatal("delete without a shows service must not succeed")
	}
}

func TestQueueStatusAndDetails(t *testing.T) {
	f := newSonarrFixture(t)
	f.download(t, 1, "aaa", liveTorrent())
	stalled := liveTorrent()
	stalled.State = downloader.StateStalled
	f.download(t, 2, "bbb", stalled)
	var status arrcommon.QueueStatusResource
	_ = json.Unmarshal(f.do(http.MethodGet, "/queue/status", "").Body.Bytes(), &status)
	if status != (arrcommon.QueueStatusResource{TotalCount: 2, Count: 2, Warnings: true}) {
		t.Fatalf("status=%+v", status)
	}
	one := strconv.Itoa(f.episodes[1].ID)
	two := strconv.Itoa(f.episodes[2].ID)
	for _, tc := range []struct {
		query string
		want  int
		code  int
	}{
		{"", 2, 200},
		{"?seriesId=" + strconv.Itoa(f.show.ID), 2, 200},
		{"?seriesId=999", 0, 200},
		{"?episodeIds=" + two, 1, 200},
		{"?episodeIds=" + one + "&episodeIds=" + two, 2, 200},
		{"?episodeIds=" + one + "," + two, 2, 200},
		{"?seriesId=x", 0, 400},
		{"?episodeIds=x", 0, 400},
	} {
		rr := f.do(http.MethodGet, "/queue/details"+tc.query, "")
		var records []QueueRecord
		if rr.Code != tc.code || (tc.code == 200 && (json.Unmarshal(rr.Body.Bytes(), &records) != nil || len(records) != tc.want)) {
			t.Fatalf("details%s status=%d body=%s, want %d records", tc.query, rr.Code, rr.Body, tc.want)
		}
	}
}

func TestQueueDeleteMapsFlagsToInterventions(t *testing.T) {
	for _, tc := range []struct {
		query     string
		action    fulfillment.InterventionAction
		attemptID bool
	}{
		{"", fulfillment.InterventionRetry, false},
		{"?skipRedownload=true", fulfillment.InterventionCancelIntent, false},
		{"?blocklist=true", fulfillment.InterventionBlocklist, true},
	} {
		f := newSonarrFixture(t)
		f.download(t, 1, "aaa", liveTorrent())
		target := "/queue/" + strconv.FormatInt(f.attempts[1], 10) + tc.query
		if rr := f.do(http.MethodDelete, target, ""); rr.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", tc.query, rr.Code, rr.Body)
		}
		f.do(http.MethodDelete, target, "")
		if len(f.control.cmds) != 2 {
			t.Fatalf("commands=%+v", f.control.cmds)
		}
		cmd := f.control.cmds[0]
		if cmd.Action != tc.action || cmd.Version != 7 || cmd.IntentID != 1 || (cmd.AttemptID == f.attempts[1]) != tc.attemptID || cmd.IdempotencyKey != f.control.cmds[1].IdempotencyKey {
			t.Fatalf("%s command=%+v", tc.query, cmd)
		}
	}
}

func TestQueueDeleteRejectionsAndBulk(t *testing.T) {
	f := newSonarrFixture(t)
	f.download(t, 1, "aaa", liveTorrent())
	f.download(t, 2, "bbb", liveTorrent())
	id1, id2 := strconv.FormatInt(f.attempts[1], 10), strconv.FormatInt(f.attempts[2], 10)
	for _, tc := range []struct {
		target, body string
		want         int
	}{
		{"/queue/99999", "", http.StatusNotFound},
		{"/queue/abc", "", http.StatusBadRequest},
		{"/queue/bulk", `{"ids":[` + id1 + `,99999]}`, http.StatusNotFound},
		{"/queue/bulk", `{"ids":[]}`, http.StatusBadRequest},
	} {
		if rr := f.do(http.MethodDelete, tc.target, tc.body); rr.Code != tc.want {
			t.Fatalf("%s status=%d, want %d", tc.target, rr.Code, tc.want)
		}
	}
	if len(f.control.cmds) != 0 {
		t.Fatalf("rejections ran interventions: %+v", f.control.cmds)
	}
	if rr := f.do(http.MethodDelete, "/queue/bulk", `{"ids":[`+id1+`,`+id2+`],"skipRedownload":true}`); rr.Code != http.StatusOK || len(f.control.cmds) != 2 || f.control.cmds[1].Action != fulfillment.InterventionCancelIntent {
		t.Fatalf("bulk status=%d commands=%+v", rr.Code, f.control.cmds)
	}
	f.control.err = &fulfillment.CommandError{Kind: fulfillment.ErrKindConflict, Message: "stale"}
	if rr := f.do(http.MethodDelete, "/queue/"+id1, ""); rr.Code != http.StatusConflict {
		t.Fatalf("conflict status=%d", rr.Code)
	}
	f.h.SetServices(arrcommon.Services{Downloader: f.dl})
	if rr := f.do(http.MethodDelete, "/queue/"+id1, ""); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil control status=%d, want 503", rr.Code)
	}
}
