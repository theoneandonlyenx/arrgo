package fulfillment

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"

	_ "github.com/mattn/go-sqlite3"
)

var testClock = time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)

type testDB struct {
	path string
	db   *database.DB
}

func newTestDB(t *testing.T) *testDB {
	t.Helper()
	td := &testDB{path: filepath.Join(t.TempDir(), "test.db")}
	db, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	td.db = db
	t.Cleanup(func() { db.Close() })
	return td
}

func newIntent(mediaType MediaType, key string) *Intent {
	now := testClock
	return &Intent{
		MediaType:        mediaType,
		ExternalKey:      key,
		Title:            "Test Movie",
		Year:             2026,
		Monitored:        true,
		QualityProfileID: 1,
		RootFolderPath:   "/media/movies",
		State:            IntentWanted,
		Reason:           ReasonIntentCreated,
		PolicyVersion:    1,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
}

func mustCreateIntent(t *testing.T, repo *Repository, i *Intent) *Intent {
	t.Helper()
	if err := repo.CreateIntent(i); err != nil {
		t.Fatalf("create intent: %v", err)
	}
	return i
}

func mustCreateReconciliationAttempt(t *testing.T, repo *Repository, key string, state AttemptState, hash string) *DownloadAttempt {
	t.Helper()
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, key))
	attempt := &DownloadAttempt{
		IntentID:       intent.ID,
		AttemptNumber:  1,
		InfoHash:       hash,
		State:          state,
		Reason:         ReasonAttemptAddSucceeded,
		DownloaderHash: hash,
		PolicyVersion:  1,
	}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	return attempt
}

func TestRepositoryIntentRoundTrip(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	created := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:1"))
	if created.ID == 0 {
		t.Fatal("expected an assigned id")
	}
	got, err := repo.GetIntent(created.ID)
	if err != nil {
		t.Fatalf("get intent: %v", err)
	}
	if *got != *created {
		t.Errorf("round-trip mismatch:\n got %+v\nwant %+v", got, created)
	}
	byKey, err := repo.GetIntentByExternalKey(MediaTypeMovie, "tmdb:1")
	if err != nil {
		t.Fatalf("get by external key: %v", err)
	}
	if byKey.ID != created.ID {
		t.Errorf("external-key lookup returned id %d, want %d", byKey.ID, created.ID)
	}
}

func TestRepositoryIntentDuplicateAndMissing(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:1"))
	dup := newIntent(MediaTypeMovie, "tmdb:1")
	if err := repo.CreateIntent(dup); !errors.Is(err, ErrDuplicate) {
		t.Errorf("duplicate intent: got %v, want ErrDuplicate", err)
	}
	if _, err := repo.GetIntent(99999); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing intent: got %v, want ErrNotFound", err)
	}
	// Same external key under a different media type is a different intent.
	other := newIntent(MediaTypeShow, "tmdb:1")
	if err := repo.CreateIntent(other); err != nil {
		t.Errorf("show intent with same external key must be allowed: %v", err)
	}
}

func TestRepositoryLegacyAdoptionShape(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	i := newIntent(MediaTypeMovie, "tmdb:7")
	i.LegacyDownloadID = "deadbeef"
	i.LegacyHasFile = true
	mustCreateIntent(t, repo, i)
	got, err := repo.GetIntent(i.ID)
	if err != nil {
		t.Fatalf("get intent: %v", err)
	}
	if got.LegacyDownloadID != "deadbeef" || !got.LegacyHasFile {
		t.Errorf("legacy adoption fields lost: %+v", got)
	}
}

func TestRepositoryCanonicalBackfillPersistsLegacyBase32Hashes(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:canonical-backfill"))
	hexHash := "0123456789abcdef0123456789abcdef01234567"
	base32Hash := "AERUKZ4JVPG66AJDIVTYTK6N54ASGRLH"
	if _, err := td.db.Exec(`INSERT INTO fulfillment_download_attempts
		(intent_id, attempt_number, info_hash, downloader_hash, state, reason, policy_version)
		VALUES (?, 1, ?, ?, 'attempt.failed', 'attempt_failed_health', 1)`, intent.ID, base32Hash, base32Hash); err != nil {
		t.Fatal(err)
	}
	if _, err := td.db.Exec(`INSERT INTO fulfillment_candidate_reservoir
		(intent_id, info_hash, title, indexers, sources, raw, policy_evidence, accepted, reject_reason, score, rank, policy_version, first_seen_at, last_seen_at)
		VALUES (?, ?, '', '[]', '[]', '', '{}', 1, '', 0, 1, 1, ?, ?)`, intent.ID, base32Hash, fmtTime(testClock), fmtTime(testClock)); err != nil {
		t.Fatal(err)
	}
	if _, err := td.db.Exec(`INSERT INTO fulfillment_release_blacklists
		(intent_id, canonical_hash, originating_attempt_id, classification_reason, actor, created_at)
		VALUES (?, ?, 1, 'zero_progress', 'system', ?)`, intent.ID, base32Hash, fmtTime(testClock)); err != nil {
		t.Fatal(err)
	}
	if err := td.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatal(err)
	}
	td.db = reopened
	repo = NewRepository(reopened.DB)
	if got, err := repo.GetAttempt(1); err != nil || got.InfoHash != hexHash || got.DownloaderHash != hexHash {
		t.Fatalf("attempt=%#v err=%v, want persisted canonical hashes", got, err)
	}
	if entries, err := repo.ListReservoirByIntent(intent.ID); err != nil || len(entries) != 1 || entries[0].InfoHash != hexHash {
		t.Fatalf("reservoir=%#v err=%v, want canonical row", entries, err)
	}
	if rule, err := repo.GetReleaseBlacklistByOriginatingAttempt(1); err != nil || rule.CanonicalHash != hexHash {
		t.Fatalf("blacklist=%#v err=%v, want canonical row", rule, err)
	}
}

