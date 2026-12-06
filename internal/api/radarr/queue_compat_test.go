package radarr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

type listingDownloader struct {
	emptyQueueDownloader
	torrents []downloader.Torrent
	err      error
}

func (d *listingDownloader) List(context.Context, downloader.ListFilter) ([]downloader.Torrent, error) {
	return d.torrents, d.err
}

// fakeControl records the interventions the handler asks for.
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

type queueFixture struct {
	router   http.Handler
	api      *Handler
	attempts map[string]int64 // hash -> attempt id
	movies   map[string]int   // hash -> movie id
	dl       *listingDownloader
	control  *fakeControl
}

// newQueueFixture seeds one live attempt per hash, each on its own movie.
func newQueueFixture(t *testing.T, torrents ...downloader.Torrent) *queueFixture {
	t.Helper()
	dl := &listingDownloader{torrents: torrents}
	api, movieSvc, db, repo := setupLinkedMovieAPI(t, dl)
	t.Cleanup(func() { db.Close() })
	control := &fakeControl{version: 7}
	api.SetServices(arrcommon.Services{Control: control, Downloader: dl})
	f := &queueFixture{api: api, router: setupPublicRouter(api), attempts: map[string]int64{}, movies: map[string]int{}, dl: dl, control: control}
	for i, torrent := range torrents {
		movie := &movies.Movie{TmdbID: 100 + i, Title: "Movie " + strconv.Itoa(i), Year: 2020, Monitored: true, QualityProfileID: 1, RootFolderPath: "/media/movies"}
		if err := movieSvc.Add(movie, false); err != nil {
			t.Fatal(err)
		}
		attempt := &fulfillment.DownloadAttempt{IntentID: movie.FulfillmentIntentID, AttemptNumber: 1, State: fulfillment.AttemptActive, DownloaderHash: torrent.Hash, PolicyVersion: 1}
		if err := repo.CreateAttempt(attempt); err != nil {
			t.Fatal(err)
		}
		f.attempts[torrent.Hash], f.movies[torrent.Hash] = attempt.ID, movie.ID
	}
	return f
}

func (f *queueFixture) do(t *testing.T, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	rr := httptest.NewRecorder()
	f.router.ServeHTTP(rr, req)
	return rr
}

func downloadingTorrent(hash string) downloader.Torrent {
	return downloader.Torrent{Hash: hash, Name: "Release." + hash, State: downloader.StateDownloading, Progress: 0.5, Size: 1000, AmountLeft: 500, Speed: 100, ContentPath: "/dl/" + hash}
}

func TestQueueRecordIDsAreAttemptIDsAndStable(t *testing.T) {
	f := newQueueFixture(t, downloadingTorrent("aaa"), downloadingTorrent("bbb"))
	var ids [2][]int64
	for call := range ids {
		rr := f.do(t, http.MethodGet, "/queue", "")
		if rr.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
		}
		var page QueueResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if page.TotalRecords != 2 || len(page.Records) != 2 || page.PageSize != 2 {
			t.Fatalf("page=%+v, want every record unpaged", page)
		}
		for _, record := range page.Records {
			ids[call] = append(ids[call], record.ID)
			hash := record.DownloadID
			if record.ID != f.attempts[hash] || record.MovieID != f.movies[hash] {
				t.Fatalf("record %+v: id/movieId must be the attempt/movie id", record)
			}
			if record.Status != "downloading" || record.TrackedDownloadStatus != "ok" || record.TrackedDownloadState != "downloading" || record.Protocol != "torrent" {
				t.Fatalf("record states = %+v", record.QueueFields)
			}
			if record.Size != 1000 || record.SizeLeft != 500 || record.TimeLeft != "00:00:05" || record.EstimatedCompletionTime == "" || record.OutputPath != "/dl/"+hash || record.Title != "Release."+hash {
				t.Fatalf("record telemetry = %+v", record.QueueFields)
			}
		}
	}
	if ids[0][0] != ids[1][0] || ids[0][1] != ids[1][1] || ids[0][0] >= ids[0][1] {
		t.Fatalf("ids not stable and ascending: %v", ids)
	}
}

