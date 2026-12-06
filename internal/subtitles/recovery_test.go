package subtitles

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

type fakeProbe struct {
	result ProbeResult
}

func (f fakeProbe) Probe(context.Context, string) (ProbeResult, error) {
	return f.result, nil
}

func TestManualOverrideRejectsUnwantedVariant(t *testing.T) {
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
	provider := ProviderConfig{Name: "Probe", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, overrideProbeProvider{})
	// Wanted is en/full only; create an fr candidate not covered by wanted state.
	if _, err := db.Exec(`INSERT INTO subtitle_candidates (verified_media_file_id,provider_id,provider_candidate_id,language,kind,hearing_impaired,title,year,score,confidence,rejected,rejection_reason) VALUES (?,?,'probe-fr','fr','full',0,'Movie',2020,80,'high',0,'')`, mediaID, provider.ID); err != nil {
		t.Fatal(err)
	}
	var candidateID int64
	if err := db.QueryRow(`SELECT id FROM subtitle_candidates WHERE provider_candidate_id='probe-fr'`).Scan(&candidateID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DownloadWithOverride(context.Background(), mediaID, candidateID, true, "operator"); err != ErrNoSafeCandidate {
		t.Fatalf("override of an unwanted variant must be rejected, got %v", err)
	}
}

func TestManualOverrideRejectsIneligibleProvider(t *testing.T) {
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
	provider := ProviderConfig{Name: "Unavailable", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, Health: "unavailable"}
	if err := s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateProviderHealth(provider.ID, "unavailable", "test outage", time.Time{}); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, overrideProbeProvider{})
	if _, err := db.Exec(`INSERT INTO subtitle_candidates (verified_media_file_id,provider_id,provider_candidate_id,language,kind,hearing_impaired,title,year,score,confidence,rejected,rejection_reason) VALUES (?,?,'probe-en','en','full',0,'Movie',2020,80,'high',0,'')`, mediaID, provider.ID); err != nil {
		t.Fatal(err)
	}
	var candidateID int64
	if err := db.QueryRow(`SELECT id FROM subtitle_candidates WHERE provider_candidate_id='probe-en'`).Scan(&candidateID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DownloadWithOverride(context.Background(), mediaID, candidateID, true, "operator"); err != ErrProviderDown {
		t.Fatalf("override must reject ineligible provider before download, got %v", err)
	}
}

func TestClaimedOperationLoadsProviderHistory(t *testing.T) {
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
	p1 := ProviderConfig{Name: "One", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	p2 := ProviderConfig{Name: "Two", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := r.UpsertProvider(&p1); err != nil {
		t.Fatal(err)
	}
	if err := r.UpsertProvider(&p2); err != nil {
		t.Fatal(err)
	}
	op := &Operation{VerifiedMediaFileID: mediaID, ProviderID: p1.ID, ProviderHistory: []int64{p1.ID}, Action: "search", IdempotencyKey: "history-claim"}
	if err := r.CreateOperation(op); err != nil {
		t.Fatal(err)
	}
	// Fresh claim simulates a restarted worker: history must be loaded from the row.
	claimed, err := r.ClaimDueOperation(time.Now().UTC())
	if err != nil || claimed == nil {
		t.Fatalf("claim=%#v err=%v", claimed, err)
	}
	if len(claimed.ProviderHistory) != 1 || claimed.ProviderHistory[0] != p1.ID {
		t.Fatalf("claimed operation lost provider history: %#v", claimed.ProviderHistory)
	}
	s := NewService(r)
	s.AttachProvider(p1.ID, overrideProbeProvider{})
	s.AttachProvider(p2.ID, overrideProbeProvider{})
	provider, gotID, err := s.providerForOperation(claimed)
	if err != nil || provider == nil || gotID != p2.ID {
		t.Fatalf("restart failover must skip persisted provider, got id=%d err=%v", gotID, err)
	}
}

func TestMultiEpisodeIdentityRejectsConflict(t *testing.T) {
	media := Media{Title: "Show", Year: 2024, Episodes: []EpisodeRef{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}}}
	match := Match(MatchInput{Candidate: Candidate{Language: "en", Kind: TrackFull, Title: "Show", Year: 2024, Season: 1, Episode: 3}, Media: media, Wanted: Variant{Language: "en", Kind: TrackFull}})
	if !match.Rejected {
		t.Fatalf("candidate for episode not in the persisted set must be rejected: %#v", match)
	}
	ok := Match(MatchInput{Candidate: Candidate{Language: "en", Kind: TrackFull, Title: "Show", Year: 2024, Season: 1, Episode: 2, ReleaseName: "Show"}, Media: media, Wanted: Variant{Language: "en", Kind: TrackFull}})
	if !ok.Rejected {
		t.Fatalf("single-episode evidence must not satisfy a multi-episode file: %#v", ok)
	}
}

func TestOutboxLeavesEventPendingWithoutConsumer(t *testing.T) {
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
	if err := createImportedEvent(r, mediaID); err != nil {
		t.Fatal(err)
	}
	if err := s.DispatchOutbox(); err != nil {
		t.Fatal(err)
	}
	pending, err := r.PendingEvents(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("unconsumed event must remain pending for durable delivery, got %d", len(pending))
	}
	s.RegisterEventHandler("subtitle.imported", func(SubtitleEvent) error { return nil })
	if err := s.DispatchOutbox(); err != nil {
		t.Fatal(err)
	}
	pending, err = r.PendingEvents(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("consumed event must be published, got %d pending", len(pending))
	}
}

func TestOutboxRetriesAfterConsumerFailure(t *testing.T) {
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
	s.RegisterEventHandler("subtitle.imported", func(SubtitleEvent) error { return fmt.Errorf("consumer unavailable") })
	if err := createImportedEvent(r, mediaID); err != nil {
		t.Fatal(err)
	}
	if err := s.DispatchOutbox(); err == nil {
		t.Fatal("consumer failure must leave event pending")
	}
	pending, err := r.PendingEvents(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("failed consumer must not acknowledge event, got %d pending", len(pending))
	}
}

func TestStagedPublicationRecoveryRetriesInterruptedRename(t *testing.T) {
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
	content := []byte("1\n00:00:00,000 --> 00:00:01,000\nSubtitle\n")
	stagedPath := filepath.Join(dir, ".subtitle-orphan")
	finalPath := filepath.Join(dir, "Movie.en.full.srt")
	if err := os.WriteFile(stagedPath, content, 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.JournalPublication(PendingPublication{VerifiedMediaFileID: mediaID, StagedPath: stagedPath, FinalPath: finalPath, Language: "en", Kind: TrackFull, Digest: fmt.Sprintf("%x", sha256.Sum256(content))}); err != nil {
		t.Fatal(err)
	}
	if err := s.recoverPublications(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(finalPath); err != nil {
		t.Fatalf("interrupted rename must be retried to the final path: %v", err)
	}
	tracked, err := r.TrackedByPath(finalPath)
	if err != nil {
		t.Fatal(err)
	}
	if !tracked {
		t.Fatal("recovered publication must have provenance")
	}
	pending, err := r.PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("journal must be cleared after recovery, got %d", len(pending))
	}
}

func TestPublicationRecoveryPreservesFinalAfterMediaReplacement(t *testing.T) {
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
	content := []byte("1\n00:00:00,000 --> 00:00:01,000\nSubtitle\n")
	finalPath := filepath.Join(dir, "Movie.en.full.srt")
	if err := os.WriteFile(finalPath, content, 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.JournalPublication(PendingPublication{VerifiedMediaFileID: mediaID, FinalPath: finalPath, Language: "en", Kind: TrackFull, Digest: fmt.Sprintf("%x", sha256.Sum256(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE fulfillment_verified_media_files SET content_digest='replacement' WHERE id=?`, mediaID); err != nil {
		t.Fatal(err)
	}
	if err := s.recoverPublications(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(finalPath); err != nil {
		t.Fatalf("recovery must preserve final subtitle until it can prove ownership: %v", err)
	}
	pending, err := r.PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("stale journal must be cleared, got %d rows", len(pending))
	}
}

func TestRemovalQueuesLeasedOperation(t *testing.T) {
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
	path := filepath.Join(dir, "Movie.en.full.srt")
	if err := os.WriteFile(path, []byte("sub"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO subtitle_files (verified_media_file_id,language,kind,hearing_impaired,path,digest,format,source) VALUES (?,?,?,0,?,?,?,?)`, mediaID, "en", TrackFull, path, "digest", "srt", "provider"); err != nil {
		t.Fatal(err)
	}
	var fileID int64
	if err := db.QueryRow(`SELECT id FROM subtitle_files WHERE path=?`, path).Scan(&fileID); err != nil {
		t.Fatal(err)
	}
	if err := r.RemoveImported(fileID, "operator"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("queued removal must not delete before a worker lease: %v", err)
	}
	operations, err := r.ListOperations(mediaID)
	if err != nil || len(operations) != 1 || operations[0].State != OperationPending {
		t.Fatalf("expected pending removal operation, operations=%#v err=%v", operations, err)
	}
}

func TestProfileReassignmentPreservesWantedHistory(t *testing.T) {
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
	_, movieID, profileID := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	target := SubtitleProfile{Name: "Target", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}, EmbeddedPolicy: EmbeddedAllowed}
	if err := r.CreateProfile(&target); err != nil {
		t.Fatal(err)
	}
	if err := r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: profileID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteProfileReassign(profileID, target.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM subtitle_wanted WHERE profile_id IS NULL`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Fatal("reassignment must preserve historical wanted evidence")
	}
}

func TestRemovalRecordsDurableOperation(t *testing.T) {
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
	if err := r.RemoveImported(fileID, "operator"); err != nil {
		t.Fatal(err)
	}
	var action, state string
	if err := db.QueryRow(`SELECT action,state FROM subtitle_operations WHERE subtitle_file_id=?`, fileID).Scan(&action, &state); err != nil {
		t.Fatal(err)
	}
	if action != "remove" || state != "pending" {
		t.Fatalf("removal operation not recorded durably: action=%q state=%q", action, state)
	}
}

func TestEmbeddedProbeWritesInventoryPerVersion(t *testing.T) {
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
	s.SetProbe(fakeProbe{result: ProbeResult{Tracks: []EmbeddedTrack{{Language: "en", Kind: TrackFull, StreamIndex: 1}}}})
	if err := s.SyncEmbeddedTracks(mediaID); err != nil {
		t.Fatal(err)
	}
	media, err := r.Media(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(media.EmbeddedTracks) != 1 || media.EmbeddedTracks[0].Language != "en" {
		t.Fatalf("probe inventory not persisted: %#v", media.EmbeddedTracks)
	}
}
