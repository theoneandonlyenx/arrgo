package e2e

import (
	"context"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/testkit"
)

// newFlowApp starts the real runtime (durable fulfillment, managed indexers) over a fake qBittorrent
// and returns it with a Seerr client and a downloader client pointed at the fake.
func newFlowApp(t *testing.T) (*testkit.App, *MockSeerrClient, downloader.Client) {
	t.Helper()
	app := testkit.NewApp(t, "test-api-key")
	qbtClient, err := downloader.NewQBittorrentClient(app.QBit.URL(), "test-api-key")
	if err != nil {
		t.Fatalf("Failed to create qBittorrent client: %v", err)
	}
	return app, NewMockSeerrClient(app.URL(), app.APIKey(t), t), qbtClient
}

// requestAndGrab requests a movie as Seerr does, then grabs magnet through the real search path
// and returns the movie ID.
func requestAndGrab(t *testing.T, app *testkit.App, seerr *MockSeerrClient, title string, tmdbID, year int, magnet string) int {
	t.Helper()
	profiles, err := seerr.GetQualityProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("failed to fetch quality profiles: %v", err)
	}
	folders, err := seerr.GetRootFolders()
	if err != nil || len(folders) == 0 {
		t.Fatalf("failed to fetch root folders: %v", err)
	}
	created, err := seerr.RequestMovie(title, tmdbID, year, int(profiles[0]["id"].(float64)), folders[0]["path"].(string), false)
	if err != nil {
		t.Fatalf("failed to request %s: %v", title, err)
	}
	movieID := int(created["id"].(float64))
	movie, err := app.MovieSvc.Get(movieID)
	if err != nil || movie == nil {
		t.Fatalf("failed to load movie %d: %v", movieID, err)
	}
	testkit.GrabViaSearch(t, app, movie, magnet)
	return movieID
}