func TestQueueUsesDurableAttemptsNotRawTorrents(t *testing.T) {
	f := newQueueFixture(t, downloadingTorrent("aaa"))
	// A torrent no attempt owns never appears; an attempt whose torrent vanished is not queued.
	f.dl.torrents = []downloader.Torrent{downloadingTorrent("stranger")}
	var page QueueResponse
	if err := json.Unmarshal(f.do(t, http.MethodGet, "/queue", "").Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.TotalRecords != 0 || page.Records == nil {
		t.Fatalf("page=%+v, want an empty array", page)
	}
	f.dl.err = errors.New("down")
	if rr := f.do(t, http.MethodGet, "/queue", ""); rr.Code != http.StatusInternalServerError {
		t.Fatalf("outage status=%d, want 500", rr.Code)
	}
}

func TestQueueStatusMapsTorrentState(t *testing.T) {
	stalled := downloadingTorrent("bbb")
	stalled.State = downloader.StateStalled
	broken := downloadingTorrent("ccc")
	broken.State = downloader.StateError
	f := newQueueFixture(t, downloadingTorrent("aaa"), stalled, broken)
	var status arrcommon.QueueStatusResource
	if err := json.Unmarshal(f.do(t, http.MethodGet, "/queue/status", "").Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status != (arrcommon.QueueStatusResource{TotalCount: 3, Count: 3, Errors: true, Warnings: true}) {
		t.Fatalf("status=%+v", status)
	}
	var page QueueResponse
	_ = json.Unmarshal(f.do(t, http.MethodGet, "/queue", "").Body.Bytes(), &page)
	for _, record := range page.Records {
		switch record.DownloadID {
		case "bbb":
			if record.Status != "warning" || record.TrackedDownloadStatus != "warning" || len(record.StatusMessages) != 1 {
				t.Fatalf("stalled record=%+v", record.QueueFields)
			}
		case "ccc":
			if record.Status != "failed" || record.TrackedDownloadStatus != "error" || record.TrackedDownloadState != "failedPending" || record.ErrorMessage == "" {
				t.Fatalf("error record=%+v", record.QueueFields)
			}
		}
	}
}

func TestQueueStatusEmptyAndDetailsFilter(t *testing.T) {
	f := newQueueFixture(t, downloadingTorrent("aaa"), downloadingTorrent("bbb"))
	var details []QueueRecord
	rr := f.do(t, http.MethodGet, "/queue/details?movieId="+strconv.Itoa(f.movies["bbb"]), "")
	if err := json.Unmarshal(rr.Body.Bytes(), &details); err != nil || len(details) != 1 || details[0].DownloadID != "bbb" {
		t.Fatalf("details=%s err=%v", rr.Body, err)
	}
	rr = f.do(t, http.MethodGet, "/queue/details", "")
	if err := json.Unmarshal(rr.Body.Bytes(), &details); err != nil || len(details) != 2 {
		t.Fatalf("unfiltered details=%s", rr.Body)
	}
	if rr := f.do(t, http.MethodGet, "/queue/details?movieId=x", ""); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad movieId status=%d", rr.Code)
	}
	if rr := f.do(t, http.MethodGet, "/queue/details?movieId=99999", ""); strings.TrimSpace(rr.Body.String()) != "[]" {
		t.Fatalf("no match body=%q, want []", rr.Body)
	}
	f.dl.torrents = nil
	var status arrcommon.QueueStatusResource
	_ = json.Unmarshal(f.do(t, http.MethodGet, "/queue/status", "").Body.Bytes(), &status)
	if status != (arrcommon.QueueStatusResource{}) {
		t.Fatalf("empty status=%+v", status)
	}
}

func TestQueueDeleteMapsFlagsToInterventions(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		action      fulfillment.InterventionAction
		attemptID   bool
	}{
		{"default keeps the title wanted", "", fulfillment.InterventionRetry, false},
		{"skipRedownload cancels", "?skipRedownload=true", fulfillment.InterventionCancelIntent, false},
		{"blocklist replaces", "?blocklist=true&removeFromClient=false", fulfillment.InterventionBlocklist, true},
		{"skipRedownload wins over blocklist", "?blocklist=true&skipRedownload=true", fulfillment.InterventionCancelIntent, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newQueueFixture(t, downloadingTorrent("aaa"))
			id := f.attempts["aaa"]
			rr := f.do(t, http.MethodDelete, "/queue/"+strconv.FormatInt(id, 10)+tc.query, "")
			if rr.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
			}
			if len(f.control.cmds) != 1 {
				t.Fatalf("commands=%+v", f.control.cmds)
			}
			cmd := f.control.cmds[0]
			if cmd.Action != tc.action || cmd.Version != 7 || cmd.IdempotencyKey == "" || cmd.IntentID == 0 || (cmd.AttemptID == id) != tc.attemptID {
				t.Fatalf("command=%+v", cmd)
			}
			// Repeating the same DELETE sends the same key, which the intervention service replays.
			f.do(t, http.MethodDelete, "/queue/"+strconv.FormatInt(id, 10)+tc.query, "")
			if f.control.cmds[1].IdempotencyKey != cmd.IdempotencyKey {
				t.Fatalf("keys differ: %q vs %q", cmd.IdempotencyKey, f.control.cmds[1].IdempotencyKey)
			}
		})
	}
}

