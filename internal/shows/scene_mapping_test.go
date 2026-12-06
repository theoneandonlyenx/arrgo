package shows

import (
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

func TestSceneMappingRoundTrip(t *testing.T) {
	db := newTestDB(t)
	t.Cleanup(func() { db.Close() })
	repo := NewRepository(db)
	show := &Show{TmdbID: 131041, Title: "BLUE LOCK", Monitored: true, QualityProfileID: 1, RootFolderPath: "/tv"}
	if err := repo.Create(show); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 14, 0, 0, 0, 0, time.UTC)

	if got, err := repo.ListSceneMappings(show.ID); err != nil || len(got) != 0 {
		t.Fatalf("mappings = %v (%v), want none", got, err)
	}
	if err := repo.SetSceneMapping(show.ID, 2, 24, now); err != nil {
		t.Fatal(err)
	}
	got, err := repo.ListSceneMappings(show.ID)
	if err != nil || len(got) != 1 || got[0].SceneSeason != 2 || got[0].EpisodeOffset != 24 {
		t.Fatalf("mappings = %+v (%v), want scene season 2 offset 24", got, err)
	}

	if err := repo.SetSceneMapping(show.ID, 2, 25, now); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.ListSceneMappings(show.ID)
	if len(got) != 1 || got[0].EpisodeOffset != 25 {
		t.Fatalf("mappings = %+v, want the offset replaced in place", got)
	}

	if err := repo.SetSceneMapping(show.ID, 0, 5, now); err == nil {
		t.Fatal("scene season 0 must be rejected")
	}
	if err := repo.SetSceneMapping(show.ID, 2, -1, now); err == nil {
		t.Fatal("negative offset must be rejected")
	}

	if err := repo.DeleteSceneMapping(show.ID, 2); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.ListSceneMappings(show.ID); len(got) != 0 {
		t.Fatalf("mappings = %+v, want none after delete", got)
	}
}

func TestSetSceneMappingMarksReservoirStale(t *testing.T) {
	db := newTestDB(t)
	t.Cleanup(func() { db.Close() })
	repo := NewRepository(db)
	frepo := fulfillment.NewRepository(db.DB)
	show := &Show{TmdbID: 131041, Title: "BLUE LOCK", Monitored: true, QualityProfileID: 1, RootFolderPath: "/tv"}
	if err := repo.Create(show); err != nil {
		t.Fatal(err)
	}
	intent := &fulfillment.Intent{
		MediaType: fulfillment.MediaTypeEpisode, ExternalKey: "tmdb:131041:s1e29", Title: "BLUE LOCK S01E29",
		RootFolderPath: "/tv", State: fulfillment.IntentWanted, Reason: fulfillment.ReasonIntentCreated,
		QualityProfileID: 1, PolicyVersion: 1, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := frepo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	if err := frepo.UpsertReservoirEntry(&fulfillment.CandidateReservoirEntry{
		IntentID: intent.ID, InfoHash: "aabbccddeeff00112233445566778899aabbccdd",
		Title: "BLUE LOCK S02E05", Raw: "[]", PolicyVersion: 7,
		FirstSeenAt: time.Now(), LastSeenAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	svc := &Service{repo: repo}
	svc.lifecycle = &Lifecycle{fulfillmentRepo: frepo}
	if err := svc.SetSceneMapping(show.ID, 2, 24, time.Now()); err != nil {
		t.Fatal(err)
	}

	entries, err := frepo.ListReservoirByIntent(intent.ID)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %d (%v), want 1", len(entries), err)
	}
	if entries[0].PolicyVersion != 0 {
		t.Fatalf("reservoir policy version = %d, want 0 so the next re-rank re-evaluates it",
			entries[0].PolicyVersion)
	}
}
