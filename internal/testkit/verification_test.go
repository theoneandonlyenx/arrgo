package testkit

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

func newProtocolVerification(t *testing.T) (*fulfillment.Repository, *fulfillment.DownloadAttempt, *QBittorrent, *fulfillment.ContentVerifier) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "verification.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo := fulfillment.NewRepository(db.DB)
	now := time.Now().UTC()
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:protocol", Title: "Protocol Movie", Year: 2026, State: fulfillment.IntentVerifying, CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	run := &fulfillment.SearchRun{IntentID: intent.ID, Trigger: fulfillment.TriggerAuto, Query: "Protocol Movie 2026", Indexers: []string{"test"}, State: fulfillment.SearchCompleted, Reason: fulfillment.ReasonSearchCompleted, StartedAt: now, FinishedAt: now}
	if err := repo.CreateSearchRun(run); err != nil {
		t.Fatal(err)
	}
	candidate := &fulfillment.ReleaseCandidate{SearchRunID: run.ID, InfoHash: "protocol-hash", Indexer: "test", Title: "Protocol Movie 2026", Accepted: true}
	if err := repo.CreateCandidate(candidate); err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, CandidateID: candidate.ID, AttemptNumber: 1, InfoHash: "protocol-hash", DownloaderHash: "protocol-hash", State: fulfillment.AttemptAwaitingVerification}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	fs := NewMediaFS(t)
	path := fs.WriteFile("download/Protocol.Movie.2026.mkv", "protocol media")
	q := NewQBittorrent(t, "key")
	q.AddTorrent(attempt.DownloaderHash, "Protocol.Movie.2026", filepath.Dir(path), "movies")
	q.SetContentPath(attempt.DownloaderHash, filepath.Dir(path))
	q.SetComplete(attempt.DownloaderHash)
	q.SetFiles(attempt.DownloaderHash, []downloader.FileInfo{{Name: filepath.Base(path), Size: int64(len("protocol media")), Progress: 1, IsSeed: true}})
	client, err := downloader.NewQBittorrentClient(q.URL(), "key")
	if err != nil {
		t.Fatal(err)
	}
	engine := fulfillment.NewEngine(repo, fulfillment.RealClock{}, nil)
	verifier, err := fulfillment.NewContentVerifier(repo, engine, client, fulfillment.RealClock{}, fulfillment.VerificationPolicy{Version: 1, MinimumBytes: 4, AllowedExtensions: []string{".mkv"}, StabilityDelay: time.Nanosecond})
	if err != nil {
		t.Fatal(err)
	}
	return repo, attempt, q, verifier
}

func TestContentVerificationUsesQBittorrentProtocolFileEvidence(t *testing.T) {
	repo, attempt, _, verifier := newProtocolVerification(t)
	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	verified, err := repo.GetAttempt(attempt.ID)
	if err != nil || verified.State != fulfillment.AttemptVerified {
		results, resultsErr := repo.ListVerificationResults(attempt.ID)
		t.Fatalf("attempt = %#v, %v; result = %+v, %v", verified, err, results[0], resultsErr)
	}
}

// A 404 from qBittorrent is a misrouted request, not a missing torrent:
// verification must wait for the downloader, never reject the download.
func TestContentVerificationTreatsQBittorrent404AsUnavailable(t *testing.T) {
	repo, attempt, q, verifier := newProtocolVerification(t)
	q.SetInfoStatus(http.StatusNotFound)
	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetAttempt(attempt.ID)
	if err != nil || got.State != fulfillment.AttemptVerifying {
		t.Fatalf("attempt after 404 = %#v, %v; want still verifying", got, err)
	}
}
