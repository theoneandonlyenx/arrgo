package subtitles

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

func TestEmbeddedTracksPersistPerVerifiedMediaVersion(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Movie.mkv")
	if err := os.WriteFile(mediaPath, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaID, _, _ := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	tracks := []EmbeddedTrack{{Language: "en", Kind: TrackFull, HearingImpaired: false, Codec: "srt", StreamIndex: 1}}
	if err := r.SaveEmbeddedTracks(mediaID, tracks); err != nil {
		t.Fatal(err)
	}
	media, err := r.Media(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(media.EmbeddedTracks) != 1 || media.EmbeddedTracks[0].Language != "en" || len(media.ImportedTracks) != 0 {
		t.Fatalf("embedded tracks not loaded independently: %#v", media)
	}
	if err := r.SaveEmbeddedTracks(mediaID, nil); err != nil {
		t.Fatal(err)
	}
	media, err = r.Media(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(media.EmbeddedTracks) != 0 {
		t.Fatalf("embedded inventory must replace per version, got %#v", media.EmbeddedTracks)
	}
}

func TestMediaIdentityCarriesPersistedMultiEpisodeSet(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Show.mkv")
	if err := os.WriteFile(mediaPath, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO shows (tmdb_id,title,year) VALUES (501,'Show',2024)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO fulfillment_intents (media_type,external_key,title,year,state,created_at,updated_at) VALUES ('episode','tmdb:501:s01e01','Show',2024,'intent_fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err := db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key='tmdb:501:s01e01'`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,path,size_bytes,kind,episodes,verified_at,content_digest) VALUES (?,?,0,'episode','[{"season":1,"episode":1},{"season":1,"episode":2}]','2026-01-01T00:00:00Z','version-a')`, intentID, mediaPath); err != nil {
		t.Fatal(err)
	}
	var mediaID int64
	if err := db.QueryRow(`SELECT id FROM fulfillment_verified_media_files WHERE intent_id=?`, intentID).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	r := NewRepository(db.DB)
	media, err := r.Media(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(media.Episodes) != 2 || media.Episodes[0] != (EpisodeRef{Season: 1, Episode: 1}) || media.Episodes[1] != (EpisodeRef{Season: 1, Episode: 2}) {
		t.Fatalf("multi-episode identity lost: %#v", media.Episodes)
	}
}

func TestImportedProvenanceIncludesEvidenceAndTimestamps(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Movie.mkv")
	if err := os.WriteFile(mediaPath, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaID, _, _ := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	if _, err := db.Exec(`INSERT INTO subtitle_files (verified_media_file_id,language,kind,hearing_impaired,path,digest,format,source,candidate_evidence) VALUES (?,?,?,0,?,?,?,?,?)`, mediaID, "en", TrackFull, filepath.Join(dir, "Movie.en.full.srt"), "digest-a", "srt", "provider", `{"title":"Movie"}`); err != nil {
		t.Fatal(err)
	}
	files, err := r.ListImported(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("files=%#v", files)
	}
	f := files[0]
	if f.Digest != "digest-a" || f.Format != "srt" || f.Evidence == "" || f.CreatedAt.IsZero() {
		t.Fatalf("provenance incomplete: %#v", f)
	}
}

func TestRemovalIsDurableAndRestartRecoverable(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Movie.mkv")
	if err := os.WriteFile(mediaPath, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaID, _, _ := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	finalPath := filepath.Join(dir, "Movie.en.full.srt")
	if err := os.WriteFile(finalPath, []byte("sub"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO subtitle_files (verified_media_file_id,language,kind,hearing_impaired,path,digest,format,source) VALUES (?,?,?,0,?,?,?,?)`, mediaID, "en", TrackFull, finalPath, "digest", "srt", "provider"); err != nil {
		t.Fatal(err)
	}
	var fileID int64
	if err := db.QueryRow(`SELECT id FROM subtitle_files WHERE path=?`, finalPath).Scan(&fileID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE subtitle_files SET state='removing',removed_by='operator' WHERE id=?`, fileID); err != nil {
		t.Fatal(err)
	}
	if err := r.RecoverRemovals(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(finalPath); !os.IsNotExist(err) {
		t.Fatalf("final subtitle must be gone after recovery: %v", err)
	}
	if _, err := os.Stat(finalPath + ".arrgo-removing"); !os.IsNotExist(err) {
		t.Fatalf("tombstone must be cleaned after recovery: %v", err)
	}
	var state string
	if err := db.QueryRow(`SELECT state FROM subtitle_files WHERE id=?`, fileID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "removed" {
		t.Fatalf("state=%q", state)
	}
}

func TestOutboxDeliversEventsIdempotently(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Movie.mkv")
	if err := os.WriteFile(mediaPath, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaID, _, _ := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	s := NewService(r)
	var delivered []string
	s.RegisterEventHandler("subtitle.imported", func(e SubtitleEvent) error { delivered = append(delivered, e.EventType); return nil })
	if err := createImportedEvent(r, mediaID); err != nil {
		t.Fatal(err)
	}
	if err := s.DispatchOutbox(); err != nil {
		t.Fatal(err)
	}
	if len(delivered) != 1 {
		t.Fatalf("delivered=%v", delivered)
	}
	if err := s.DispatchOutbox(); err != nil {
		t.Fatal(err)
	}
	if len(delivered) != 1 {
		t.Fatalf("event must not redeliver after publish, delivered=%v", delivered)
	}
}

func createImportedEvent(r *Repository, mediaID int64) error {
	_, err := r.db.Exec(`INSERT INTO subtitle_events(event_type,verified_media_file_id,payload) VALUES('subtitle.imported',?,'{"path":"x"}')`, mediaID)
	return err
}