func TestQueueDeleteKeyDependsOnFlags(t *testing.T) {
	f := newQueueFixture(t, downloadingTorrent("aaa"))
	target := "/queue/" + strconv.FormatInt(f.attempts["aaa"], 10)
	f.do(t, http.MethodDelete, target, "")
	f.do(t, http.MethodDelete, target+"?skipRedownload=true", "")
	if f.control.cmds[0].IdempotencyKey == f.control.cmds[1].IdempotencyKey {
		t.Fatal("different flags must not share an idempotency key")
	}
}

func TestQueueDeleteStillWorksAfterAttemptLeftTheQueue(t *testing.T) {
	f := newQueueFixture(t, downloadingTorrent("aaa"))
	f.dl.torrents = nil
	if rr := f.do(t, http.MethodDelete, "/queue/"+strconv.FormatInt(f.attempts["aaa"], 10), ""); rr.Code != http.StatusOK {
		t.Fatalf("status=%d, want a replayable 200", rr.Code)
	}
}

func TestQueueDeleteRejections(t *testing.T) {
	f := newQueueFixture(t, downloadingTorrent("aaa"))
	for _, tc := range []struct {
		name, method, target, body string
		want                       int
	}{
		{"unknown id", http.MethodDelete, "/queue/99999", "", http.StatusNotFound},
		{"bad id", http.MethodDelete, "/queue/abc", "", http.StatusBadRequest},
		{"zero id", http.MethodDelete, "/queue/0", "", http.StatusBadRequest},
		{"bulk unknown id", http.MethodDelete, "/queue/bulk", `{"ids":[` + strconv.FormatInt(f.attempts["aaa"], 10) + `,99999]}`, http.StatusNotFound},
		{"bulk without ids", http.MethodDelete, "/queue/bulk", `{"ids":[]}`, http.StatusBadRequest},
		{"bulk malformed", http.MethodDelete, "/queue/bulk", `{`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rr := f.do(t, tc.method, tc.target, tc.body); rr.Code != tc.want {
				t.Fatalf("status=%d, want %d (%s)", rr.Code, tc.want, rr.Body)
			}
		})
	}
	if len(f.control.cmds) != 0 {
		t.Fatalf("rejected requests must not run interventions: %+v", f.control.cmds)
	}
}

func TestQueueDeleteBulkRunsEveryIntervention(t *testing.T) {
	f := newQueueFixture(t, downloadingTorrent("aaa"), downloadingTorrent("bbb"))
	body := `{"ids":[` + strconv.FormatInt(f.attempts["aaa"], 10) + `,` + strconv.FormatInt(f.attempts["bbb"], 10) + `],"skipRedownload":true}`
	if rr := f.do(t, http.MethodDelete, "/queue/bulk", body); rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
	}
	if len(f.control.cmds) != 2 || f.control.cmds[0].Action != fulfillment.InterventionCancelIntent || f.control.cmds[1].Action != fulfillment.InterventionCancelIntent {
		t.Fatalf("commands=%+v", f.control.cmds)
	}
}

func TestQueueDeleteMapsInterventionErrors(t *testing.T) {
	f := newQueueFixture(t, downloadingTorrent("aaa"))
	target := "/queue/" + strconv.FormatInt(f.attempts["aaa"], 10)
	for _, tc := range []struct {
		err  error
		want int
	}{
		{&fulfillment.CommandError{Kind: fulfillment.ErrKindConflict, Message: "stale"}, http.StatusConflict},
		{&fulfillment.CommandError{Kind: fulfillment.ErrKindNotFound, Message: "gone"}, http.StatusNotFound},
		{fulfillment.ErrInterventionUnavailable, http.StatusServiceUnavailable},
	} {
		f.control.err = tc.err
		if rr := f.do(t, http.MethodDelete, target, ""); rr.Code != tc.want {
			t.Fatalf("err %v: status=%d, want %d", tc.err, rr.Code, tc.want)
		}
	}
}

func TestQueueDeleteWithoutControlIs503(t *testing.T) {
	f := newQueueFixture(t, downloadingTorrent("aaa"))
	f.api.SetServices(arrcommon.Services{Downloader: f.dl})
	if rr := f.do(t, http.MethodDelete, "/queue/"+strconv.FormatInt(f.attempts["aaa"], 10), ""); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d, want 503", rr.Code)
	}
}

func TestQueueWithoutServicesStillListsAttempts(t *testing.T) {
	f := newQueueFixture(t, downloadingTorrent("aaa"))
	f.api.SetServices(arrcommon.Services{})
	var page QueueResponse
	if err := json.Unmarshal(f.do(t, http.MethodGet, "/queue", "").Body.Bytes(), &page); err != nil || page.TotalRecords != 1 || page.Records[0].DownloadClient != "" {
		t.Fatalf("page=%+v err=%v", page, err)
	}
}
