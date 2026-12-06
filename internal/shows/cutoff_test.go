package shows

import (
	"fmt"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

func TestCutoffUnmetEpisodes(t *testing.T) {
	db := newTestDB(t)
	t.Cleanup(func() { db.Close() })
	qualitySvc := quality.NewService(quality.NewRepository(db))
	svc := NewService(db, nil, nil, qualitySvc, nil, nil, nil)
	fulfillRepo := fulfillment.NewRepository(db.DB)
	// Profile 3 (HD-720p, cutoff Bluray-720p) has upgrades turned off.
	if _, err := db.Exec(`UPDATE quality_profiles SET upgrade_allowed=0 WHERE id=3`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	nowText := now.Format(time.RFC3339)

	addShow := func(tmdbID int, title string, monitored bool, profileID int) *Show {
		t.Helper()
		show := &Show{TmdbID: tmdbID, Title: title, Year: 2008, Monitored: monitored, QualityProfileID: profileID, RootFolderPath: "/shows", WatchOrder: WatchOrderStandard}
		if err := svc.repo.Create(show); err != nil {
			t.Fatal(err)
		}
		return show
	}
	// seed adds an episode and its intent; qualityID 0 records no version.
	seed := func(show *Show, season, episode int, title string, monitored bool, state fulfillment.IntentState, qualityID int) int64 {
		t.Helper()
		if err := svc.repo.ReplaceInventory(show.ID, []Season{{SeasonNumber: season}}, []Episode{{SeasonNumber: season, EpisodeNumber: episode, Title: title}}); err != nil {
			t.Fatal(err)
		}
		ep, err := svc.repo.Episode(show.ID, season, episode)
		if err != nil || ep == nil {
			t.Fatalf("episode: %v", err)
		}
		if err := svc.repo.SetEpisodeMonitored(ep.ID, monitored); err != nil {
			t.Fatal(err)
		}
		intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeEpisode, ExternalKey: fmt.Sprintf("tmdb:%d:s%de%d", show.TmdbID, season, episode), Title: show.Title, Monitored: true, State: state, PolicyVersion: 1, CreatedAt: now, UpdatedAt: now}
		if err := fulfillRepo.CreateIntent(intent); err != nil {
			t.Fatal(err)
		}
		if qualityID == 0 {
			return intent.ID
		}
		src, dst := fmt.Sprintf("/tmp/src-%d.mkv", intent.ID), fmt.Sprintf("/shows/dst-%d.mkv", intent.ID)
		res, err := db.Exec(`INSERT INTO fulfillment_download_attempts (intent_id,attempt_number,state,downloader_hash,info_hash) VALUES (?,1,'attempt.imported',?,?)`, intent.ID, fmt.Sprintf("hash%d", intent.ID), fmt.Sprintf("info%d", intent.ID))
		if err != nil {
			t.Fatal(err)
		}
		attemptID, _ := res.LastInsertId()
		res, err = db.Exec(`INSERT INTO fulfillment_import_plans (intent_id,attempt_id,source_path,destination_path,requested_mode,size_bytes,state,created_at,updated_at) VALUES (?,?,?,?,'copy',1,'committed',?,?)`, intent.ID, attemptID, src, dst, nowText, nowText)
		if err != nil {
			t.Fatal(err)
		}
		planID, _ := res.LastInsertId()
		res, err = db.Exec(`INSERT INTO fulfillment_imported_media_files (intent_id,attempt_id,import_plan_id,source_path,path,size_bytes,mode,imported_at) VALUES (?,?,?,?,?,1,'copy',?)`, intent.ID, attemptID, planID, src, dst, nowText)
		if err != nil {
			t.Fatal(err)
		}
		mediaID, _ := res.LastInsertId()
		if _, err := db.Exec(`INSERT INTO episode_quality_versions (intent_id,attempt_id,imported_media_id,quality_id,parsed_evidence,profile_id,profile_version,is_current,created_at) VALUES (?,?,?,?,'{}',1,1,1,?)`, intent.ID, attemptID, mediaID, qualityID, nowText); err != nil {
			t.Fatal(err)
		}
		return intent.ID
	}

	bb := addShow(1396, "Breaking Bad", true, 2)
	pilot := seed(bb, 1, 1, "Pilot", true, fulfillment.IntentFulfilled, 9)
	tenth := seed(bb, 1, 10, "", true, fulfillment.IntentFulfilled, 6)
	atCutoff := seed(bb, 1, 2, "", true, fulfillment.IntentFulfilled, 11)
	seed(bb, 1, 3, "", true, fulfillment.IntentFulfilled, 14)
	unmonitored := seed(bb, 1, 4, "", false, fulfillment.IntentFulfilled, 9)
	wanted := seed(bb, 1, 5, "", true, fulfillment.IntentWanted, 9)
	seed(bb, 1, 6, "", true, fulfillment.IntentFulfilled, 1)
	seed(bb, 1, 7, "", true, fulfillment.IntentFulfilled, 0)
	alias := seed(addShow(13, "alias", true, 2), 2, 1, "", true, fulfillment.IntentFulfilled, 9)
	seed(addShow(139, "No Upgrades", true, 3), 1, 1, "", true, fulfillment.IntentFulfilled, 5)
	offShow := seed(addShow(1397, "Unmonitored Show", false, 2), 1, 1, "", true, fulfillment.IntentFulfilled, 9)

	list, err := svc.CutoffUnmet()
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, e := range list {
		ids = append(ids, e.IntentID)
	}
	if fmt.Sprint(ids) != fmt.Sprint([]int64{alias, pilot, tenth}) {
		t.Fatalf("intents = %v, want %v", ids, []int64{alias, pilot, tenth})
	}
	got := list[1]
	if got.ShowID != bb.ID || got.ShowTitle != "Breaking Bad" || got.Season != 1 || got.Episode != 1 || got.EpisodeTitle != "Pilot" || got.ProfileName != "HD-1080p" || got.CurrentQuality != "WEBDL-1080p" || got.CutoffQuality != "Remux-1080p" {
		t.Fatalf("row = %+v", got)
	}

	for intentID, want := range map[int64]bool{pilot: true, alias: true, atCutoff: false, unmonitored: false, wanted: false, offShow: false, 9999: false} {
		ok, err := svc.WantsUpgrade(intentID)
		if err != nil || ok != want {
			t.Errorf("WantsUpgrade(%d) = %v, %v; want %v", intentID, ok, err, want)
		}
	}
}
