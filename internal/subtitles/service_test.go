package subtitles

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

func TestManualOverrideIsBlockedOnlyByHardFiltersAndRecordsScope(t *testing.T) {
	media := Media{Title: "Movie", Year: 2020, Path: "/library/Movie 2020 BluRay.mkv"}
	wanted := Variant{Language: "en", Kind: TrackFull}
	strong := Match(MatchInput{Candidate: Candidate{Language: "en", Kind: TrackFull, Title: "Movie", Year: 2020, ReleaseName: "Movie 2020 BluRay"}, Media: media, Wanted: wanted})
	if strong.Confidence != "high" || strong.Rejected {
		t.Fatalf("expected strong high-confidence match, got %#v", strong)
	}

	bareIdentity := Match(MatchInput{Candidate: Candidate{Language: "en", Kind: TrackFull, Title: "Movie"}, Media: media, Wanted: wanted})
	if !bareIdentity.Rejected || bareIdentity.Confidence == "high" {
		t.Fatalf("an unconfirmed identity must not download automatically, got %#v", bareIdentity)
	}
	if HardFiltered(bareIdentity) {
		t.Fatal("an unconfirmed identity must still be manually downloadable")
	}

	hardConflict := Match(MatchInput{Candidate: Candidate{Language: "fr", Kind: TrackFull, Title: "Movie", Year: 2020}, Media: media, Wanted: wanted})
	if !hardConflict.Rejected || !HardFiltered(hardConflict) {
		t.Fatal("expected language conflict rejection")
	}

	noIdentity := Match(MatchInput{Candidate: Candidate{Language: "en", Kind: TrackFull}, Media: Media{}, Wanted: wanted})
	if HardFiltered(noIdentity) {
		t.Fatal("unknown identity must stay available for a manual override")
	}

	e := OverrideEvidence{Actor: "operator", Candidate: bareIdentity.Candidate, Reasons: bareIdentity.Reasons, Scope: "current-media-version-and-requested-variant"}
	b, _ := json.Marshal(e)
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got["scope"] == nil || got["candidate"] == nil || got["reasons"] == nil || got["actor"] == nil {
		t.Fatalf("override evidence incomplete: %v", got)
	}
}

type overrideProbeProvider struct {
	downloadErr error
}

func (overrideProbeProvider) Name() string { return "probe" }
func (overrideProbeProvider) Health(context.Context) ProviderHealth {
	return ProviderHealth{Healthy: true}
}
func (overrideProbeProvider) Search(context.Context, SearchRequest) ([]Candidate, error) {
	return nil, nil
}
func (p overrideProbeProvider) Download(context.Context, Candidate) ([]byte, error) {
	if p.downloadErr != nil {
		return nil, p.downloadErr
	}
	return []byte("1\n00:00:00,000 --> 00:00:01,000\nSubtitle\n"), nil
}

func seedOverrideMedia(t *testing.T, db *database.DB, mediaPath string) (int64, int64, int) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO movies (tmdb_id,title,year) VALUES (501,'Movie',2020)`); err != nil {
		t.Fatal(err)
	}
	var movieID int64
	if err := db.QueryRow(`SELECT id FROM movies WHERE tmdb_id=501`).Scan(&movieID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO fulfillment_intents (media_type,external_key,title,year,state,created_at,updated_at) VALUES ('movie','tmdb:501','Movie',2020,'intent_fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err := db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key='tmdb:501'`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,path,size_bytes,kind,verified_at,content_digest) VALUES (?,?,0,'movie','2026-01-01T00:00:00Z','version-a')`, intentID, mediaPath); err != nil {
		t.Fatal(err)
	}
	var mediaID int64
	if err := db.QueryRow(`SELECT id FROM fulfillment_verified_media_files WHERE intent_id=?`, intentID).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	r := NewRepository(db.DB)
	p := SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}, EmbeddedPolicy: EmbeddedAllowed}
	if err := r.CreateProfile(&p); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO subtitle_wanted (verified_media_file_id,profile_id,profile_revision,language,kind,hearing_impaired,state,source,reason_code,explanation) VALUES (?,?,?,'en','full',0,'wanted','','wanted','wanted')`, mediaID, p.ID, p.Revision); err != nil {
		t.Fatal(err)
	}
	return mediaID, movieID, p.ID
}