func TestFullFlow_SeerrToQBittorrent(t *testing.T) {
	app, seerr, qbtClient := newFlowApp(t)

	t.Run("Seerr: Test Connection", func(t *testing.T) {
		success, msg := seerr.TestConnection()
		if !success {
			t.Fatalf("Connection test failed: %s", msg)
		}
	})

	t.Run("Seerr: Fetch Configuration", func(t *testing.T) {
		profiles, err := seerr.GetQualityProfiles()
		if err != nil {
			t.Fatalf("Failed to get quality profiles: %v", err)
		}
		if len(profiles) == 0 {
			t.Fatal("Expected at least one quality profile")
		}
		folders, err := seerr.GetRootFolders()
		if err != nil {
			t.Fatalf("Failed to get root folders: %v", err)
		}
		if len(folders) == 0 {
			t.Fatal("Expected at least one root folder")
		}
	})

	const hash = "0123456789012345678901234567890123456789"
	t.Run("Seerr: Request Movie And Grab", func(t *testing.T) {
		movieID := requestAndGrab(t, app, seerr, "The Matrix", 603, 1999,
			"magnet:?xt=urn:btih:"+hash+"&dn=The.Matrix.1999.1080p.BluRay.x264-GROUP")
		if movieID == 0 {
			t.Fatal("Expected movie ID to be set")
		}
		if len(app.QBit.Adds()) == 0 {
			t.Fatal("Expected torrent to be added to qBittorrent")
		}
	})

	t.Run("Verify Torrent in qBittorrent", func(t *testing.T) {
		torrents, err := qbtClient.List(context.Background(), downloader.ListFilter{})
		if err != nil {
			t.Fatalf("Failed to list torrents: %v", err)
		}
		if len(torrents) == 0 {
			t.Fatal("Expected at least one torrent in qBittorrent")
		}

		// The save path is left to qBittorrent's default.
		torrent := torrents[0]
		if torrent.State != downloader.StateDownloading {
			t.Errorf("Expected state 'downloading', got '%s'", torrent.State)
		}
	})

	t.Run("Simulate Download Progress", func(t *testing.T) {
		app.QBit.SetProgress(hash, 0.5, "downloading")
		status, err := qbtClient.Inspect(context.Background(), hash)
		if err != nil {
			t.Fatalf("Failed to get status: %v", err)
		}
		if status.Progress != 0.5 {
			t.Errorf("Expected progress 0.5, got %f", status.Progress)
		}

		app.QBit.SetComplete(hash)
		status, err = qbtClient.Inspect(context.Background(), hash)
		if err != nil {
			t.Fatalf("Failed to get status: %v", err)
		}
		if status.Progress != 1.0 || !status.IsComplete() {
			t.Errorf("Expected a complete torrent, got progress %f", status.Progress)
		}
	})

	t.Run("Verify Torrent Files", func(t *testing.T) {
		app.QBit.SetFiles(hash, []downloader.FileInfo{
			{Name: "The.Matrix.1999.1080p.BluRay.x264-GROUP/movie.mkv", Size: 2684354560},
			{Name: "The.Matrix.1999.1080p.BluRay.x264-GROUP/sample.mkv", Size: 52428800},
		})
		files, err := qbtClient.GetFiles(context.Background(), hash)
		if err != nil {
			t.Fatalf("Failed to get files: %v", err)
		}
		if len(files) != 2 {
			t.Errorf("Expected 2 files, got %d", len(files))
		}
	})

	t.Run("Seerr: Verify Movie in Library", func(t *testing.T) {
		movieList, err := seerr.GetMovies()
		if err != nil {
			t.Fatalf("Failed to get movies: %v", err)
		}
		if len(movieList) != 1 {
			t.Fatalf("Expected 1 movie, got %d", len(movieList))
		}
		if movieList[0]["title"] != "The Matrix" {
			t.Errorf("Expected 'The Matrix', got '%v'", movieList[0]["title"])
		}
	})

	t.Run("Delete Torrent from qBittorrent", func(t *testing.T) {
		if err := qbtClient.Remove(context.Background(), hash, downloader.RemoveOptions{DeleteFiles: true}); err != nil {
			t.Fatalf("Failed to delete torrent: %v", err)
		}
		if len(app.QBit.Deletes()) == 0 {
			t.Error("Expected torrent to be deleted")
		}
	})
}

func TestFullFlow_MultipleMovieDownloads(t *testing.T) {
	app, seerr, qbtClient := newFlowApp(t)

	testMovies := []struct {
		title  string
		tmdbID int
		year   int
		hash   string
	}{
		{"The Matrix", 603, 1999, "0123456789012345678901234567890123456789"},
		{"Inception", 27205, 2010, "abcdefabcdefabcdefabcdefabcdefabcdefabcd"},
	}

	for _, m := range testMovies {
		requestAndGrab(t, app, seerr, m.title, m.tmdbID, m.year, "magnet:?xt=urn:btih:"+m.hash+"&dn="+m.title)
	}

	t.Run("Verify Multiple Downloads", func(t *testing.T) {
		if got := len(app.QBit.Adds()); got < 2 {
			t.Errorf("Expected at least 2 torrents, got %d", got)
		}
	})

	t.Run("Complete All Downloads", func(t *testing.T) {
		for _, m := range testMovies {
			app.QBit.SetComplete(m.hash)
		}
		torrents, _ := qbtClient.List(context.Background(), downloader.ListFilter{})
		if len(torrents) < 2 {
			t.Fatalf("Expected 2 torrents, got %d", len(torrents))
		}
		for _, torrent := range torrents {
			if !torrent.IsComplete() {
				t.Errorf("Torrent %s should be complete", torrent.Name)
			}
		}
	})
}

