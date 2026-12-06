package subtitles

import (
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"os"
	"path/filepath"
	"testing"
)

func libraryFixture(t *testing.T) (*database.DB, *Service, string, string, int64) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	downloads, library := t.TempDir(), t.TempDir()
	sourcePath := filepath.Join(downloads, "Film.2024.1080p.BluRay.x264-GRP.mkv")
	libraryPath := filepath.Join(library, "Film (2024) 1080p BluRay x264-GRP.mkv")
	for _, p := range []string{sourcePath, libraryPath} {
		if err = os.WriteFile(p, []byte("film-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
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
	if _, err = db.Exec(`INSERT INTO fulfillment_download_attempts (intent_id,attempt_number,state) VALUES (?,1,'completed')`, intentID); err != nil {
		t.Fatal(err)
	}
	var attemptID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_download_attempts`).Scan(&attemptID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,attempt_id,path,size_bytes,kind,verified_at,content_digest) VALUES (?,?,?,?,'movie','2026-01-01T00:00:00Z','version-a')`, intentID, attemptID, sourcePath, len("film-bytes")); err != nil {
		t.Fatal(err)
	}
	var mediaID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_verified_media_files`).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	return db, NewService(NewRepository(db.DB)), sourcePath, libraryPath, mediaID
}

func recordImport(t *testing.T, db *database.DB, sourcePath, destination string, removed bool) {
	t.Helper()
	var intentID, attemptID int64
	if err := db.QueryRow(`SELECT intent_id,attempt_id FROM fulfillment_verified_media_files`).Scan(&intentID, &attemptID); err != nil {
		t.Fatal(err)
	}
	res, err := db.Exec(`INSERT INTO fulfillment_import_plans (intent_id,attempt_id,source_path,destination_path,requested_mode,effective_mode,size_bytes,state,created_at,updated_at) VALUES (?,?,?,?,'copy','copy',10,'committed','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, intentID, attemptID, destination, destination)
	if err != nil {
		t.Fatal(err)
	}
	planID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	removedAt := any(nil)
	if removed {
		removedAt = "2026-01-02T00:00:00Z"
	}
	if _, err := db.Exec(`INSERT INTO fulfillment_imported_media_files (intent_id,attempt_id,import_plan_id,source_path,path,size_bytes,mode,imported_at,removed_at) VALUES (?,?,?,?,?,10,'copy','2026-01-01T00:00:00Z',?)`, intentID, attemptID, planID, sourcePath, destination, removedAt); err != nil {
		t.Fatal(err)
	}
}

func TestSubtitleLandsBesideTheLibraryFileNotTheDownload(t *testing.T) {
	db, s, sourcePath, libraryPath, mediaID := libraryFixture(t)
	recordImport(t, db, sourcePath, libraryPath, false)

	provider := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, convergenceProvider{})
	if err := s.CreateProfile(englishProfile("English")); err != nil {
		t.Fatal(err)
	}
	results, err := s.Search(t.Context(), mediaID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) == 0 {
		t.Fatal("no candidate to download")
	}
	if _, err := s.Download(t.Context(), mediaID, results[0].Candidate.ID); err != nil {
		t.Fatalf("download: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(libraryPath), "Film (2024) 1080p BluRay x264-GRP.en.full.srt")); err != nil {
		t.Fatalf("subtitle not written beside the library file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(sourcePath), "Film.2024.1080p.BluRay.x264-GRP.en.full.srt")); err == nil {
		t.Fatal("subtitle written into the downloads directory")
	}
}

func TestMediaPathFallsBackToTheVerifiedPathWithoutAnImport(t *testing.T) {
	_, s, sourcePath, _, mediaID := libraryFixture(t)
	media, err := s.repo.Media(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if media.Path != sourcePath {
		t.Fatalf("path %q, want the verified path %q", media.Path, sourcePath)
	}
}

func TestRemovedImportDoesNotWinOverTheLiveOne(t *testing.T) {
	db, s, sourcePath, libraryPath, mediaID := libraryFixture(t)
	recordImport(t, db, sourcePath, libraryPath, false)
	recordImport(t, db, sourcePath, filepath.Join(filepath.Dir(libraryPath), "Film (2024).old.mkv"), true)

	media, err := s.repo.Media(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if media.Path != libraryPath {
		t.Fatalf("path %q, want the live import %q", media.Path, libraryPath)
	}
	all, err := s.repo.AllMedia()
	if err != nil || len(all) != 1 || all[0].Path != libraryPath {
		t.Fatalf("AllMedia %#v err=%v", all, err)
	}
	var intentID int64
	if err := db.QueryRow(`SELECT intent_id FROM fulfillment_verified_media_files`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	byIntent, err := s.repo.MediaByIntent(intentID)
	if err != nil || len(byIntent) != 1 || byIntent[0].Path != libraryPath {
		t.Fatalf("MediaByIntent %#v err=%v", byIntent, err)
	}
}

func TestSidecarAdoptionScansTheLibraryDirectory(t *testing.T) {
	db, s, sourcePath, libraryPath, mediaID := libraryFixture(t)
	recordImport(t, db, sourcePath, libraryPath, false)
	if err := os.WriteFile(filepath.Join(filepath.Dir(sourcePath), "Film.2024.1080p.BluRay.x264-GRP.en.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\ndownloads\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	adopted := filepath.Join(filepath.Dir(libraryPath), "Film (2024) 1080p BluRay x264-GRP.en.srt")
	if err := os.WriteFile(adopted, []byte("1\n00:00:01,000 --> 00:00:02,000\nlibrary\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncEmbeddedTracks(mediaID); err != nil {
		t.Fatal(err)
	}
	imported, err := s.repo.ListImported(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(imported) != 1 || imported[0].Path != adopted {
		t.Fatalf("adopted %#v, want the library sidecar %q", imported, adopted)
	}
}

func TestMediaCurrentStatsTheLibraryFile(t *testing.T) {
	db, s, sourcePath, libraryPath, mediaID := libraryFixture(t)
	recordImport(t, db, sourcePath, libraryPath, false)
	media, err := s.repo.Media(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	current, err := s.repo.MediaCurrent(media)
	if err != nil || !current {
		t.Fatalf("library file present but not current: %v %v", current, err)
	}
	if err := os.Remove(libraryPath); err != nil {
		t.Fatal(err)
	}
	current, err = s.repo.MediaCurrent(media)
	if err != nil {
		t.Fatal(err)
	}
	if current {
		t.Fatal("missing library file reported as current (the source was stat'ed instead)")
	}
}

func TestSubtitleBesideTheDownloadCanBeRemovedAfterImport(t *testing.T) {
	db, _, sourcePath, libraryPath, mediaID := libraryFixture(t)
	recordImport(t, db, sourcePath, libraryPath, false)
	r := NewRepository(db.DB)
	subPath := filepath.Join(filepath.Dir(sourcePath), "Film.2024.1080p.BluRay.x264-GRP.en.full.srt")
	res, err := db.Exec(`INSERT INTO subtitle_files (verified_media_file_id,language,kind,hearing_impaired,path,digest,format,source) VALUES (?,?,?,0,?,?,?,?)`, mediaID, "en", TrackFull, subPath, "digest", "srt", "provider")
	if err != nil {
		t.Fatal(err)
	}
	fileID, _ := res.LastInsertId()
	if err := r.RemoveImported(fileID, "operator"); err != nil {
		t.Fatalf("subtitle beside the download must be removable: %v", err)
	}
	outside, err := db.Exec(`INSERT INTO subtitle_files (verified_media_file_id,language,kind,hearing_impaired,path,digest,format,source) VALUES (?,?,?,0,?,?,?,?)`, mediaID, "es", TrackFull, filepath.Join(t.TempDir(), "x.srt"), "digest", "srt", "provider")
	if err != nil {
		t.Fatal(err)
	}
	outsideID, _ := outside.LastInsertId()
	if err := r.RemoveImported(outsideID, "operator"); err == nil {
		t.Fatal("subtitle outside both media folders must stay rejected")
	}
}
