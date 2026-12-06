package admin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/shows"

	"github.com/go-chi/chi/v5"
)

type downloadsRow struct {
	MediaType string `json:"mediaType"`
	Movie     *struct {
		ID int `json:"id"`
	} `json:"movie"`
	Show *struct {
		ID int `json:"id"`
	} `json:"show"`
	Episode *struct {
		Season  int `json:"season"`
		Episode int `json:"episode"`
	} `json:"episode"`
	IntentID int64 `json:"intentId"`
	Active   bool  `json:"active"`
	Attempt  *struct {
		Release       string `json:"release"`
		DownloadState string `json:"downloadState"`
		Speed         int64  `json:"speed"`
	} `json:"attempt"`
}

func seedMovieDownloadRow(t *testing.T, db *database.DB, svc *movies.Service, tmdbID int) {
	t.Helper()
	movie := &movies.Movie{TmdbID: tmdbID, Title: "Active Movie", Year: 2026, Monitored: true, QualityProfileID: 1}
	if err := movies.NewRepository(db).Create(movie); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: fmt.Sprintf("tmdb:%d", tmdbID), Title: movie.Title, Year: movie.Year, Monitored: true, State: fulfillment.IntentWanted, Reason: fulfillment.ReasonCandidatesReady, PolicyVersion: 3, CreatedAt: now, UpdatedAt: now}
	if err := fulfillment.NewRepository(db.DB).CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie.FulfillmentIntentID = intent.ID
	if err := movies.NewRepository(db).Update(movie); err != nil {
		t.Fatal(err)
	}
	repo := fulfillment.NewRepository(db.DB)
	run := &fulfillment.SearchRun{IntentID: intent.ID, Trigger: fulfillment.TriggerAuto, Query: movie.Title, State: fulfillment.SearchCompleted, StartedAt: now}
	if err := repo.CreateSearchRun(run); err != nil {
		t.Fatal(err)
	}
	candidate := &fulfillment.ReleaseCandidate{SearchRunID: run.ID, InfoHash: movie.Title + "-hash", Indexer: "eztv", Title: movie.Title + ".2026.1080p.WEB.x264-GRP", SizeBytes: 5_000_000_000, Seeds: 120, Peers: 40, Accepted: true, Score: 34, Rank: 1}
	if err := repo.CreateCandidate(candidate); err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, CandidateID: candidate.ID, AttemptNumber: 1, InfoHash: candidate.InfoHash, State: fulfillment.AttemptActive, Reason: "seed", DownloaderHash: candidate.InfoHash, Progress: 0.0}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	torrent := downloader.Torrent{Hash: candidate.InfoHash, Name: candidate.Title, State: downloader.StateDownloading, Progress: 0.42, Size: 5_000_000_000, Speed: 12_500_000, AmountLeft: 2_900_000_000, ConnectedSeeds: 8, ConnectedPeers: 3, SwarmSeeds: 120, SwarmPeers: 40, Ratio: 0.1, ETA: 232}
	if err := repo.UpsertAttemptObservation(&fulfillment.AttemptObservation{AttemptID: attempt.ID, Status: fulfillment.ObservationPresent, Torrent: torrent, ObservedAt: now}); err != nil {
		t.Fatal(err)
	}
}

