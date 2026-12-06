package shows

import (
	"fmt"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

// packFixture seeds a show whose S1E1 intent was fulfilled by an imported pack
// that also covers S1E2, plus a current version row for the committing intent.
func packFixture(t *testing.T) (*Service, int, *fulfillment.Intent, *fulfillment.Intent, *fulfillment.ImportedMediaFile) {
	t.Helper()
	db := newTestDB(t)
	t.Cleanup(func() { db.Close() })
	clock := &lifecycleClock{now: time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDbWithFuture(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	created, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll})
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("expected created=true")
	}

	intents, err := svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	var s1e1, s1e2 *fulfillment.Intent
	for _, in := range intents {
		if in.MediaType != fulfillment.MediaTypeEpisode {
			continue
		}
		switch in.ExternalKey {
		case "tmdb:1396:s1e1":
			s1e1 = in
		case "tmdb:1396:s1e2":
			s1e2 = in
		}
	}
	if s1e1 == nil || s1e2 == nil {
		t.Fatalf("episode intents s1e1=%v s1e2=%v, want both", s1e1, s1e2)
	}

	fsteps := []struct {
		to     fulfillment.State
		reason string
	}{
		{fulfillment.IntentSearching.State(), fulfillment.ReasonSearchTriggered},
		{fulfillment.IntentAttempting.State(), fulfillment.ReasonCandidateSelected},
		{fulfillment.IntentVerifying.State(), fulfillment.ReasonAttemptObservedComplete},
		{fulfillment.IntentFulfilled.State(), fulfillment.ReasonFulfilledViaImport},
	}
	for i, step := range fsteps {
		if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
			EntityID: s1e1.ID, To: step.to, Reason: step.reason, Actor: fulfillment.ActorSystem,
			IdempotencyKey: fmt.Sprintf("pack-own-%d", i),
		}); err != nil {
			t.Fatalf("s1e1 transition %d: %v", i, err)
		}
	}

	file := seedImportedFile(t, svc, s1e1.ID, 1,
		[]parser.EpisodeRef{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}},
		"/tmp/BB.S01E01.S01E02.mkv", "/shows/BB/Season 1/BB - S01E01E02.mkv", 1000)

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Repo().RecordEpisodeQualityVersionTx(tx, &EpisodeQualityVersion{
		IntentID: s1e1.ID, AttemptID: file.AttemptID, ImportedMediaID: file.ID, QualityID: 100,
		ParsedEvidence: []byte(`{"source":"web"}`), ProfileID: 1, ProfileVersion: 4,
		Current: true, CreatedAt: clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return svc, 1, s1e1, s1e2, file
}

func currentVersion(t *testing.T, svc *Service, intentID int64) *EpisodeQualityVersion {
	t.Helper()
	cur, err := svc.Repo().CurrentEpisodeQualityVersion(intentID)
	if err != nil {
		t.Fatal(err)
	}
	return cur
}

// seedImportedFile records a committed download attempt + import plan + file
// for an intent, as the import committer would, and returns the file.
func seedImportedFile(t *testing.T, svc *Service, intentID int64, attemptNumber int, refs []parser.EpisodeRef, src, dst string, size int64) *fulfillment.ImportedMediaFile {
	t.Helper()
	now := svc.lifecycle.clock.Now().UTC().Format(time.RFC3339)
	attemptRes, err := svc.repo.db.DB.Exec(`INSERT INTO fulfillment_download_attempts (intent_id,attempt_number,state,downloader_hash,info_hash) VALUES (?,?,'completed','deadbeef','aa')`, intentID, attemptNumber)
	if err != nil {
		t.Fatal(err)
	}
	attemptID, err := attemptRes.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	planRes, err := svc.repo.db.DB.Exec(`INSERT INTO fulfillment_import_plans (intent_id,attempt_id,source_path,destination_path,requested_mode,size_bytes,state,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		intentID, attemptID, src, dst, "copy", size, "committed", now, now)
	if err != nil {
		t.Fatal(err)
	}
	planID, err := planRes.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	file := &fulfillment.ImportedMediaFile{
		IntentID:     intentID,
		AttemptID:    attemptID,
		ImportPlanID: planID,
		SourcePath:   src,
		Path:         dst,
		SizeBytes:    size,
		Mode:         "copy",
		Episodes:     refs,
		ImportedAt:   svc.lifecycle.clock.Now(),
	}
	if err := fulfillment.NewRepository(svc.repo.db.DB).CreateImportedMediaFile(file); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestLifecycleSyncCoverageFansPackToSibling(t *testing.T) {
	svc, _, _, _, packFile := packFixture(t)

	if err := svc.SyncCoverage(1); err != nil {
		t.Fatal(err)
	}

	// S1E2 is fulfilled without any search/download and owns a current version
	// row referencing the verified pack file.
	intents, err := svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	var sibling *fulfillment.Intent
	for _, in := range intents {
		if in.ExternalKey == "tmdb:1396:s1e2" {
			sibling = in
		}
	}
	if sibling == nil {
		t.Fatal("sibling intent not found")
	}
	if sibling.State != fulfillment.IntentFulfilled {
		t.Errorf("sibling state = %s, want %s", sibling.State, fulfillment.IntentFulfilled)
	}
	cur := currentVersion(t, svc, sibling.ID)
	if cur == nil {
		t.Fatal("sibling has no current version row")
	}
	if cur.ImportedMediaID != packFile.ID {
		t.Errorf("sibling current file = %d, want pack file %d", cur.ImportedMediaID, packFile.ID)
	}
	versions, err := svc.Repo().ListEpisodeQualityVersions(sibling.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 1 {
		t.Errorf("sibling version rows = %d, want exactly 1", len(versions))
	}
}

func TestLifecycleSyncCoverageIdempotentAcrossRestart(t *testing.T) {
	svc, showID, _, s1e2, packFile := packFixture(t)

	if err := svc.SyncCoverage(showID); err != nil {
		t.Fatal(err)
	}
	before := currentVersion(t, svc, s1e2.ID)
	if before == nil || before.ImportedMediaID != packFile.ID {
		t.Fatalf("sibling current file = %v, want pack file %d", before, packFile.ID)
	}

	// A fresh lifecycle over the same database (restart) reruns the fan-out
	// and must not duplicate rows or regress the sibling's fulfilled state.
	restarted := NewService(svc.repo.db, &config.Config{}, nil, nil, nil, nil, nil)
	configureLifecycle(t, restarted, &lifecycleClock{now: time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)})
	if err := restarted.SyncCoverage(showID); err != nil {
		t.Fatal(err)
	}
	after := currentVersion(t, restarted, s1e2.ID)
	if after == nil || after.ImportedMediaID != packFile.ID {
		t.Errorf("after restart current file = %v, want pack file %d", after, packFile.ID)
	}
	versions, err := restarted.Repo().ListEpisodeQualityVersions(s1e2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 1 {
		t.Errorf("after restart sibling version rows = %d, want exactly 1", len(versions))
	}
	// S1E2 stays fulfilled; no search or download was triggered.
	intents, err := restarted.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range intents {
		if in.ExternalKey == "tmdb:1396:s1e2" && in.State != fulfillment.IntentFulfilled {
			t.Errorf("after restart sibling state = %s, want fulfilled", in.State)
		}
	}
}

// A pack verified for S1E1 must supersede S1E2's separate in-flight download and fulfil S1E2 from
// the pack instead of leaving it queued on a download nothing needs.
func TestLifecycleSyncCoverageSupersedesRedundantLiveAttempt(t *testing.T) {
	svc, showID, _, s1e2, packFile := packFixture(t)

	for i, step := range []struct {
		to     fulfillment.State
		reason string
	}{
		{fulfillment.IntentSearching.State(), fulfillment.ReasonSearchTriggered},
		{fulfillment.IntentAttempting.State(), fulfillment.ReasonCandidateSelected},
	} {
		if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
			EntityID: s1e2.ID, To: step.to, Reason: step.reason, Actor: fulfillment.ActorSystem,
			IdempotencyKey: fmt.Sprintf("sibling-own-search-%d", i),
		}); err != nil {
			t.Fatalf("s1e2 transition %d: %v", i, err)
		}
	}
	repo := fulfillment.NewRepository(svc.repo.db.DB)
	redundant := &fulfillment.DownloadAttempt{IntentID: s1e2.ID, AttemptNumber: 1, InfoHash: "dead-individual-hash", DownloaderHash: "dead-individual-hash", State: fulfillment.AttemptQueued, Reason: fulfillment.ReasonAttemptCreated, PolicyVersion: 1}
	if err := repo.CreateAttempt(redundant); err != nil {
		t.Fatal(err)
	}

	if err := svc.SyncCoverage(showID); err != nil {
		t.Fatal(err)
	}

	got, err := repo.GetAttempt(redundant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != fulfillment.AttemptSuperseded {
		t.Errorf("redundant attempt state = %s, want superseded", got.State)
	}

	intents, err := svc.lifecycle.engine.ListIntents()
	if err != nil {
		t.Fatal(err)
	}
	var sibling *fulfillment.Intent
	for _, in := range intents {
		if in.ExternalKey == "tmdb:1396:s1e2" {
			sibling = in
		}
	}
	if sibling == nil || sibling.State != fulfillment.IntentFulfilled {
		t.Fatalf("sibling = %+v, want fulfilled", sibling)
	}
	cur := currentVersion(t, svc, s1e2.ID)
	if cur == nil || cur.ImportedMediaID != packFile.ID {
		t.Errorf("sibling current file = %v, want pack file %d", cur, packFile.ID)
	}
}

func TestLifecycleSyncCoveragePreservesIndependentSiblingFile(t *testing.T) {
	svc, showID, _, s1e2, packFile := packFixture(t)

	// S1E2 already has its own independent import (verified, current).
	fsteps := []struct {
		to     fulfillment.State
		reason string
	}{
		{fulfillment.IntentSearching.State(), fulfillment.ReasonSearchTriggered},
		{fulfillment.IntentAttempting.State(), fulfillment.ReasonCandidateSelected},
		{fulfillment.IntentVerifying.State(), fulfillment.ReasonAttemptObservedComplete},
		{fulfillment.IntentFulfilled.State(), fulfillment.ReasonFulfilledViaImport},
	}
	for i, step := range fsteps {
		if _, _, err := svc.lifecycle.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
			EntityID: s1e2.ID, To: step.to, Reason: step.reason, Actor: fulfillment.ActorSystem,
			IdempotencyKey: fmt.Sprintf("indep-%d", i),
		}); err != nil {
			t.Fatalf("s1e2 transition %d: %v", i, err)
		}
	}
	indep := seedImportedFile(t, svc, s1e2.ID, 1,
		[]parser.EpisodeRef{{Season: 1, Episode: 2}},
		"/tmp/BB.S01E02.mkv", "/shows/BB/Season 1/BB - S01E02.mkv", 500)
	tx, err := svc.repo.db.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Repo().RecordEpisodeQualityVersionTx(tx, &EpisodeQualityVersion{
		IntentID: s1e2.ID, AttemptID: indep.AttemptID, ImportedMediaID: indep.ID, QualityID: 90,
		ParsedEvidence: []byte(`{"source":"web"}`), ProfileID: 1, ProfileVersion: 4,
		Current: true, CreatedAt: svc.lifecycle.clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	if err := svc.SyncCoverage(showID); err != nil {
		t.Fatal(err)
	}

	// The independent file stays current; the pack's coverage is recorded as
	// history and S1E2 remains fulfilled.
	cur := currentVersion(t, svc, s1e2.ID)
	if cur == nil || cur.ImportedMediaID != indep.ID {
		t.Errorf("sibling current file = %v, want independent file %d", cur, indep.ID)
	}
	versions, err := svc.Repo().ListEpisodeQualityVersions(s1e2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 {
		t.Errorf("sibling version rows = %d, want 2 (independent + pack history)", len(versions))
	}
	sawPackHistory := false
	for _, v := range versions {
		if v.ImportedMediaID == packFile.ID && v.Current == false {
			sawPackHistory = true
		}
	}
	if !sawPackHistory {
		t.Errorf("pack coverage missing as a historical row: %+v", versions)
	}
}

func TestLifecycleSyncCoverageUpgradeKeepsSiblingCurrent(t *testing.T) {
	svc, showID, s1e1, s1e2, packFile := packFixture(t)

	if err := svc.SyncCoverage(showID); err != nil {
		t.Fatal(err)
	}
	// S1E1 upgrades to a better file; the per-intent current pointer must leave
	// the sibling's current row untouched.
	upgraded := seedImportedFile(t, svc, s1e1.ID, 2,
		[]parser.EpisodeRef{{Season: 1, Episode: 1}},
		"/tmp/BB.S01E01.1080p.mkv", "/shows/BB/Season 1/BB - S01E01.1080p.mkv", 4000)
	tx, err := svc.repo.db.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Repo().RecordEpisodeQualityVersionTx(tx, &EpisodeQualityVersion{
		IntentID: s1e1.ID, AttemptID: upgraded.AttemptID, ImportedMediaID: upgraded.ID, QualityID: 150,
		ParsedEvidence: []byte(`{"source":"web"}`), ProfileID: 1, ProfileVersion: 4,
		Current: true, CreatedAt: svc.lifecycle.clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	cur := currentVersion(t, svc, s1e2.ID)
	if cur == nil || cur.ImportedMediaID != packFile.ID {
		t.Errorf("sibling current file = %v, want pack file %d", cur, packFile.ID)
	}
}

func seedImportedFileOnAttempt(t *testing.T, svc *Service, intentID, attemptID int64, refs []parser.EpisodeRef, src, dst string, size int64) *fulfillment.ImportedMediaFile {
	t.Helper()
	now := svc.lifecycle.clock.Now().UTC().Format(time.RFC3339)
	planRes, err := svc.repo.db.DB.Exec(`INSERT INTO fulfillment_import_plans (intent_id,attempt_id,source_path,destination_path,requested_mode,size_bytes,state,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		intentID, attemptID, src, dst, "copy", size, "committed", now, now)
	if err != nil {
		t.Fatal(err)
	}
	planID, err := planRes.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	file := &fulfillment.ImportedMediaFile{
		IntentID:     intentID,
		AttemptID:    attemptID,
		ImportPlanID: planID,
		SourcePath:   src,
		Path:         dst,
		SizeBytes:    size,
		Mode:         "copy",
		Episodes:     refs,
		ImportedAt:   svc.lifecycle.clock.Now(),
	}
	if err := fulfillment.NewRepository(svc.repo.db.DB).CreateImportedMediaFile(file); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestLifecycleSyncCoverageFansSeasonPackOfSingleEpisodeFiles(t *testing.T) {
	svc, showID, s1e1, s1e2, ownFile := packFixture(t)

	own := seedImportedFileOnAttempt(t, svc, s1e1.ID, ownFile.AttemptID,
		[]parser.EpisodeRef{{Season: 1, Episode: 1}},
		"/tmp/pack/BB.S01E01.mkv", "/shows/BB/Season 1/BB - S01E01.mkv", 1000)
	sibling := seedImportedFileOnAttempt(t, svc, s1e1.ID, ownFile.AttemptID,
		[]parser.EpisodeRef{{Season: 1, Episode: 2}},
		"/tmp/pack/BB.S01E02.mkv", "/shows/BB/Season 1/BB - S01E02.mkv", 1000)
	if _, err := svc.repo.db.DB.Exec(`UPDATE episode_quality_versions SET imported_media_id=? WHERE intent_id=?`, own.ID, s1e1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.repo.db.DB.Exec(`DELETE FROM fulfillment_imported_media_files WHERE id=?`, ownFile.ID); err != nil {
		t.Fatal(err)
	}

	if err := svc.SyncCoverage(showID); err != nil {
		t.Fatal(err)
	}

	got, err := svc.lifecycle.engine.GetIntent(s1e2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != fulfillment.IntentFulfilled {
		t.Fatalf("s1e2 state = %s, want %s; a pack of single-episode files must fulfill its siblings",
			got.State, fulfillment.IntentFulfilled)
	}
	cur := currentVersion(t, svc, s1e2.ID)
	if cur == nil {
		t.Fatal("s1e2 has no current quality version")
	}
	if cur.ImportedMediaID != sibling.ID {
		t.Fatalf("s1e2 current version imported_media_id = %d, want %d (the file that covers S01E02)",
			cur.ImportedMediaID, sibling.ID)
	}
}