func TestRepositoryCanonicalBackfillMergesCollidingEvidence(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:canonical-collision"))
	hexHash := "0123456789abcdef0123456789abcdef01234567"
	base32Hash := "AERUKZ4JVPG66AJDIVTYTK6N54ASGRLH"
	run := &SearchRun{IntentID: intent.ID, Trigger: TriggerAuto, Query: "collision", Indexers: []string{}, State: SearchCompleted, StartedAt: testClock}
	if err := repo.CreateSearchRun(run); err != nil {
		t.Fatal(err)
	}
	if _, err := td.db.Exec(`INSERT INTO fulfillment_release_candidates (search_run_id, info_hash, indexer, sources, title, accepted)
		VALUES (?, ?, 'canonical', '[]', 'canonical', 1), (?, ?, 'legacy', '[]', 'legacy', 1)`, run.ID, hexHash, run.ID, base32Hash); err != nil {
		t.Fatal(err)
	}
	var canonicalCandidateID, legacyCandidateID int64
	if err := td.db.QueryRow(`SELECT id FROM fulfillment_release_candidates WHERE search_run_id=? AND info_hash=?`, run.ID, hexHash).Scan(&canonicalCandidateID); err != nil {
		t.Fatal(err)
	}
	if err := td.db.QueryRow(`SELECT id FROM fulfillment_release_candidates WHERE search_run_id=? AND info_hash=?`, run.ID, base32Hash).Scan(&legacyCandidateID); err != nil {
		t.Fatal(err)
	}
	if _, err := td.db.Exec(`INSERT INTO fulfillment_download_attempts
		(intent_id, candidate_id, attempt_number, info_hash, downloader_hash, state, reason, policy_version)
		VALUES (?, ?, 1, ?, ?, 'attempt.failed', 'attempt_failed_health', 1), (?, ?, 2, ?, ?, 'attempt.failed', 'attempt_failed_health', 1)`,
		intent.ID, legacyCandidateID, base32Hash, base32Hash, intent.ID, canonicalCandidateID, hexHash, hexHash); err != nil {
		t.Fatal(err)
	}
	if _, err := td.db.Exec(`INSERT INTO fulfillment_candidate_reservoir
		(intent_id, info_hash, source_candidate_id, title, indexers, sources, raw, policy_evidence, accepted, reject_reason, score, rank, policy_version, first_seen_at, last_seen_at)
		VALUES (?, ?, ?, 'canonical', '[]', '[]', '', '{}', 1, '', 0, 1, 1, ?, ?), (?, ?, ?, 'legacy', '[]', '[]', '', '{}', 1, '', 0, 2, 1, ?, ?)`,
		intent.ID, hexHash, canonicalCandidateID, fmtTime(testClock.Add(time.Minute)), fmtTime(testClock.Add(time.Minute)),
		intent.ID, base32Hash, legacyCandidateID, fmtTime(testClock), fmtTime(testClock.Add(2*time.Minute))); err != nil {
		t.Fatal(err)
	}
	if _, err := td.db.Exec(`INSERT INTO fulfillment_release_blacklists
		(intent_id, canonical_hash, originating_attempt_id, classification_reason, actor, created_at)
		VALUES (?, ?, 1, 'zero_progress', 'system', ?), (?, ?, 2, 'zero_progress', 'system', ?)`,
		intent.ID, base32Hash, fmtTime(testClock), intent.ID, hexHash, fmtTime(testClock)); err != nil {
		t.Fatal(err)
	}
	if err := td.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatal(err)
	}
	td.db = reopened
	repo = NewRepository(reopened.DB)
	if candidates, err := repo.ListCandidatesBySearchRun(run.ID); err != nil || len(candidates) != 1 || candidates[0].ID != canonicalCandidateID {
		t.Fatalf("candidates=%#v err=%v, want preserved canonical candidate", candidates, err)
	}
	if attempts, err := repo.ListAttemptsByIntent(intent.ID); err != nil || len(attempts) != 2 || attempts[0].CandidateID != canonicalCandidateID || attempts[1].CandidateID != canonicalCandidateID {
		t.Fatalf("attempts=%#v err=%v, want preserved candidate references", attempts, err)
	}
	if entries, err := repo.ListReservoirByIntent(intent.ID); err != nil || len(entries) != 1 || !entries[0].FirstSeenAt.Equal(testClock) || !entries[0].LastSeenAt.Equal(testClock.Add(2*time.Minute)) {
		t.Fatalf("reservoir=%#v err=%v, want merged canonical evidence", entries, err)
	}
	var blacklists int
	if err := reopened.QueryRow(`SELECT count(*) FROM fulfillment_release_blacklists WHERE intent_id=? AND canonical_hash=?`, intent.ID, hexHash).Scan(&blacklists); err != nil || blacklists != 1 {
		t.Fatalf("blacklists=%d err=%v, want one canonical rule", blacklists, err)
	}
}

