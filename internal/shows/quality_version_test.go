package shows

import (
	"testing"
	"time"
)

func seedQualityVersionRows(t *testing.T, repo *Repository) {
	t.Helper()
	now := "2026-08-25T00:00:00Z"
	db := repo.db.DB
	for _, stmt := range []string{
		`INSERT INTO fulfillment_intents (media_type,external_key,title,year,monitored,quality_profile_id,root_folder_path,state,reason,policy_version,created_at,updated_at) VALUES ('episode','tmdb:1396:s1e1','Breaking Bad',2008,1,1,'/shows','fulfilled','imported',1,?,?)`,
		`INSERT INTO fulfillment_intents (media_type,external_key,title,year,monitored,quality_profile_id,root_folder_path,state,reason,policy_version,created_at,updated_at) VALUES ('episode','tmdb:2:s1e1','Other Show',2010,1,1,'/shows','fulfilled','imported',1,?,?)`,
		`INSERT INTO fulfillment_download_attempts (intent_id,attempt_number,state,downloader_hash,info_hash) VALUES (1,1,'verified','deadbeef','aa')`,
		`INSERT INTO fulfillment_import_plans (intent_id,attempt_id,source_path,destination_path,requested_mode,size_bytes,state,created_at,updated_at) VALUES (1,1,'/tmp/BB.S01E01.mkv','/shows/BB/Season 1/BB - S01E01.mkv','copy',12345,'committed',?,?)`,
		`INSERT INTO fulfillment_import_plans (intent_id,attempt_id,source_path,destination_path,requested_mode,size_bytes,state,created_at,updated_at) VALUES (1,1,'/tmp/BB.S01E01.alt.mkv','/shows/BB/Season 1/BB - S01E01.alt.mkv','copy',23456,'committed',?,?)`,
		`INSERT INTO fulfillment_imported_media_files (intent_id,attempt_id,import_plan_id,source_path,path,size_bytes,mode,imported_at) VALUES (1,1,1,'/tmp/BB.S01E01.mkv','/shows/BB/Season 1/BB - S01E01.mkv',12345,'copy',?)`,
		`INSERT INTO fulfillment_imported_media_files (intent_id,attempt_id,import_plan_id,source_path,path,size_bytes,mode,imported_at) VALUES (1,1,2,'/tmp/BB.S01E01.alt.mkv','/shows/BB/Season 1/BB - S01E01.alt.mkv',23456,'copy',?)`,
	} {
		if _, err := db.Exec(stmt, now, now); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
}

func versionRow(intentID, attemptID, fileID int64, quality int, created time.Time) *EpisodeQualityVersion {
	return &EpisodeQualityVersion{
		IntentID:        intentID,
		AttemptID:       attemptID,
		ImportedMediaID: fileID,
		QualityID:       quality,
		ParsedEvidence:  []byte(`{"source":"web"}`),
		ProfileID:       1,
		ProfileVersion:  1,
		Current:         true,
		CreatedAt:       created,
	}
}

func TestRepositoryCurrentEpisodeQualityVersion(t *testing.T) {
	db := newTestDB(t)
	repo := NewRepository(db)
	seedQualityVersionRows(t, repo)

	cur, err := repo.CurrentEpisodeQualityVersion(1)
	if err != nil {
		t.Fatal(err)
	}
	if cur != nil {
		t.Fatalf("no version recorded yet: %+v", cur)
	}

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	first := versionRow(1, 1, 1, 100, time.Date(2026, 8, 25, 0, 0, 0, 0, time.UTC))
	if err := repo.RecordEpisodeQualityVersionTx(tx, first); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	cur, err = repo.CurrentEpisodeQualityVersion(1)
	if err != nil {
		t.Fatal(err)
	}
	if cur == nil || cur.QualityID != 100 || !cur.Current || cur.ImportedMediaID != 1 {
		t.Fatalf("unexpected current version: %+v", cur)
	}
}

func TestRepositoryRecordEpisodeQualityVersionSwapAndReplay(t *testing.T) {
	db := newTestDB(t)
	repo := NewRepository(db)
	seedQualityVersionRows(t, repo)

	commit := func(v *EpisodeQualityVersion) {
		t.Helper()
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.RecordEpisodeQualityVersionTx(tx, v); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}

	first := versionRow(1, 1, 1, 100, time.Date(2026, 8, 25, 0, 0, 0, 0, time.UTC))
	commit(first)

	second := versionRow(1, 1, 2, 300, time.Date(2026, 8, 26, 0, 0, 0, 0, time.UTC))
	commit(second)

	cur, err := repo.CurrentEpisodeQualityVersion(1)
	if err != nil {
		t.Fatal(err)
	}
	if cur == nil || cur.QualityID != 300 || cur.ImportedMediaID != 2 {
		t.Fatalf("second record must swap current: %+v", cur)
	}

	replay := versionRow(1, 1, 2, 999, time.Date(2026, 8, 27, 0, 0, 0, 0, time.UTC))
	commit(replay)
	if replay.QualityID != 300 || replay.ImportedMediaID != 2 {
		t.Fatalf("replay must return existing row unchanged: %+v", replay)
	}
	if replay.ID != second.ID {
		t.Fatalf("replay must not insert: got id %d want %d", replay.ID, second.ID)
	}

	history, err := repo.ListEpisodeQualityVersions(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 {
		t.Fatalf("history should hold both versions, got %d", len(history))
	}
	if history[0].QualityID != 100 || history[0].Current {
		t.Fatalf("oldest version should be the superseded 100: %+v", history[0])
	}
	if history[1].QualityID != 300 || !history[1].Current {
		t.Fatalf("newest version should be current 300: %+v", history[1])
	}
}

func TestRepositoryListShowEpisodeQualityVersions(t *testing.T) {
	db := newTestDB(t)
	repo := NewRepository(db)
	seedQualityVersionRows(t, repo)

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordEpisodeQualityVersionTx(tx, versionRow(1, 1, 1, 100, time.Date(2026, 8, 25, 0, 0, 0, 0, time.UTC))); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	rows, err := repo.ListShowEpisodeQualityVersions(1396)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].IntentID != 1 {
		t.Fatalf("expected exactly the show's episode version: %+v", rows)
	}

	other, err := repo.ListShowEpisodeQualityVersions(2)
	if err != nil {
		t.Fatal(err)
	}
	if len(other) != 0 {
		t.Fatalf("show 2 has no versions recorded: %+v", other)
	}
}
