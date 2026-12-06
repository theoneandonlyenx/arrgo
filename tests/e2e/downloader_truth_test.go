// No false Seerr availability (hasFile), import notification or completed queue
// record when a torrent disappears or qBittorrent is down.

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/testkit"
)

// grabTestMovie requests a movie through the Seerr API and grabs it through the real search path,
// returning the movie ID and torrent hash.
func grabTestMovie(t *testing.T, app *testkit.App, seerr *MockSeerrClient) (int, string) {
	t.Helper()
	const hash = "0123456789012345678901234567890123456789"
	movieID := requestAndGrab(t, app, seerr, "The Matrix", 603, 1999, "magnet:?xt=urn:btih:"+hash+"&dn=The.Matrix.1999.1080p.BluRay.x264-GROUP")
	return movieID, hash
}

func fetchMovieByID(t *testing.T, seerr *MockSeerrClient, movieID int) map[string]interface{} {
	t.Helper()
	resp, body := seerr.doRequest("GET", fmt.Sprintf("/api/v3/movie/%d", movieID), nil)
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/v3/movie/%d returned %d", movieID, resp.StatusCode)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("failed to decode movie: %v", err)
	}
	return m
}

func fetchQueue(t *testing.T, seerr *MockSeerrClient) map[string]interface{} {
	t.Helper()
	resp, body := seerr.doRequest("GET", "/api/v3/queue", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/v3/queue returned %d", resp.StatusCode)
	}
	var q map[string]interface{}
	if err := json.Unmarshal(body, &q); err != nil {
		t.Fatalf("failed to decode queue: %v", err)
	}
	return q
}

func TestSeerr_NoFalseAvailabilityAfterTorrentDeleted(t *testing.T) {
	app, seerr, qbtClient := newFlowApp(t)
	movieID, hash := grabTestMovie(t, app, seerr)

	m := fetchMovieByID(t, seerr, movieID)
	if m["hasFile"] != false {
		t.Fatalf("hasFile must be false while downloading, got %v", m["hasFile"])
	}

	// Torrent disappears (manually deleted / never existed).
	if err := qbtClient.Remove(context.Background(), hash, downloader.RemoveOptions{DeleteFiles: true}); err != nil {
		t.Fatalf("failed to delete torrent: %v", err)
	}
	if err := app.MovieSvc.SyncQueue(); err != nil {
		t.Fatalf("SyncQueue failed: %v", err)
	}

	// The movie owns an attempt whose torrent vanished: download-missing, never available.
	internal, _ := app.MovieSvc.Get(movieID)
	if internal.Status != movies.StatusDownloadMissingMonitored {
		t.Errorf("internal status = %q, want %q", internal.Status, movies.StatusDownloadMissingMonitored)
	}

	m = fetchMovieByID(t, seerr, movieID)
	if m["hasFile"] != false {
		t.Fatalf("hasFile must stay false after the torrent is deleted, got %v", m["hasFile"])
	}

	q := fetchQueue(t, seerr)
	if q["totalRecords"].(float64) != 0 {
		t.Errorf("queue must be empty after deletion, got %v records", q["totalRecords"])
	}
}

func TestSeerr_DownloaderUnavailable_DegradedState(t *testing.T) {
	app, seerr, _ := newFlowApp(t)
	movieID, _ := grabTestMovie(t, app, seerr)

	app.QBit.Server.Close()

	if err := app.MovieSvc.SyncQueue(); err == nil {
		t.Fatal("SyncQueue must propagate the downloader read error during an outage")
	}

	// An in-flight attempt with an unreadable queue is Unknown, never Download Missing or Available.
	internal, _ := app.MovieSvc.Get(movieID)
	if internal.Status != movies.StatusUnknown {
		t.Errorf("internal status = %q, want %q", internal.Status, movies.StatusUnknown)
	}
	if internal.HasFile {
		t.Fatal("HasFile must stay false during an outage")
	}

	// The movie list stays available with truthful degraded state.
	m := fetchMovieByID(t, seerr, movieID)
	if m["hasFile"] != false {
		t.Fatalf("hasFile must be false during an outage, got %v", m["hasFile"])
	}

	// The queue endpoint is downloader truth and must surface the failure.
	resp, _ := seerr.doRequest("GET", "/api/v3/queue", nil)
	if resp.StatusCode != 500 {
		t.Errorf("GET /api/v3/queue during outage = %d, want 500", resp.StatusCode)
	}
}
