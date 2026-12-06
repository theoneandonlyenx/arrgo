package subtitles

import (
	"context"
	"errors"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"os"
	"path/filepath"
	"testing"
)

func backfillFixture(t *testing.T) (*database.DB, *Service, string) {
	return backfillFixtureDigest(t, "version-a")
}

// backfillFixtureDigest seeds one verified media file with its bytes on disk.
// An empty digest is a row verified before digests were recorded.
func backfillFixtureDigest(t *testing.T, digest string) (*database.DB, *Service, string) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.mkv")
	if err = os.WriteFile(mediaPath, []byte("film-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO movies (tmdb_id,title,year) VALUES (901,'Film',2024)`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_intents (media_type,external_key,title,year,state,created_at,updated_at) VALUES ('movie','tmdb:901','Film',2024,'intent_fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key='tmdb:901'`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,path,size_bytes,kind,verified_at,content_digest) VALUES (?,?,?,'movie','2026-01-01T00:00:00Z',?)`, intentID, mediaPath, len("film-bytes"), digest); err != nil {
		t.Fatal(err)
	}
	return db, NewService(NewRepository(db.DB)), dir
}

func downloadOne(t *testing.T, db *database.DB, s *Service) error {
	t.Helper()
	provider := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, convergenceProvider{})
	if err := s.CreateProfile(englishProfile("English")); err != nil {
		t.Fatal(err)
	}
	var mediaID int64
	if err := db.QueryRow(`SELECT id FROM fulfillment_verified_media_files`).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	results, err := s.Search(context.Background(), mediaID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) == 0 {
		t.Fatal("no candidate to download")
	}
	_, err = s.Download(context.Background(), mediaID, results[0].Candidate.ID)
	return err
}

func TestDownloadForLibraryVerifiedBeforeDigestsWereRecorded(t *testing.T) {
	db, s, dir := backfillFixtureDigest(t, "")
	if err := downloadOne(t, db, s); err != nil {
		t.Fatalf("download refused a digest-less library row: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.en.full.srt")); err != nil {
		t.Fatalf("no subtitle imported: %v", err)
	}
}

func TestDownloadRefusesAfterTheMediaFileIsReplaced(t *testing.T) {
	db, s, dir := backfillFixtureDigest(t, "")
	if err := os.WriteFile(filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.mkv"), []byte("a different release entirely"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := downloadOne(t, db, s); !errors.Is(err, ErrMediaReplaced) {
		t.Fatalf("replaced media accepted a subtitle: %v", err)
	}
}

func TestDownloadRefusesAfterTheMediaFileIsRemoved(t *testing.T) {
	db, s, dir := backfillFixtureDigest(t, "version-a")
	if err := os.Remove(filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.mkv")); err != nil {
		t.Fatal(err)
	}
	if err := downloadOne(t, db, s); !errors.Is(err, ErrMediaReplaced) {
		t.Fatalf("missing media accepted a subtitle: %v", err)
	}
}

func TestBackfillDownloadsForLibraryImportedBeforeAnyProfileExisted(t *testing.T) {
	db, s, dir := backfillFixture(t)
	provider := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, convergenceProvider{})
	var mediaID int64
	if err := db.QueryRow(`SELECT id FROM fulfillment_verified_media_files`).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	wanted, err := s.Wanted(mediaID)
	if err != nil || len(wanted) != 0 {
		t.Fatalf("media starts evaluated: wanted=%#v err=%v", wanted, err)
	}
	if err := s.CreateProfile(englishProfile("English")); err != nil {
		t.Fatal(err)
	}
	operations, err := s.repo.ListOperations(mediaID)
	if err != nil || len(operations) != 1 {
		t.Fatalf("backfill enqueued no work: operations=%#v err=%v", operations, err)
	}
	if err := s.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.en.full.srt")); err != nil {
		t.Fatalf("no subtitle imported: %v", err)
	}
}

func TestBackfillIsIdempotent(t *testing.T) {
	db, s, _ := backfillFixture(t)
	if err := s.CreateProfile(englishProfile("English")); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := s.BackfillEvaluations(); err != nil {
			t.Fatal(err)
		}
	}
	var operations int
	if err := db.QueryRow(`SELECT COUNT(*) FROM subtitle_operations`).Scan(&operations); err != nil {
		t.Fatal(err)
	}
	if operations != 1 {
		t.Fatalf("backfill duplicated work: operations=%d", operations)
	}
}

func TestBackfillFollowsANewDefaultProfile(t *testing.T) {
	db, s, _ := backfillFixture(t)
	if err := s.CreateProfile(englishProfile("English")); err != nil {
		t.Fatal(err)
	}
	second := englishProfile("Spanish")
	if err := s.CreateProfile(second); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefaultProfile(second.ID); err != nil {
		t.Fatal(err)
	}
	var operations int
	if err := db.QueryRow(`SELECT COUNT(*) FROM subtitle_operations`).Scan(&operations); err != nil {
		t.Fatal(err)
	}
	if operations != 2 {
		t.Fatalf("new default profile reached no media: operations=%d", operations)
	}
}

func TestEvaluateAndSearchResolveWithoutSuppliedIDs(t *testing.T) {
	db, s, _ := backfillFixture(t)
	if err := s.CreateProfile(englishProfile("English")); err != nil {
		t.Fatal(err)
	}
	provider := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, convergenceProvider{})
	var mediaID int64
	if err := db.QueryRow(`SELECT id FROM fulfillment_verified_media_files`).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	evaluation, err := s.EvaluateMedia(mediaID, 0)
	if err != nil || len(evaluation.Wanted) != 1 || evaluation.Wanted[0].State != StateWanted {
		t.Fatalf("evaluation=%#v err=%v", evaluation, err)
	}
	results, err := s.Search(context.Background(), mediaID, 0, 0)
	if err != nil || len(results) != 1 || results[0].Confidence != "high" {
		t.Fatalf("results=%#v err=%v", results, err)
	}
}

func TestEvaluateAndSearchReportTheMissingPrerequisite(t *testing.T) {
	db, s, _ := backfillFixture(t)
	var mediaID int64
	if err := db.QueryRow(`SELECT id FROM fulfillment_verified_media_files`).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EvaluateMedia(mediaID, 0); err != ErrNoProfile {
		t.Fatalf("evaluate err=%v", err)
	}
	if _, err := s.Search(context.Background(), mediaID, 0, 0); err != ErrNoProfile {
		t.Fatalf("search err=%v", err)
	}
	if err := s.CreateProfile(englishProfile("English")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Search(context.Background(), mediaID, 0, 0); err != ErrProviderDown {
		t.Fatalf("search without a provider err=%v", err)
	}
}