func TestRepositoryCanonicalBackfillSupersedesDuplicateActiveAttempts(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:canonical-active-collision"))
	hexHash := "0123456789abcdef0123456789abcdef01234567"
	base32Hash := "AERUKZ4JVPG66AJDIVTYTK6N54ASGRLH"
	if _, err := td.db.Exec(`INSERT INTO fulfillment_download_attempts
		(intent_id, attempt_number, info_hash, downloader_hash, state, reason, policy_version)
		VALUES (?, 1, ?, ?, 'attempt.active', 'attempt_observed_active', 1),
		       (?, 2, ?, ?, 'attempt.active', 'attempt_observed_active', 1)`,
		intent.ID, base32Hash, base32Hash, intent.ID, hexHash, hexHash); err != nil {
		t.Fatal(err)
	}
	if err := td.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatal(err)
	}
	td.db = reopened
	repo = NewRepository(reopened.DB)

	attempts, err := repo.ListAttemptsByIntent(intent.ID)
	if err != nil || len(attempts) != 2 {
		t.Fatalf("attempts=%#v err=%v", attempts, err)
	}
	if attempts[0].InfoHash != hexHash || attempts[0].State != AttemptActive {
		t.Fatalf("winner=%#v, want first attempt active with canonical hash", attempts[0])
	}
	if attempts[1].InfoHash != hexHash || attempts[1].State != AttemptSuperseded || attempts[1].Reason != ReasonAttemptSuperseded {
		t.Fatalf("duplicate=%#v, want superseded canonical duplicate", attempts[1])
	}
	transitions, err := repo.ListTransitionsByEntity(EntityAttempt, attempts[1].ID)
	if err != nil || len(transitions) != 1 || transitions[0].FromState != string(AttemptActive) || transitions[0].ToState != string(AttemptSuperseded) || transitions[0].Reason != ReasonAttemptSuperseded {
		t.Fatalf("transitions=%#v err=%v, want durable supersession audit", transitions, err)
	}
}