func seedEpisodeDownloadRow(t *testing.T, db *database.DB, svc *shows.Service, tmdbID int) {
	t.Helper()
	show := &shows.Show{TmdbID: tmdbID, Title: "Active Show", Year: 2026, Monitored: true, QualityProfileID: 1}
	if err := svc.Repo().Create(show); err != nil {
		t.Fatal(err)
	}
	if err := svc.Repo().ReplaceInventory(show.ID, []shows.Season{{ShowID: show.ID, SeasonNumber: 1, Monitored: true}}, []shows.Episode{{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 1, Title: "Pilot", AirDate: "2026-01-01"}}); err != nil {
		t.Fatal(err)
	}
	all, err := svc.Repo().Episodes(show.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range all {
		if err := svc.Repo().SetEpisodeMonitored(all[i].ID, true); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	repo := fulfillment.NewRepository(db.DB)
	key := fmt.Sprintf("tmdb:%d:s1e1", tmdbID)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeEpisode, ExternalKey: key, Title: "Active Show", Monitored: true, State: fulfillment.IntentAttempting, Reason: fulfillment.ReasonAttemptCreated, PolicyVersion: 3, CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	run := &fulfillment.SearchRun{IntentID: intent.ID, Trigger: fulfillment.TriggerAuto, Query: "Active Show", State: fulfillment.SearchCompleted, StartedAt: now}
	if err := repo.CreateSearchRun(run); err != nil {
		t.Fatal(err)
	}
	candidate := &fulfillment.ReleaseCandidate{SearchRunID: run.ID, InfoHash: "ep-hash", Indexer: "eztv", Title: "Active.Show.S01E01.1080p.WEB.x264-GRP", SizeBytes: 2_000_000_000, Seeds: 60, Peers: 10, Accepted: true, Score: 34, Rank: 1}
	if err := repo.CreateCandidate(candidate); err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, CandidateID: candidate.ID, AttemptNumber: 1, InfoHash: candidate.InfoHash, State: fulfillment.AttemptActive, Reason: "seed", DownloaderHash: candidate.InfoHash, Progress: 0.0}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	torrent := downloader.Torrent{Hash: candidate.InfoHash, Name: candidate.Title, State: downloader.StateDownloading, Progress: 0.55, Size: 2_000_000_000, Speed: 8_000_000, AmountLeft: 900_000_000, ConnectedSeeds: 5, ConnectedPeers: 2, SwarmSeeds: 60, SwarmPeers: 10, Ratio: 0.05, ETA: 113}
	if err := repo.UpsertAttemptObservation(&fulfillment.AttemptObservation{AttemptID: attempt.ID, Status: fulfillment.ObservationPresent, Torrent: torrent, ObservedAt: now}); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadsEndpointUnifiesMovieAndEpisodeAttempts(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	movieSvc := movies.NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	seedMovieDownloadRow(t, db, movieSvc, 81)

	showSvc := shows.NewService(db, &config.Config{}, nil, quality.NewService(quality.NewRepository(db)), nil, nil, nil)
	seedEpisodeDownloadRow(t, db, showSvc, 82)

	h := New(movieSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetShows(showSvc)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodGet, "/downloads?scope=active", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d: %s", rec.Code, rec.Body.String())
	}
	var rows []downloadsRow
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("active scope = %#v, want movie + episode rows", rows)
	}
	var movieRow, episodeRow *downloadsRow
	for i := range rows {
		switch rows[i].MediaType {
		case "episode":
			episodeRow = &rows[i]
		default:
			movieRow = &rows[i]
		}
	}
	if movieRow == nil || movieRow.Movie == nil || !movieRow.Active {
		t.Fatalf("movie row = %#v, want active movie", movieRow)
	}
	if movieRow.Attempt == nil || movieRow.Attempt.Release != "Active Movie.2026.1080p.WEB.x264-GRP" || movieRow.Attempt.DownloadState != string(downloader.StateDownloading) || movieRow.Attempt.Speed != 12_500_000 {
		t.Fatalf("movie attempt = %#v, want telemetry", movieRow.Attempt)
	}
	if episodeRow == nil || episodeRow.Show == nil || episodeRow.Episode == nil || episodeRow.Episode.Season != 1 || episodeRow.Episode.Episode != 1 || !episodeRow.Active {
		t.Fatalf("episode row = %#v, want active S01E01", episodeRow)
	}
	if episodeRow.Attempt == nil || episodeRow.Attempt.Release != "Active.Show.S01E01.1080p.WEB.x264-GRP" || episodeRow.Attempt.DownloadState != string(downloader.StateDownloading) || episodeRow.Attempt.Speed != 8_000_000 {
		t.Fatalf("episode attempt = %#v, want telemetry", episodeRow.Attempt)
	}

	req = httptest.NewRequest(http.MethodGet, "/downloads?scope=bogus", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("bogus scope status=%d, want 500", rec.Code)
	}
}