func seedOverrideCandidate(t *testing.T, db *database.DB, mediaID, providerID int64) int64 {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO subtitle_candidates (verified_media_file_id,provider_id,provider_candidate_id,language,kind,hearing_impaired,title,year,season,episode,media_hash,release_name,release_group,runtime_seconds,download_count,rating,evidence,score,confidence,rejected,rejection_reason) VALUES (?,?,'probe-1','en','full',0,'Movie',2020,0,0,'','','',0,0,0,'{}',0,'medium',0,'')`, mediaID, providerID); err != nil {
		t.Fatal(err)
	}
	var candidateID int64
	if err := db.QueryRow(`SELECT id FROM subtitle_candidates WHERE provider_candidate_id='probe-1'`).Scan(&candidateID); err != nil {
		t.Fatal(err)
	}
	return candidateID
}

func TestManualOverridePersistsEvidenceOnlyAfterSuccessfulImport(t *testing.T) {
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
	candidateID := seedOverrideCandidate(t, db, mediaID, provider.ID)

	path, err := s.DownloadWithOverride(context.Background(), mediaID, candidateID, true, "operator")
	if err != nil {
		t.Fatalf("override download failed: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	ops, err := r.ListOperations(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 {
		t.Fatalf("expected exactly one operation, got %d", len(ops))
	}
	op := ops[0]
	if op.Action != "download" || op.State != OperationSucceeded {
		t.Fatalf("expected succeeded download audit op, got %#v", op)
	}
	var evidence OverrideEvidence
	if err := json.Unmarshal([]byte(op.OverrideEvidence), &evidence); err != nil {
		t.Fatal(err)
	}
	if evidence.Actor != "operator" || evidence.Candidate.ID != candidateID || evidence.Scope == "" || len(evidence.Reasons) == 0 {
		t.Fatalf("override evidence incomplete: %#v", evidence)
	}
	due, err := r.ClaimDueOperation(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if due != nil {
		t.Fatalf("scheduler must not claim the audit operation, got %#v", due)
	}
}

func TestManualOverrideProviderFailureRecordsNoEvidence(t *testing.T) {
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
	s.AttachProvider(provider.ID, overrideProbeProvider{downloadErr: errors.New("provider down")})
	candidateID := seedOverrideCandidate(t, db, mediaID, provider.ID)

	if _, err := s.DownloadWithOverride(context.Background(), mediaID, candidateID, true, "operator"); err == nil {
		t.Fatal("expected provider failure")
	}
	ops, err := r.ListOperations(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 0 {
		t.Fatalf("provider failure must record no override evidence, got %d ops", len(ops))
	}
}

func TestStageSubtitleCreatesRecoverableStagedFile(t *testing.T) {
	dir := t.TempDir()
	media := filepath.Join(dir, "movie.mkv")
	if err := os.WriteFile(media, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	staged, dest, cleanup, err := StageSubtitle(media, "en", TrackFull, []byte("1\n00:00:00,000 --> 00:00:01,000\nHello\n"))
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if staged == dest {
		t.Fatal("staging must not equal final path")
	}
	if _, err := os.Stat(staged); err != nil {
		t.Fatal(err)
	}
	cleanup()
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatalf("staged file remains after cleanup: %v", err)
	}
}

func TestPublicationRecoveryCompletesInterruptedImport(t *testing.T) {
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
	mediaID, _, profileID := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	s := NewService(r)

	content := []byte("1\n00:00:00,000 --> 00:00:01,000\nSubtitle\n")
	finalPath := subtitleDestination(mediaPath, "en", TrackFull, "srt")
	if err := os.WriteFile(finalPath, content, 0600); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(content))
	if err := r.JournalPublication(PendingPublication{VerifiedMediaFileID: mediaID, ProviderID: 0, CandidateID: 0, Language: "en", Kind: TrackFull, HearingImpaired: false, FinalPath: finalPath, Digest: digest}); err != nil {
		t.Fatal(err)
	}
	if err := s.recoverPublications(); err != nil {
		t.Fatal(err)
	}
	tracked, err := r.TrackedByPath(finalPath)
	if err != nil {
		t.Fatal(err)
	}
	if !tracked {
		t.Fatal("recovery must complete provenance for the interrupted publication")
	}
	var state string
	if err := db.QueryRow(`SELECT state FROM subtitle_wanted WHERE verified_media_file_id=? AND language='en' AND kind='full'`, mediaID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "satisfied" {
		t.Fatalf("wanted state must be satisfied after recovery, got %q", state)
	}
	pending, err := r.PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("journal must be cleared after recovery, got %d pending", len(pending))
	}
	_ = profileID
}

func TestPublicationRecoveryRollsBackMissingFinalFile(t *testing.T) {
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
	finalPath := subtitleDestination(mediaPath, "en", TrackFull, "srt")
	if err := r.JournalPublication(PendingPublication{VerifiedMediaFileID: mediaID, ProviderID: 0, CandidateID: 0, Language: "en", Kind: TrackFull, HearingImpaired: false, FinalPath: finalPath, Digest: "deadbeef"}); err != nil {
		t.Fatal(err)
	}
	if err := s.recoverPublications(); err != nil {
		t.Fatal(err)
	}
	tracked, err := r.TrackedByPath(finalPath)
	if err != nil {
		t.Fatal(err)
	}
	if tracked {
		t.Fatal("missing final file must not leave a tracked row")
	}
	pending, err := r.PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("journal must be cleared on rollback, got %d pending", len(pending))
	}
}

func TestRecordImportedPublishedAtomicOnDigestMismatch(t *testing.T) {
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
	media := Media{VerifiedMediaID: mediaID, Path: mediaPath, Digest: "version-b"}
	variant := Variant{Language: "en", Kind: TrackFull}
	err = r.RecordImportedPublished(media, 0, Candidate{}, variant, subtitleDestination(mediaPath, "en", TrackFull, "srt"), []byte("x"))
	if !errors.Is(err, ErrMediaReplaced) {
		t.Fatalf("expected ErrMediaReplaced, got %v", err)
	}
	var files int
	if err := db.QueryRow(`SELECT COUNT(*) FROM subtitle_files WHERE verified_media_file_id=?`, mediaID).Scan(&files); err != nil {
		t.Fatal(err)
	}
	if files != 0 {
		t.Fatalf("digest mismatch must roll back subtitle_files, got %d", files)
	}
	var wanted int
	if err := db.QueryRow(`SELECT COUNT(*) FROM subtitle_wanted WHERE verified_media_file_id=? AND state='satisfied'`, mediaID).Scan(&wanted); err != nil {
		t.Fatal(err)
	}
	if wanted != 0 {
		t.Fatalf("digest mismatch must roll back wanted updates, got %d", wanted)
	}
	var events int
	if err := db.QueryRow(`SELECT COUNT(*) FROM subtitle_events WHERE verified_media_file_id=?`, mediaID).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != 0 {
		t.Fatalf("digest mismatch must roll back events, got %d", events)
	}
}

func TestRecordImportedPublishedPathAssertion(t *testing.T) {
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
	media := Media{VerifiedMediaID: mediaID, Path: filepath.Join(dir, "other.mkv"), Digest: "version-a"}
	err = r.RecordImportedPublished(media, 0, Candidate{}, Variant{Language: "en", Kind: TrackFull}, subtitleDestination(mediaPath, "en", TrackFull, "srt"), []byte("x"))
	if !errors.Is(err, ErrMediaReplaced) {
		t.Fatalf("expected ErrMediaReplaced for path mismatch, got %v", err)
	}
}

func TestImportDestinationCollisionRejectsDifferentContent(t *testing.T) {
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
	media := Media{VerifiedMediaID: mediaID, Path: mediaPath, Digest: "version-a"}
	variant := Variant{Language: "en", Kind: TrackFull}
	content := []byte("1\n00:00:00,000 --> 00:00:01,000\nSubtitle\n")
	finalPath := subtitleDestination(mediaPath, "en", TrackFull, "srt")
	if err := os.WriteFile(finalPath, []byte("different content"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Import(media, 0, Candidate{}, variant, content); err == nil {
		t.Fatal("destination collision must reject different content")
	}
	if err := os.WriteFile(finalPath, content, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Import(media, 0, Candidate{}, variant, content); err != nil {
		t.Fatalf("idempotent re-import of identical content must succeed: %v", err)
	}
}

func TestProviderFailoverPersistsHistoryAndSkipsSeenProviders(t *testing.T) {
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
	p1 := ProviderConfig{Name: "One", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	p2 := ProviderConfig{Name: "Two", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := s.SaveProvider(&p1); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveProvider(&p2); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(p1.ID, overrideProbeProvider{})
	s.AttachProvider(p2.ID, overrideProbeProvider{})
	op := &Operation{VerifiedMediaFileID: mediaID, ProviderID: p1.ID, Action: "search", IdempotencyKey: "provider-failover"}
	provider, gotID, err := s.providerForOperation(op)
	if err != nil || provider == nil || gotID != p1.ID {
		t.Fatalf("first provider=%v id=%d err=%v", provider, gotID, err)
	}
	if err := r.CreateOperation(op); err != nil {
		t.Fatal(err)
	}
	operations, err := r.ListOperations(mediaID)
	if err != nil || len(operations) != 1 || len(operations[0].ProviderHistory) != 1 {
		t.Fatalf("persisted history=%#v err=%v", operations, err)
	}
	provider, gotID, err = s.providerForOperation(op)
	if err != nil || provider == nil || gotID != p2.ID {
		t.Fatalf("failover provider=%v id=%d err=%v history=%v", provider, gotID, err, op.ProviderHistory)
	}
	if len(op.ProviderHistory) != 2 || op.ProviderHistory[0] != p1.ID || op.ProviderHistory[1] != p2.ID {
		t.Fatalf("history=%v", op.ProviderHistory)
	}
}

func TestProcessDueIsolatesPoisonedOperation(t *testing.T) {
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
	op1 := &Operation{VerifiedMediaFileID: mediaID, Action: "download", IdempotencyKey: "poisoned", State: OperationPending}
	op2 := &Operation{VerifiedMediaFileID: mediaID, Action: "download", IdempotencyKey: "healthy", State: OperationPending}
	if err := r.CreateOperation(op1); err != nil {
		t.Fatal(err)
	}
	if err := r.CreateOperation(op2); err != nil {
		t.Fatal(err)
	}
	trigger := fmt.Sprintf(`CREATE TRIGGER poison_finish BEFORE UPDATE OF state ON subtitle_operations WHEN OLD.id=%d AND OLD.state='running' AND NEW.state!='running' BEGIN SELECT RAISE(ABORT,'poisoned operation'); END`, op1.ID)
	if _, err := db.Exec(trigger); err != nil {
		t.Fatal(err)
	}
	if err := s.ProcessDue(context.Background()); err == nil {
		t.Fatal("expected poisoned operation error")
	}
	var state string
	if err := db.QueryRow(`SELECT state FROM subtitle_operations WHERE id=?`, op2.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	var attempts int
	if err := db.QueryRow(`SELECT attempt_count FROM subtitle_operations WHERE id=?`, op2.ID).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if state != string(OperationPending) || attempts != 1 {
		t.Fatalf("unrelated operation was not processed, state=%q attempts=%d", state, attempts)
	}
}

func TestLeasedOperationRejectsStaleWorkerAndRecoversExpiredLease(t *testing.T) {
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
	op := &Operation{VerifiedMediaFileID: mediaID, Action: "download", IdempotencyKey: "lease-stale"}
	if err := r.CreateOperation(op); err != nil {
		t.Fatal(err)
	}
	claimed, err := r.ClaimDueOperation(time.Now().UTC())
	if err != nil || claimed == nil {
		t.Fatalf("claim=%#v err=%v", claimed, err)
	}
	if _, err := db.Exec(`UPDATE subtitle_operations SET lease_owner='other-worker' WHERE id=?`, claimed.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.FinishOperation(claimed, nil, time.Now().UTC()); err == nil {
		t.Fatal("stale worker must receive lease-lost error")
	}
	var state string
	if err := db.QueryRow(`SELECT state FROM subtitle_operations WHERE id=?`, claimed.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != string(OperationRunning) {
		t.Fatalf("stale worker changed state to %q", state)
	}
	if _, err := db.Exec(`UPDATE subtitle_operations SET lease_until=? WHERE id=?`, time.Now().UTC().Add(-time.Minute).Format(time.RFC3339), claimed.ID); err != nil {
		t.Fatal(err)
	}
	reclaimed, err := r.ClaimDueOperation(time.Now().UTC())
	if err != nil || reclaimed == nil || reclaimed.ID != claimed.ID {
		t.Fatalf("reclaim=%#v err=%v", reclaimed, err)
	}
}

func TestRetryAfterAtAttemptLimitTerminatesOperation(t *testing.T) {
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
	op := &Operation{VerifiedMediaFileID: mediaID, Action: "download", IdempotencyKey: "retry-limit", MaxAttempts: 1}
	if err := r.CreateOperation(op); err != nil {
		t.Fatal(err)
	}
	claimed, err := r.ClaimDueOperation(time.Now().UTC())
	if err != nil || claimed == nil {
		t.Fatalf("claim=%#v err=%v", claimed, err)
	}
	now := time.Now().UTC()
	if err := r.FinishOperation(claimed, &RetryAfterError{Cause: errors.New("limited"), RetryAfter: now.Add(48 * time.Hour)}, now); err != nil {
		t.Fatal(err)
	}
	var state, next string
	if err := db.QueryRow(`SELECT state,next_action_at FROM subtitle_operations WHERE id=?`, claimed.ID).Scan(&state, &next); err != nil {
		t.Fatal(err)
	}
	if state != string(OperationFailed) {
		t.Fatalf("retry-at-limit state=%q next=%q", state, next)
	}
	when, err := time.Parse(time.RFC3339, next)
	if err != nil || when.After(now.Add(24*time.Hour)) {
		t.Fatalf("retry-after was not bounded: next=%q err=%v", next, err)
	}
}

func TestMissingProviderPersistsRetryableSearchWork(t *testing.T) {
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
	mediaID, movieID, profileID := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	if err := r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: profileID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	s := NewService(r)
	var intentID int64
	if err := db.QueryRow(`SELECT intent_id FROM fulfillment_verified_media_files WHERE id=?`, mediaID).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if err := s.EvaluateIntent(intentID); err != nil {
		t.Fatal(err)
	}
	ops, err := r.ListOperations(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 || ops[0].Action != "search" || ops[0].State != OperationPending || ops[0].ProviderID != 0 {
		t.Fatalf("missing-provider work=%#v", ops)
	}
}

func TestDeleteProfileRequiresReassignmentWhenAssigned(t *testing.T) {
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
	if err := r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: profileID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteProfile(profileID); !errors.Is(err, ErrProfileInUse) {
		t.Fatalf("expected ErrProfileInUse, got %v", err)
	}
	if _, err := r.GetProfile(profileID); err != nil {
		t.Fatalf("assigned profile must survive failed delete: %v", err)
	}
}

func TestDeleteProfileReassignsOwnersAndPreservesDesiredState(t *testing.T) {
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
	mediaID, movieID, profileID := seedOverrideMedia(t, db, mediaPath)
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
	assignment, err := r.Assignment("movie", movieID)
	if err != nil || assignment == nil || assignment.ProfileID != target.ID {
		t.Fatalf("reassigned assignment=%#v err=%v", assignment, err)
	}
	if _, err := r.GetProfile(profileID); err == nil {
		t.Fatal("old profile must be deleted")
	}
	ops, err := r.ListOperations(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 || !strings.HasPrefix(ops[0].IdempotencyKey, "subtitle-reconcile:") {
		t.Fatalf("expected reconcile work after reassignment, got %#v", ops)
	}
}

func TestSetAssignmentMonitoredReturnsNotFound(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	r := NewRepository(db.DB)
	if err := r.SetAssignmentMonitored("movie", 999, false); !errors.Is(err, ErrAssignmentNotFound) {
		t.Fatalf("expected ErrAssignmentNotFound, got %v", err)
	}
}

func TestMonitoringChangeCancelsWorkAndEnqueuesReconcileDurably(t *testing.T) {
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
	mediaID, movieID, profileID := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	if err := r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: profileID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	if err := r.CreateOperation(&Operation{VerifiedMediaFileID: mediaID, Action: "search", State: OperationPending, IdempotencyKey: "monitor-cancel"}); err != nil {
		t.Fatal(err)
	}
	if err := r.SetAssignmentMonitored("movie", movieID, false); err != nil {
		t.Fatal(err)
	}
	ops, err := r.ListOperations(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 || ops[0].State != OperationCancelled {
		t.Fatalf("unmonitoring must cancel pending work, got %#v", ops)
	}
	if err := r.SetAssignmentMonitored("movie", movieID, true); err != nil {
		t.Fatal(err)
	}
	ops, err = r.ListOperations(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	foundReconcile := false
	for _, op := range ops {
		if strings.HasPrefix(op.IdempotencyKey, "subtitle-reconcile:") && op.State == OperationPending {
			foundReconcile = true
		}
	}
	if !foundReconcile {
		t.Fatalf("re-monitoring must enqueue reconcile work, got %#v", ops)
	}
}

func TestProfileUpdateEnqueuesDurableReconcileWork(t *testing.T) {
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
	mediaID, movieID, profileID := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	if err := r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: profileID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	p, err := r.GetProfile(profileID)
	if err != nil {
		t.Fatal(err)
	}
	p.Name = "Updated"
	if err := r.UpdateProfile(p); err != nil {
		t.Fatal(err)
	}
	ops, err := r.ListOperations(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 || !strings.HasPrefix(ops[0].IdempotencyKey, "subtitle-reconcile:") {
		t.Fatalf("profile update must enqueue reconcile work, got %#v", ops)
	}
	s := NewService(r)
	if err := s.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	ops, err = r.ListOperations(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	foundSearch := false
	for _, op := range ops {
		if strings.HasPrefix(op.IdempotencyKey, "subtitle-search:") && op.State == OperationPending {
			foundSearch = true
		}
	}
	if !foundSearch {
		t.Fatalf("reconcile must enqueue variant search work, got %#v", ops)
	}
}

type recordingProvider struct {
	search func()
}

func (recordingProvider) Name() string                          { return "rec" }
func (recordingProvider) Health(context.Context) ProviderHealth { return ProviderHealth{Healthy: true} }
func (p recordingProvider) Search(context.Context, SearchRequest) ([]Candidate, error) {
	if p.search != nil {
		p.search()
	}
	return nil, nil
}
func (recordingProvider) Download(context.Context, Candidate) ([]byte, error) { return nil, nil }

func TestManualSearchEnforcesPersistedProviderEligibility(t *testing.T) {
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
	mediaID, _, profileID := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	s := NewService(r)
	provider := ProviderConfig{Name: "Probe", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateProviderHealth(provider.ID, "auth_failed", "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	called := false
	s.AttachProvider(provider.ID, recordingProvider{search: func() { called = true }})
	if _, err := s.Search(context.Background(), mediaID, provider.ID, profileID); !errors.Is(err, ErrProviderDown) {
		t.Fatalf("expected ErrProviderDown for auth-failed provider, got %v", err)
	}
	if called {
		t.Fatal("ineligible provider must not be called")
	}
}

func TestCandidateListExposesScoreConfidenceRejectionAndEvidence(t *testing.T) {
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
	provider := ProviderConfig{Name: "Probe", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := r.UpsertProvider(&provider); err != nil {
		t.Fatal(err)
	}
	c := Candidate{VerifiedMediaID: mediaID, ProviderRecordID: provider.ID, ProviderID: "probe-1", Language: "en", Kind: TrackFull, Title: "Movie", Year: 2020}
	result := MatchResult{Candidate: c, Score: 45, Confidence: "low", Rejected: true, Reasons: []string{"confidence below automatic threshold", "title evidence matches"}}
	if err := r.SaveCandidate(&c, result); err != nil {
		t.Fatal(err)
	}
	candidates, err := r.ListCandidates(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 {
		t.Fatalf("candidates=%#v", candidates)
	}
	got := candidates[0]
	if got.Score != 45 || got.Confidence != "low" || !got.Rejected || len(got.RejectionReasons) != 2 || got.Evidence == "" {
		t.Fatalf("candidate evidence missing: %#v", got)
	}
}
