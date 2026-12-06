package testkit

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

func newControlHarness(t *testing.T) (*fulfillment.Repository, *QBittorrent, downloader.Client) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "control.db")})
	if err != nil {
		t.Fatalf("database: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	repo := fulfillment.NewRepository(db.DB)
	q := NewQBittorrent(t, "test-api-key")
	client, err := downloader.NewQBittorrentClient(q.URL(), "test-api-key")
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	return repo, q, client
}

// addProtectedAttempt creates an intent with one imported (verified) media
// file under /downloads/Protected.Movie.2023/ and an attempt with that
// content path; the torrent exists in the fake client.
func addProtectedAttempt(t *testing.T, repo *fulfillment.Repository, q *QBittorrent) int64 {
	t.Helper()
	now := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	intent := &fulfillment.Intent{
		MediaType:   fulfillment.MediaTypeMovie,
		ExternalKey: "tmdb:9001",
		Title:       "Protected Movie",
		Year:        2023,
		Monitored:   true,
		State:       fulfillment.IntentFulfilled,
		Reason:      "fulfilled_via_import",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatalf("CreateIntent: %v", err)
	}
	attempt := &fulfillment.DownloadAttempt{
		IntentID:       intent.ID,
		AttemptNumber:  1,
		InfoHash:       "abc123",
		State:          fulfillment.AttemptImported,
		Reason:         "attempt_import_completed",
		DownloaderHash: "abc123",
		SavePath:       "/downloads",
	}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatalf("CreateAttempt: %v", err)
	}
	if err := repo.CreateVerifiedMediaFile(&fulfillment.VerifiedMediaFile{
		IntentID:   intent.ID,
		AttemptID:  attempt.ID,
		Path:       "/downloads/Protected.Movie.2023/Protected.Movie.2023.mkv",
		SizeBytes:  100,
		Kind:       "movie",
		VerifiedAt: now,
	}); err != nil {
		t.Fatalf("CreateVerifiedMediaFile: %v", err)
	}
	q.AddTorrent("abc123", "Protected.Movie.2023", "/downloads", "movies")
	q.SetContentPath("abc123", "/downloads/Protected.Movie.2023")
	return attempt.ID
}

func TestSafeRemove_RefusesWhenContentPathHoldsVerifiedMedia(t *testing.T) {
	repo, q, client := newControlHarness(t)
	attemptID := addProtectedAttempt(t, repo, q)
	ctx := context.Background()

	err := fulfillment.SafeRemove(ctx, repo, client, attemptID, true)
	if !errors.Is(err, fulfillment.ErrProtectedMedia) {
		t.Fatalf("SafeRemove = %v, want ErrProtectedMedia", err)
	}
	if len(q.Torrents()) != 1 {
		t.Fatalf("torrent must survive a refused removal, got %d", len(q.Torrents()))
	}
}

func TestSafeRemove_RefusesWhenContentPathUnknown(t *testing.T) {
	repo, q, client := newControlHarness(t)
	attemptID := addProtectedAttempt(t, repo, q)
	q.SetContentPath("abc123", "") // content path not established
	ctx := context.Background()

	err := fulfillment.SafeRemove(ctx, repo, client, attemptID, true)
	if !errors.Is(err, fulfillment.ErrProtectedMedia) {
		t.Fatalf("SafeRemove with unknown content path = %v, want ErrProtectedMedia (fail closed)", err)
	}
}

func TestSafeRemove_AllowsWhenNoVerifiedMediaInside(t *testing.T) {
	repo, q, client := newControlHarness(t)
	attemptID := addProtectedAttempt(t, repo, q)
	// The torrent data lives outside the imported media's directory.
	q.SetContentPath("abc123", "/downloads/other")
	ctx := context.Background()

	if err := fulfillment.SafeRemove(ctx, repo, client, attemptID, true); err != nil {
		t.Fatalf("SafeRemove failed: %v", err)
	}
	if len(q.Torrents()) != 0 {
		t.Fatalf("torrent must be removed, got %d remaining", len(q.Torrents()))
	}
}