func TestRepositoryWorkflowRoundTripAndRestart(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:2"))

	link := &ExternalLink{IntentID: intent.ID, Source: "seerr", RequestID: "req-1",
		MediaID: "2", UserID: "u1", URL: "https://seerr/request/req-1", LastSyncAt: testClock}
	if err := repo.CreateExternalLink(link); err != nil {
		t.Fatalf("create link: %v", err)
	}

	run := &SearchRun{IntentID: intent.ID, Trigger: TriggerAuto, Query: "test movie 2026",
		Indexers: []string{"bitsearch", "torrentdownload"}, State: SearchRunning,
		Reason: ReasonSearchTriggered, StartedAt: testClock}
	if err := repo.CreateSearchRun(run); err != nil {
		t.Fatalf("create search run: %v", err)
	}
	run.State = SearchCompleted
	run.Reason = ReasonSearchCompleted
	run.FinishedAt = testClock.Add(time.Minute)
	if err := repo.UpdateSearchRun(run); err != nil {
		t.Fatalf("update search run: %v", err)
	}

	cand := &ReleaseCandidate{SearchRunID: run.ID, InfoHash: "aaabbb", Indexer: "bitsearch",
		Title: "Test.Movie.2026.1080p", SizeBytes: 8 << 30, Seeds: 12, Peers: 3,
		Parsed: []byte(`{"resolution":"1080p"}`), Raw: "Test.Movie.2026.1080p.WEB-DL",
		Accepted: true, Score: 9.5, Rank: 1}
	if err := repo.CreateCandidate(cand); err != nil {
		t.Fatalf("create candidate: %v", err)
	}
	dup := *cand
	dup.ID = 0
	if err := repo.CreateCandidate(&dup); !errors.Is(err, ErrDuplicate) {
		t.Errorf("duplicate candidate hash: got %v, want ErrDuplicate", err)
	}

	n, err := repo.NextAttemptNumber(intent.ID)
	if err != nil || n != 1 {
		t.Fatalf("next attempt number: %d %v", n, err)
	}
	attempt := &DownloadAttempt{IntentID: intent.ID, CandidateID: cand.ID, AttemptNumber: n,
		InfoHash: cand.InfoHash, State: AttemptPending, Reason: ReasonAttemptCreated,
		PolicyVersion: 1, SelectedCandidateRationale: []byte(`{"rank":1}`)}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	attempt.State = AttemptQueued
	attempt.Reason = ReasonAttemptAddSucceeded
	attempt.DownloaderHash = cand.InfoHash
	attempt.SavePath = "/media/movies/Test Movie (2026)"
	if err := repo.UpdateAttempt(attempt); err != nil {
		t.Fatalf("update attempt: %v", err)
	}

	file := &VerifiedMediaFile{IntentID: intent.ID, AttemptID: attempt.ID,
		Path:      "/media/movies/Test Movie (2026)/Test.Movie.2026.mkv",
		SizeBytes: 8 << 30, Kind: "movie", VerifiedAt: testClock.Add(2 * time.Hour)}
	if err := repo.CreateVerifiedMediaFile(file); err != nil {
		t.Fatalf("create verified media file: %v", err)
	}

	t1 := &Transition{EntityType: EntityIntent, EntityID: intent.ID,
		FromState: string(IntentWanted), ToState: string(IntentSearching),
		Reason: ReasonSearchTriggered, Actor: ActorSystem, CreatedAt: testClock}
	t2 := &Transition{EntityType: EntityIntent, EntityID: intent.ID,
		FromState: string(IntentSearching), ToState: string(IntentAttempting),
		Reason: ReasonCandidateSelected, Actor: ActorSystem, IdempotencyKey: "cmd-1",
		Metadata: []byte(`{"candidateId":1}`), CreatedAt: testClock.Add(time.Second)}
	for _, tr := range []*Transition{t1, t2} {
		if err := repo.AppendTransition(tr); err != nil {
			t.Fatalf("append transition: %v", err)
		}
	}
	// Re-appending t2 with the same idempotency key must fail with ErrDuplicate.
	t2dup := *t2
	t2dup.ID = 0
	if err := repo.AppendTransition(&t2dup); !errors.Is(err, ErrDuplicate) {
		t.Errorf("duplicate idempotency key: got %v, want ErrDuplicate", err)
	}

	// Restart: close and reopen the same DB file, reconstruct everything.
	if err := td.db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatalf("reopen database: %v", err)
	}
	t.Cleanup(func() { reopened.Close() })
	repo2 := NewRepository(reopened.DB)

	gotIntent, err := repo2.GetIntent(intent.ID)
	if err != nil {
		t.Fatalf("restart: get intent: %v", err)
	}
	if gotIntent.State != intent.State || gotIntent.Reason != intent.Reason {
		t.Errorf("restart: intent state lost: got %s/%s want %s/%s",
			gotIntent.State, gotIntent.Reason, intent.State, intent.Reason)
	}
	links, err := repo2.ListExternalLinksByIntent(intent.ID)
	if err != nil || len(links) != 1 || links[0].RequestID != "req-1" {
		t.Fatalf("restart: external links: %v %v", links, err)
	}
	runs, err := repo2.ListSearchRunsByIntent(intent.ID)
	if err != nil || len(runs) != 1 || runs[0].State != SearchCompleted {
		t.Fatalf("restart: search runs: %v %v", runs, err)
	}
	cands, err := repo2.ListCandidatesBySearchRun(run.ID)
	if err != nil || len(cands) != 1 || cands[0].InfoHash != "aaabbb" {
		t.Fatalf("restart: candidates: %v %v", cands, err)
	}
	attempts, err := repo2.ListAttemptsByIntent(intent.ID)
	if err != nil || len(attempts) != 1 || attempts[0].State != AttemptQueued {
		t.Fatalf("restart: attempts: %v %v", attempts, err)
	}
	files, err := repo2.ListVerifiedMediaByIntent(intent.ID)
	if err != nil || len(files) != 1 || files[0].Path != file.Path {
		t.Fatalf("restart: verified files: %v %v", files, err)
	}
	history, err := repo2.ListTransitionsByEntity(EntityIntent, intent.ID)
	if err != nil || len(history) != 2 {
		t.Fatalf("restart: transitions: %v %v", history, err)
	}
	if history[0].ToState != string(IntentSearching) || history[1].IdempotencyKey != "cmd-1" {
		t.Errorf("restart: audit history lost: %+v", history)
	}
}