func TestFullFlow_DownloadStatusMonitoring(t *testing.T) {
	app, seerr, qbtClient := newFlowApp(t)

	const hash = "0123456789012345678901234567890123456789"
	requestAndGrab(t, app, seerr, "The Matrix", 603, 1999, "magnet:?xt=urn:btih:"+hash+"&dn=The.Matrix.1999.1080p.BluRay.x264-GROUP")

	progressStages := []struct {
		progress float64
		state    string
	}{
		{0.0, "downloading"},
		{0.25, "downloading"},
		{0.5, "downloading"},
		{0.75, "downloading"},
		{1.0, "uploading"},
	}

	t.Run("Monitor Download Progress", func(t *testing.T) {
		for _, stage := range progressStages {
			app.QBit.SetProgress(hash, stage.progress, stage.state)

			status, err := qbtClient.Inspect(context.Background(), hash)
			if err != nil {
				t.Fatalf("Failed to get status: %v", err)
			}
			if status.Progress != stage.progress {
				t.Errorf("Expected progress %.2f, got %.2f", stage.progress, status.Progress)
			}
			if status.State != downloader.NormalizeTorrentState(stage.state) {
				t.Errorf("Expected state '%s', got '%s'", downloader.NormalizeTorrentState(stage.state), status.State)
			}
		}
	})
}

func TestFullFlow_qBittorrentConnectionFailure(t *testing.T) {
	qbtMock := NewMockQBittorrentServer("correct-api-key", t)
	defer qbtMock.Close()

	qbtClient, err := downloader.NewQBittorrentClient(qbtMock.URL(), "wrong-api-key")
	if err != nil {
		t.Fatalf("unexpected construction error: %v", err)
	}
	// Construction is lazy; bad credentials surface on the first operation
	// as a typed unauthorized error.
	err = qbtClient.Probe(context.Background())
	if err == nil {
		t.Error("Expected Probe to fail with wrong credentials")
	} else if downloader.KindOf(err) != downloader.ErrKindUnauthorized {
		t.Errorf("Expected unauthorized, got %v", err)
	}
}

func TestFullFlow_qBittorrentDirectOperations(t *testing.T) {
	qbtMock := NewMockQBittorrentServer("test-api-key", t)
	defer qbtMock.Close()

	qbtClient, err := downloader.NewQBittorrentClient(qbtMock.URL(), "test-api-key")
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	t.Run("Add Torrents", func(t *testing.T) {
		err = qbtClient.Add(context.Background(), "magnet:?xt=urn:btih:TestHash1&dn=Test.Movie.1", downloader.AddOptions{SavePath: "/media/movies", Category: "movies"})
		if err != nil {
			t.Fatalf("Failed to add torrent: %v", err)
		}
		err = qbtClient.Add(context.Background(), "magnet:?xt=urn:btih:TestHash2&dn=Test.Movie.2", downloader.AddOptions{SavePath: "/media/movies", Category: "movies"})
		if err != nil {
			t.Fatalf("Failed to add torrent: %v", err)
		}

		if qbtMock.AddedCount != 2 {
			t.Errorf("Expected 2 torrents, got %d", qbtMock.AddedCount)
		}
	})

	t.Run("List Torrents", func(t *testing.T) {
		torrents, err := qbtClient.List(context.Background(), downloader.ListFilter{})
		if err != nil {
			t.Fatalf("Failed to list torrents: %v", err)
		}

		if len(torrents) != 2 {
			t.Errorf("Expected 2 torrents, got %d", len(torrents))
		}

		for _, torrent := range torrents {
			t.Logf("  - %s [%s]", torrent.Name, torrent.State)
		}
	})

	t.Run("Delete Torrents", func(t *testing.T) {
		for hash := range qbtMock.Torrents {
			err := qbtClient.Remove(context.Background(), hash, downloader.RemoveOptions{DeleteFiles: true})
			if err != nil {
				t.Errorf("Failed to delete torrent %s: %v", hash, err)
			}
		}

		torrents, _ := qbtClient.List(context.Background(), downloader.ListFilter{})
		if len(torrents) != 0 {
			t.Errorf("Expected 0 torrents after delete, got %d", len(torrents))
		}
	})
}
