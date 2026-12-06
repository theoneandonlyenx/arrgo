package movies

import (
	"fmt"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

// seedImportedVersion records the attempt, import plan and imported file a
// current quality version row must reference.
func seedImportedVersion(t *testing.T, db *database.DB, intentID int64, insertVersion string, owner any, qualityID int) {
	t.Helper()
	now := "2026-08-25T00:00:00Z"
	src := fmt.Sprintf("/tmp/src-%d.mkv", intentID)
	dst := fmt.Sprintf("/media/dst-%d.mkv", intentID)
	res, err := db.Exec(`INSERT INTO fulfillment_download_attempts (intent_id,attempt_number,state,downloader_hash,info_hash) VALUES (?,1,'attempt.imported',?,?)`, intentID, fmt.Sprintf("hash%d", intentID), fmt.Sprintf("info%d", intentID))
	if err != nil {
		t.Fatal(err)
	}
	attemptID, _ := res.LastInsertId()
	res, err = db.Exec(`INSERT INTO fulfillment_import_plans (intent_id,attempt_id,source_path,destination_path,requested_mode,size_bytes,state,created_at,updated_at) VALUES (?,?,?,?,'copy',1,'committed',?,?)`, intentID, attemptID, src, dst, now, now)
	if err != nil {
		t.Fatal(err)
	}
	planID, _ := res.LastInsertId()
	res, err = db.Exec(`INSERT INTO fulfillment_imported_media_files (intent_id,attempt_id,import_plan_id,source_path,path,size_bytes,mode,imported_at) VALUES (?,?,?,?,?,1,'copy',?)`, intentID, attemptID, planID, src, dst, now)
	if err != nil {
		t.Fatal(err)
	}
	mediaID, _ := res.LastInsertId()
	if _, err := db.Exec(insertVersion, owner, attemptID, mediaID, qualityID, now); err != nil {
		t.Fatal(err)
	}
}

func TestCutoffUnmetMovies(t *testing.T) {
	db := newTestDB(t)
	t.Cleanup(func() { db.Close() })
	qualitySvc := quality.NewService(quality.NewRepository(db))
	svc := NewService(db, nil, nil, nil, qualitySvc, nil, nil, nil)
	fulfillRepo := fulfillment.NewRepository(db.DB)
	// Profile 3 (HD-720p, cutoff Bluray-720p) has upgrades turned off.
	if _, err := db.Exec(`UPDATE quality_profiles SET upgrade_allowed=0 WHERE id=3`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	seed := func(tmdbID int, title string, monitored bool, profileID int, state fulfillment.IntentState, qualityID int) int64 {
		t.Helper()
		movie := &Movie{TmdbID: tmdbID, Title: title, Year: 2021, Monitored: monitored, QualityProfileID: profileID}
		if err := svc.repo.Create(movie); err != nil {
			t.Fatal(err)
		}
		intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: fmt.Sprintf("tmdb:%d", tmdbID), Title: title, Year: 2021, Monitored: monitored, State: state, PolicyVersion: 1, CreatedAt: now, UpdatedAt: now}
		if err := fulfillRepo.CreateIntent(intent); err != nil {
			t.Fatal(err)
		}
		movie.FulfillmentIntentID = intent.ID
		if err := svc.repo.Update(movie); err != nil {
			t.Fatal(err)
		}
		if qualityID != 0 {
			seedImportedVersion(t, db, intent.ID, `INSERT INTO movie_quality_versions (movie_id,attempt_id,imported_media_id,quality_id,parsed_evidence,profile_id,profile_version,is_current,created_at) VALUES (?,?,?,?,'{}',1,1,1,?)`, movie.ID, qualityID)
		}
		return intent.ID
	}
	dune := seed(1, "dune", true, 2, fulfillment.IntentFulfilled, 9)
	arrival := seed(2, "Arrival", true, 2, fulfillment.IntentFulfilled, 6)
	atCutoff := seed(3, "At Cutoff", true, 2, fulfillment.IntentFulfilled, 11)
	seed(4, "Above Cutoff", true, 2, fulfillment.IntentFulfilled, 14)
	seed(5, "No Upgrades", true, 3, fulfillment.IntentFulfilled, 5)
	unmonitored := seed(6, "Unmonitored", false, 2, fulfillment.IntentFulfilled, 9)
	wanted := seed(7, "Still Wanted", true, 2, fulfillment.IntentWanted, 9)
	seed(8, "Unknown Quality", true, 2, fulfillment.IntentFulfilled, 1)
	seed(9, "No Version", true, 2, fulfillment.IntentFulfilled, 0)

	list, err := svc.CutoffUnmet()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].IntentID != arrival || list[1].IntentID != dune {
		t.Fatalf("list = %+v, want Arrival then dune", list)
	}
	got := list[1]
	if got.Title != "dune" || got.Year != 2021 || got.MovieID == 0 || got.ProfileName != "HD-1080p" || got.CurrentQuality != "WEBDL-1080p" || got.CutoffQuality != "Remux-1080p" {
		t.Fatalf("row = %+v", got)
	}

	for intentID, want := range map[int64]bool{dune: true, atCutoff: false, unmonitored: false, wanted: false, 9999: false} {
		ok, err := svc.WantsUpgrade(intentID)
		if err != nil || ok != want {
			t.Errorf("WantsUpgrade(%d) = %v, %v; want %v", intentID, ok, err, want)
		}
	}
}