func TestSafeRemove_WithoutDeleteFilesPreservesData(t *testing.T) {
	repo, q, client := newControlHarness(t)
	attemptID := addProtectedAttempt(t, repo, q)
	ctx := context.Background()

	if err := fulfillment.SafeRemove(ctx, repo, client, attemptID, false); err != nil {
		t.Fatalf("SafeRemove failed: %v", err)
	}
	if len(q.Torrents()) != 0 {
		t.Fatalf("torrent record must be removed, got %d remaining", len(q.Torrents()))
	}
	deletes := q.Deletes()
	if len(deletes) != 1 || deletes[0].DeleteFiles {
		t.Fatalf("delete must be sent with deleteFiles=false, got %+v", deletes)
	}
}

func TestSafeRemove_RefusesWhenOtherIntentMediaInside(t *testing.T) {
	repo, q, client := newControlHarness(t)
	attemptID := addProtectedAttempt(t, repo, q)

	// A second intent imports media into the same torrent content path.
	now := time.Date(2026, 8, 23, 12, 1, 0, 0, time.UTC)
	other := &fulfillment.Intent{
		MediaType:   fulfillment.MediaTypeMovie,
		ExternalKey: "tmdb:9002",
		Title:       "Other Movie",
		Year:        2023,
		Monitored:   true,
		State:       fulfillment.IntentFulfilled,
		Reason:      "fulfilled_via_import",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := repo.CreateIntent(other); err != nil {
		t.Fatalf("CreateIntent: %v", err)
	}
	if err := repo.CreateVerifiedMediaFile(&fulfillment.VerifiedMediaFile{
		IntentID:   other.ID,
		Path:       "/downloads/Protected.Movie.2023/Other.Movie.2023.mkv",
		SizeBytes:  200,
		Kind:       "movie",
		VerifiedAt: now,
	}); err != nil {
		t.Fatalf("CreateVerifiedMediaFile: %v", err)
	}

	err := fulfillment.SafeRemove(context.Background(), repo, client, attemptID, true)
	if !errors.Is(err, fulfillment.ErrProtectedMedia) {
		t.Fatalf("SafeRemove = %v, want ErrProtectedMedia for another intent's media", err)
	}
}

func TestSafeRemove_AbsentTorrentPropagatesNotFound(t *testing.T) {
	repo, q, client := newControlHarness(t)
	attemptID := addProtectedAttempt(t, repo, q)
	q.RemoveTorrent("abc123") // torrent gone from the client
	ctx := context.Background()

	err := fulfillment.SafeRemove(ctx, repo, client, attemptID, true)
	if downloader.KindOf(err) != downloader.ErrKindNotFound {
		t.Fatalf("SafeRemove of an absent torrent = %v, want not_found", err)
	}
}

func TestSafeRemove_RelativeMediaPathFailsClosed(t *testing.T) {
	repo, q, client := newControlHarness(t)
	attemptID := addProtectedAttempt(t, repo, q)
	attempt, err := repo.GetAttempt(attemptID)
	if err != nil {
		t.Fatalf("GetAttempt: %v", err)
	}
	// A relative verified-media path cannot be compared safely; fail closed.
	if err := repo.CreateVerifiedMediaFile(&fulfillment.VerifiedMediaFile{
		IntentID:   attempt.IntentID,
		Path:       "relative/movie.mkv",
		SizeBytes:  10,
		Kind:       "movie",
		VerifiedAt: time.Date(2026, 8, 23, 12, 2, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("CreateVerifiedMediaFile: %v", err)
	}

	err = fulfillment.SafeRemove(context.Background(), repo, client, attemptID, true)
	if !errors.Is(err, fulfillment.ErrProtectedMedia) {
		t.Fatalf("SafeRemove with relative media path = %v, want ErrProtectedMedia (fail closed)", err)
	}
}

func TestSafeRemove_UnknownAttempt(t *testing.T) {
	repo, _, client := newControlHarness(t)
	err := fulfillment.SafeRemove(context.Background(), repo, client, 999, false)
	if err == nil {
		t.Fatal("SafeRemove of an unknown attempt must error")
	}
}