// The reconciler must retain its latest safe normalized observation through a
// restart, replacing previous evidence for the same attempt.
func TestRepositoryAttemptObservationRoundTrip(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	attempt := mustCreateReconciliationAttempt(t, repo, "tmdb:observation", AttemptQueued, "abc123")
	want := &AttemptObservation{AttemptID: attempt.ID, Status: ObservationPresent, Torrent: downloader.Torrent{
		Hash: "abc123", Name: "Current", State: downloader.StateDownloading, RawState: "downloading",
		Progress: 0.5, SavePath: "/downloads/current", Tags: []string{"arrgo"}, AddedAt: testClock.Add(-time.Hour),
	}, ObservedAt: testClock}
	if err := repo.UpsertAttemptObservation(want); err != nil {
		t.Fatalf("upsert observation: %v", err)
	}
	stale := &AttemptObservation{AttemptID: attempt.ID, Status: ObservationMissing, Torrent: downloader.Torrent{Hash: "old"}, ObservedAt: testClock.Add(-time.Minute)}
	if err := repo.UpsertAttemptObservation(stale); err != nil {
		t.Fatalf("upsert stale observation: %v", err)
	}
	if err := td.db.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatalf("reopen database: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	got, err := NewRepository(reopened.DB).GetAttemptObservation(attempt.ID)
	if err != nil {
		t.Fatalf("get observation: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("observation = %#v, want %#v", got, want)
	}
}

func TestRepositoryAttemptObservationUsesTypedTorrent(t *testing.T) {
	typ := reflect.TypeOf(AttemptObservation{})
	if _, ok := typ.FieldByName("Snapshot"); ok {
		t.Fatal("AttemptObservation exposes raw Snapshot bytes")
	}
	torrent, ok := typ.FieldByName("Torrent")
	if !ok || torrent.Type != reflect.TypeOf(downloader.Torrent{}) {
		t.Fatalf("AttemptObservation Torrent field = %#v, want downloader.Torrent", torrent)
	}
}

// Health is durable, while NextActionAt remains a scheduler-derived API field
// and must not survive a health-table round trip.
func TestRepositoryDownloaderHealthRoundTrip(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	stale := &DownloaderHealth{
		Name:          "qbittorrent",
		State:         "healthy",
		LastAttemptAt: testClock.Add(-time.Minute),
		LastSuccessAt: testClock.Add(-time.Minute),
		UpdatedAt:     testClock.Add(-time.Minute),
	}
	if err := repo.UpsertDownloaderHealth(stale); err != nil {
		t.Fatalf("upsert stale health: %v", err)
	}
	want := &DownloaderHealth{
		Name:               "qbittorrent",
		State:              "degraded",
		Reason:             "unavailable",
		LastAttemptAt:      testClock,
		LastSuccessAt:      testClock.Add(-time.Minute),
		NextActionAt:       testClock.Add(time.Minute),
		AffectedAttemptIDs: []int64{7, 11},
		OrphanHashes:       []string{"abc123", "def456"},
		UpdatedAt:          testClock,
	}
	if err := repo.UpsertDownloaderHealth(want); err != nil {
		t.Fatalf("upsert health: %v", err)
	}
	if err := td.db.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatalf("reopen database: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	got, err := NewRepository(reopened.DB).GetDownloaderHealth(want.Name)
	if err != nil {
		t.Fatalf("get health: %v", err)
	}
	want.NextActionAt = time.Time{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("health = %#v, want %#v", got, want)
	}
	want.AffectedAttemptIDs = nil
	want.OrphanHashes = nil
	want.UpdatedAt = testClock.Add(time.Minute)
	if err := NewRepository(reopened.DB).UpsertDownloaderHealth(want); err != nil {
		t.Fatalf("upsert empty health lists: %v", err)
	}
	got, err = NewRepository(reopened.DB).GetDownloaderHealth(want.Name)
	if err != nil {
		t.Fatalf("get empty health lists: %v", err)
	}
	if got.AffectedAttemptIDs == nil || got.OrphanHashes == nil || len(got.AffectedAttemptIDs) != 0 || len(got.OrphanHashes) != 0 {
		t.Errorf("empty health lists = affected=%#v orphans=%#v, want non-nil empty slices", got.AffectedAttemptIDs, got.OrphanHashes)
	}
}

func TestRepositoryDownloaderHealthNullListsNormalizeEmpty(t *testing.T) {
	td := newTestDB(t)
	if _, err := td.db.Exec(`
		INSERT INTO fulfillment_downloader_health
			(name, state, reason, last_attempt_at, affected_attempt_ids, orphan_hashes, updated_at)
		VALUES (?, ?, ?, ?, 'null', 'null', ?)`,
		"qbittorrent", "healthy", "", fmtTime(testClock), fmtTime(testClock)); err != nil {
		t.Fatalf("insert null health lists: %v", err)
	}
	got, err := NewRepository(td.db.DB).GetDownloaderHealth("qbittorrent")
	if err != nil {
		t.Fatalf("get health: %v", err)
	}
	if got.AffectedAttemptIDs == nil || got.OrphanHashes == nil || len(got.AffectedAttemptIDs) != 0 || len(got.OrphanHashes) != 0 {
		t.Errorf("null health lists = affected=%#v orphans=%#v, want non-nil empty slices", got.AffectedAttemptIDs, got.OrphanHashes)
	}
}

func TestRepositoryGlobalWorkIsRestricted(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	base := func(kind string, intentID int64) *WorkItem {
		return &WorkItem{Kind: kind, IntentID: intentID, State: WorkPending, RunAt: testClock, MaxAttempts: 3, CreatedAt: testClock, UpdatedAt: testClock}
	}
	for _, intentID := range []int64{SystemWorkIntentID, -1} {
		if err := repo.CreateWorkItem(base("search", intentID)); err == nil {
			t.Errorf("normal work with intent ID %d succeeded", intentID)
		}
	}
	if err := repo.CreateGlobalWorkItem(base("search", SystemWorkIntentID)); err == nil {
		t.Error("global work with an ordinary kind succeeded")
	}
	if err := repo.CreateGlobalWorkItem(base(WorkKindDownloaderReconcile, 1)); err == nil {
		t.Error("global work with a positive intent ID succeeded")
	}
	global := base(WorkKindDownloaderReconcile, SystemWorkIntentID)
	if err := repo.CreateGlobalWorkItem(global); err != nil {
		t.Fatalf("create global work: %v", err)
	}
	for _, invalid := range []struct {
		kind     string
		intentID int64
	}{
		{kind: "search", intentID: SystemWorkIntentID},
		{kind: WorkKindDownloaderReconcile, intentID: -1},
	} {
		if _, err := td.db.Exec(`
			INSERT INTO fulfillment_work_items
				(kind, intent_id, state, run_at, created_at, updated_at)
			VALUES (?, ?, 'work.pending', ?, ?, ?)`,
			invalid.kind, invalid.intentID, fmtTime(testClock), fmtTime(testClock), fmtTime(testClock)); err == nil {
			t.Errorf("schema accepted kind=%q intent_id=%d", invalid.kind, invalid.intentID)
		}
	}
}

// Pending attempts are reconciled only on observed presence; active attempts
// can also be classified missing. Terminal hashes remain known as non-orphans.
func TestRepositoryReconciliableAttempts(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	states := []AttemptState{AttemptQueued, AttemptActive, AttemptAwaitingVerification, AttemptVerifying}
	var reconcilableIDs []int64
	for i, state := range states {
		attempt := mustCreateReconciliationAttempt(t, repo, "tmdb:active:"+string(rune('a'+i)), state, "active-"+string(rune('a'+i)))
		reconcilableIDs = append(reconcilableIDs, attempt.ID)
	}
	pending := mustCreateReconciliationAttempt(t, repo, "tmdb:pending", AttemptPending, "pending")
	terminal := mustCreateReconciliationAttempt(t, repo, "tmdb:terminal", AttemptFailed, "terminal")

	got, err := repo.ListReconciliableAttempts()
	if err != nil {
		t.Fatalf("list reconcilable attempts: %v", err)
	}
	var gotIDs []int64
	for _, attempt := range got {
		gotIDs = append(gotIDs, attempt.ID)
	}
	reconcilableIDs = append(reconcilableIDs, pending.ID)
	if !reflect.DeepEqual(gotIDs, reconcilableIDs) {
		t.Errorf("reconcilable attempt IDs = %v, want %v", gotIDs, reconcilableIDs)
	}

	known, err := repo.ListAttemptsWithDownloaderHash()
	if err != nil {
		t.Fatalf("list attempts with downloader hash: %v", err)
	}
	var knownIDs []int64
	for _, attempt := range known {
		knownIDs = append(knownIDs, attempt.ID)
	}
	wantKnown := append(append([]int64{}, reconcilableIDs...), terminal.ID)
	if !reflect.DeepEqual(knownIDs, wantKnown) {
		t.Errorf("known hash attempt IDs = %v, want %v", knownIDs, wantKnown)
	}
}

func TestRepositoryRescheduleWork(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:reschedule"))
	work := &WorkItem{Kind: "reconcile", IntentID: intent.ID, State: WorkPending, RunAt: testClock, MaxAttempts: 3, CreatedAt: testClock, UpdatedAt: testClock}
	if err := repo.CreateWorkItem(work); err != nil {
		t.Fatalf("create work: %v", err)
	}
	claimed, err := repo.ClaimDueWork(testClock, time.Minute, 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim work = %v, %v", claimed, err)
	}
	next := testClock.Add(5 * time.Minute)
	if err := repo.RescheduleWork(work.ID, next, testClock); err != nil {
		t.Fatalf("reschedule work: %v", err)
	}
	got, err := repo.GetWorkItem(work.ID)
	if err != nil {
		t.Fatalf("get work: %v", err)
	}
	if got.State != WorkPending || !got.RunAt.Equal(next) || !got.LeaseUntil.IsZero() {
		t.Errorf("rescheduled work = %#v, want pending at %s without lease", got, next)
	}
}

func TestRepositoryUpsertRetryStateReschedulesExistingControllerWork(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:retry-reschedule"))
	first := testClock.Add(time.Hour)
	work := &WorkItem{Kind: WorkKindRetryController, IntentID: intent.ID, State: WorkPending, RunAt: first, MaxAttempts: 1, CreatedAt: testClock, UpdatedAt: testClock}
	state := &RetryState{IntentID: intent.ID, PolicyVersion: 1, FailureClass: RetryNoResults, NextAction: "backoff_search", NextActionAt: first, CreatedAt: testClock, UpdatedAt: testClock}
	if err := repo.UpsertRetryStateAndScheduleController(state, work); err != nil {
		t.Fatal(err)
	}

	next := testClock.Add(2 * time.Hour)
	state.NextActionAt, state.UpdatedAt = next, next
	updated := &WorkItem{Kind: WorkKindRetryController, IntentID: intent.ID, State: WorkPending, RunAt: next, MaxAttempts: 1, CreatedAt: testClock, UpdatedAt: next}
	if err := repo.UpsertRetryStateAndScheduleController(state, updated); err != nil {
		t.Fatal(err)
	}
	items, err := repo.ListWorkItems()
	if err != nil || len(items) != 1 || !items[0].RunAt.Equal(next) {
		t.Fatalf("work=%#v err=%v, want one controller work due at %s", items, err, next)
	}
}

func TestRepositoryRescheduleWorkRejectsExpiredClaim(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:expired-reschedule"))
	work := &WorkItem{Kind: "reconcile", IntentID: intent.ID, State: WorkPending, RunAt: testClock, MaxAttempts: 3, CreatedAt: testClock, UpdatedAt: testClock}
	if err := repo.CreateWorkItem(work); err != nil {
		t.Fatalf("create work: %v", err)
	}
	if _, err := repo.ClaimDueWork(testClock, time.Minute, 1); err != nil {
		t.Fatalf("claim work: %v", err)
	}
	if err := repo.RescheduleWork(work.ID, testClock.Add(5*time.Minute), testClock.Add(time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reschedule expired claim: %v, want ErrNotFound", err)
	}
	got, err := repo.GetWorkItem(work.ID)
	if err != nil {
		t.Fatalf("get work: %v", err)
	}
	if got.State != WorkClaimed {
		t.Errorf("expired work state = %q, want %q", got.State, WorkClaimed)
	}
}

func TestDatabaseBusyTimeout(t *testing.T) {
	td := newTestDB(t)
	var ms int
	if err := td.db.QueryRow("PRAGMA busy_timeout").Scan(&ms); err != nil {
		t.Fatalf("read busy_timeout: %v", err)
	}
	if ms != 5000 {
		t.Errorf("busy_timeout = %d, want 5000", ms)
	}
}

func TestForeignKeyIntegrity(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	if _, err := td.db.Exec(`INSERT INTO fulfillment_search_runs
		(intent_id, trigger, query, indexers, state, reason, started_at)
		VALUES (999, 'auto', 'x', '[]', 'search_run.running', 'search_triggered', '2026-08-23T12:00:00Z')`); err == nil {
		t.Error("expected FK violation for missing intent")
	}
	i := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:9"))
	if err := repo.DeleteIntent(i.ID); err != nil {
		t.Fatalf("delete intent: %v", err)
	}
	if _, err := repo.GetIntent(i.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("expected intent gone after delete: %v", err)
	}
	rows, err := td.db.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatalf("foreign_key_check: %v", err)
	}
	defer rows.Close()
	if rows.Next() {
		var tname string
		var rowid int
		var fk string
		var parent string
		if err := rows.Scan(&tname, &rowid, &fk, &parent); err != nil {
			t.Fatalf("scan foreign_key_check row: %v", err)
		}
		t.Errorf("foreign_key_check violation in %s", tname)
	}
}

func TestRepositoryCreateGlobalMigrationApplyWorkItem(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	item := &WorkItem{
		Kind:        WorkKindMigrationApply,
		IntentID:    SystemWorkIntentID,
		Payload:     []byte(`{"batchId":42}`),
		State:       WorkPending,
		RunAt:       testClock,
		MaxAttempts: 3,
		CreatedAt:   testClock,
		UpdatedAt:   testClock,
	}
	if err := repo.CreateGlobalWorkItem(item); err != nil {
		t.Fatalf("CreateGlobalWorkItem(%s): %v", WorkKindMigrationApply, err)
	}
	got, err := repo.GetWorkItem(item.ID)
	if err != nil {
		t.Fatalf("GetWorkItem: %v", err)
	}
	if got.Kind != WorkKindMigrationApply || got.IntentID != SystemWorkIntentID || string(got.Payload) != `{"batchId":42}` {
		t.Fatalf("work item = %+v, want global migration.apply", got)
	}
	// Duplicate active global migration.apply returns ErrDuplicate.
	dup := *item
	dup.ID = 0
	if err := repo.CreateGlobalWorkItem(&dup); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate global migration.apply err = %v, want ErrDuplicate", err)
	}
}

func TestRepositoryNullableOriginatingAttemptBlacklist(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:migrated-blocklist"))

	hash1 := "1111111111111111111111111111111111111111"
	hash2 := "2222222222222222222222222222222222222222"
	hash3 := "3333333333333333333333333333333333333333"

	// Multiple migrated rows with OriginatingAttemptID == 0 (SQL NULL) succeed.
	for _, h := range []string{hash1, hash2} {
		rule := &ReleaseBlacklist{
			IntentID:             intent.ID,
			CanonicalHash:        h,
			OriginatingAttemptID: 0,
			ClassificationReason: "migrated_radarr",
			Actor:                Actor("migration"),
			CreatedAt:            testClock,
		}
		if err := repo.CreateReleaseBlacklist(rule); err != nil {
			t.Fatalf("CreateReleaseBlacklist NULL attempt (%s): %v", h, err)
		}
		if rule.ID == 0 {
			t.Fatalf("expected assigned blacklist id for %s", h)
		}
	}

	// Verify SQLite actually stored NULL for originating_attempt_id.
	var nullCount int
	if err := td.db.QueryRow(`SELECT COUNT(*) FROM fulfillment_release_blacklists WHERE intent_id=? AND originating_attempt_id IS NULL`, intent.ID).Scan(&nullCount); err != nil || nullCount != 2 {
		t.Fatalf("null originating_attempt_id count = %d err=%v, want 2", nullCount, err)
	}

	// Duplicate (intent_id, canonical_hash) still returns ErrDuplicate.
	if err := repo.CreateReleaseBlacklist(&ReleaseBlacklist{
		IntentID:             intent.ID,
		CanonicalHash:        hash1,
		OriginatingAttemptID: 0,
		ClassificationReason: "migrated_radarr",
		Actor:                Actor("migration"),
		CreatedAt:            testClock,
	}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate migrated hash err = %v, want ErrDuplicate", err)
	}

	// Mix in one attempt-backed blacklist row on the same intent.
	attempt := &DownloadAttempt{
		IntentID:       intent.ID,
		AttemptNumber:  1,
		InfoHash:       hash3,
		State:          AttemptFailed,
		Reason:         ReasonAttemptFailedHealth,
		DownloaderHash: hash3,
		PolicyVersion:  1,
	}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatalf("CreateAttempt: %v", err)
	}
	if err := repo.CreateReleaseBlacklist(&ReleaseBlacklist{
		IntentID:             intent.ID,
		CanonicalHash:        hash3,
		OriginatingAttemptID: attempt.ID,
		ClassificationReason: "zero_progress",
		Actor:                ActorSystem,
		CreatedAt:            testClock,
	}); err != nil {
		t.Fatalf("CreateReleaseBlacklist attempt-backed: %v", err)
	}

	// Both IsHashBlacklisted and listActiveBlacklistHashes see NULL-attempt and attempt-backed rows.
	active, err := repo.listActiveBlacklistHashes(intent.ID, testClock)
	if err != nil {
		t.Fatalf("listActiveBlacklistHashes: %v", err)
	}
	if len(active) != 3 {
		t.Fatalf("active blacklist hashes = %#v, want 3", active)
	}
	for _, h := range []string{hash1, hash2, hash3} {
		blocked, err := repo.IsHashBlacklisted(intent.ID, h, testClock)
		if err != nil || !blocked {
			t.Fatalf("IsHashBlacklisted(%s) = %v, err=%v, want true", h, blocked, err)
		}
	}

	// ListReleaseBlacklistsByIntent scans both NULL and non-NULL attempt IDs cleanly.
	rules, err := repo.ListReleaseBlacklistsByIntent(intent.ID)
	if err != nil || len(rules) != 3 {
		t.Fatalf("ListReleaseBlacklistsByIntent = %#v err=%v, want 3", rules, err)
	}
	if rules[0].OriginatingAttemptID != 0 || rules[1].OriginatingAttemptID != 0 || rules[2].OriginatingAttemptID != attempt.ID {
		t.Fatalf("scanned originating_attempt_ids = [%d, %d, %d], want [0, 0, %d]",
			rules[0].OriginatingAttemptID, rules[1].OriginatingAttemptID, rules[2].OriginatingAttemptID, attempt.ID)
	}

	// GetReleaseBlacklistByOriginatingAttempt(0) returns ErrNotFound; attempt.ID returns the attempt-backed row.
	if _, err := repo.GetReleaseBlacklistByOriginatingAttempt(0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetReleaseBlacklistByOriginatingAttempt(0) err = %v, want ErrNotFound", err)
	}
	byAttempt, err := repo.GetReleaseBlacklistByOriginatingAttempt(attempt.ID)
	if err != nil || byAttempt.CanonicalHash != hash3 || byAttempt.OriginatingAttemptID != attempt.ID {
		t.Fatalf("GetReleaseBlacklistByOriginatingAttempt(%d) = %+v err=%v", attempt.ID, byAttempt, err)
	}
}
