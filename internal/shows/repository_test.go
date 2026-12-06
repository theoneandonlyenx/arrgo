package shows

import (
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

func newTestDB(t *testing.T) *database.DB {
	t.Helper()
	cfg := config.DatabaseConfig{Path: ":memory:"}
	db, err := database.New(cfg)
	if err != nil {
		t.Fatalf("Failed to create database: %v", err)
	}
	return db
}

func TestRepositoryShowLifecycle(t *testing.T) {
	db := newTestDB(t)
	repo := NewRepository(db)

	s := &Show{TmdbID: 1396, Title: "Breaking Bad", Year: 2008, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", WatchOrder: WatchOrderStandard}
	if err := repo.Create(s); err != nil {
		t.Fatal(err)
	}
	if s.ID == 0 {
		t.Fatal("create did not assign id")
	}

	got, err := repo.Get(s.ID)
	if err != nil || got == nil {
		t.Fatalf("get failed: %v", err)
	}
	if got.Title != "Breaking Bad" || got.WatchOrder != WatchOrderStandard || !got.Monitored {
		t.Fatalf("unexpected show: %+v", got)
	}

	byTmdb, err := repo.GetByTmdbID(1396)
	if err != nil || byTmdb == nil || byTmdb.ID != s.ID {
		t.Fatalf("get by tmdb failed: %v", err)
	}

	miss, err := repo.Get(9999)
	if err != nil || miss != nil {
		t.Fatalf("missing get should be (nil,nil): %v %v", miss, err)
	}

	got.Monitored = false
	got.WatchOrder = WatchOrderAir
	if err := repo.Update(got); err != nil {
		t.Fatal(err)
	}
	again, _ := repo.Get(s.ID)
	if again.Monitored || again.WatchOrder != WatchOrderAir {
		t.Fatalf("update did not persist: %+v", again)
	}
}

func TestRepositoryReplaceInventoryPreservesFlags(t *testing.T) {
	db := newTestDB(t)
	repo := NewRepository(db)

	s := &Show{TmdbID: 1396, Title: "Breaking Bad", Year: 2008}
	if err := repo.Create(s); err != nil {
		t.Fatal(err)
	}

	abs1 := 1
	ep1 := Episode{SeasonNumber: 1, EpisodeNumber: 1, AbsoluteNumber: &abs1, Title: "Pilot", AirDate: "2008-01-20"}
	ep2 := Episode{SeasonNumber: 1, EpisodeNumber: 2, Title: "Cat's in the Bag"}
	if err := repo.ReplaceInventory(s.ID, []Season{{SeasonNumber: 1, AiredEpisodeCount: 7}}, []Episode{ep1, ep2}); err != nil {
		t.Fatal(err)
	}

	seasons, err := repo.Seasons(s.ID)
	if err != nil || len(seasons) != 1 || seasons[0].AiredEpisodeCount != 7 {
		t.Fatalf("unexpected seasons: %v %v", seasons, err)
	}
	episodes, err := repo.Episodes(s.ID)
	if err != nil || len(episodes) != 2 {
		t.Fatalf("unexpected episodes: %v %v", episodes, err)
	}

	// Preserve monitored flags: mark episode 1 monitored, then refresh.
	if _, err := db.Exec(`UPDATE episodes SET monitored = 1 WHERE show_id = ? AND season_number = 1 AND episode_number = 1`, s.ID); err != nil {
		t.Fatal(err)
	}
	ep1b := ep1
	ep1b.Title = "Pilot (Remastered)"
	if err := repo.ReplaceInventory(s.ID, []Season{{SeasonNumber: 1, AiredEpisodeCount: 7}}, []Episode{ep1b, ep2}); err != nil {
		t.Fatal(err)
	}
	episodes, _ = repo.Episodes(s.ID)
	if episodes[0].Title != "Pilot (Remastered)" || !episodes[0].Monitored {
		t.Fatalf("refresh lost metadata or monitored flag: %+v", episodes[0])
	}
}

func TestRepositoryBackfill(t *testing.T) {
	db := newTestDB(t)
	repo := NewRepository(db)

	s := &Show{TmdbID: 1396, Title: "Breaking Bad"}
	if err := repo.Create(s); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := db.Exec(`INSERT INTO fulfillment_intents (media_type, external_key, title, monitored, quality_profile_id, root_folder_path, state, policy_version, created_at, updated_at) VALUES ('show', 'tmdb:1396', 'Breaking Bad', 1, 1, '/shows', 'wanted', 1, ?, ?)`, now, now)
	if err != nil {
		t.Fatal(err)
	}
	intentID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Backfill(s.ID, intentID); err != nil {
		t.Fatal(err)
	}
	got, _ := repo.Get(s.ID)
	if got.FulfillmentIntentID != intentID {
		t.Fatalf("backfill did not set intent: %+v", got)
	}
	byIntent, err := repo.GetByFulfillmentIntentID(intentID)
	if err != nil || byIntent == nil || byIntent.ID != s.ID {
		t.Fatalf("get by intent failed: %v", err)
	}
}

func TestRepositorySeriesType(t *testing.T) {
	repo := NewRepository(newTestDB(t))
	s := &Show{TmdbID: 5, Title: "A", Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", WatchOrder: WatchOrderStandard}
	if err := repo.Create(s); err != nil {
		t.Fatal(err)
	}
	got, _ := repo.Get(s.ID)
	if got.SeriesType != SeriesTypeStandard {
		t.Fatalf("default series type %q", got.SeriesType)
	}
	got.SeriesType = SeriesTypeAnime
	if err := repo.Update(got); err != nil {
		t.Fatal(err)
	}
	if again, _ := repo.Get(s.ID); again.SeriesType != SeriesTypeAnime {
		t.Fatalf("series type not persisted: %q", again.SeriesType)
	}
}
