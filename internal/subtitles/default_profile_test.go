package subtitles

import (
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"path/filepath"
	"testing"
)

func defaultProfileFixture(t *testing.T) (*database.DB, *Repository, int64, int64) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err = db.Exec(`INSERT INTO movies (tmdb_id,title,year) VALUES (601,'Film',2024)`); err != nil {
		t.Fatal(err)
	}
	var movieID int64
	if err = db.QueryRow(`SELECT id FROM movies WHERE tmdb_id=601`).Scan(&movieID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_intents (media_type,external_key,title,year,state,created_at,updated_at) VALUES ('movie','tmdb:601','Film',2024,'intent_fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key='tmdb:601'`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,path,size_bytes,kind,verified_at,content_digest) VALUES (?,?,0,'movie','2026-01-01T00:00:00Z','version-a')`, intentID, filepath.Join(t.TempDir(), "Film.2024.1080p.BluRay.x264-GRP.mkv")); err != nil {
		t.Fatal(err)
	}
	return db, NewRepository(db.DB), movieID, intentID
}

func englishProfile(name string) *SubtitleProfile {
	return &SubtitleProfile{Name: name, Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}, EmbeddedPolicy: EmbeddedAllowed}
}

func TestFirstProfileBecomesDefault(t *testing.T) {
	_, r, _, _ := defaultProfileFixture(t)
	first := englishProfile("English")
	if err := r.CreateProfile(first); err != nil {
		t.Fatal(err)
	}
	if !first.IsDefault {
		t.Fatal("first profile is not the default")
	}
	second := englishProfile("Spanish")
	if err := r.CreateProfile(second); err != nil {
		t.Fatal(err)
	}
	if second.IsDefault {
		t.Fatal("second profile took the default")
	}
	current, err := r.DefaultProfile()
	if err != nil || current == nil || current.ID != first.ID {
		t.Fatalf("default=%#v err=%v", current, err)
	}
}

func TestSetDefaultProfileClearsPrevious(t *testing.T) {
	_, r, _, _ := defaultProfileFixture(t)
	first, second := englishProfile("English"), englishProfile("Spanish")
	if err := r.CreateProfile(first); err != nil {
		t.Fatal(err)
	}
	if err := r.CreateProfile(second); err != nil {
		t.Fatal(err)
	}
	if err := r.SetDefaultProfile(second.ID); err != nil {
		t.Fatal(err)
	}
	profiles, err := r.ListProfiles()
	if err != nil {
		t.Fatal(err)
	}
	for _, profile := range profiles {
		if profile.IsDefault != (profile.ID == second.ID) {
			t.Fatalf("profile %d default=%v", profile.ID, profile.IsDefault)
		}
	}
}

func TestDeletingDefaultPromotesRemainingProfile(t *testing.T) {
	_, r, _, _ := defaultProfileFixture(t)
	first, second := englishProfile("English"), englishProfile("Spanish")
	if err := r.CreateProfile(first); err != nil {
		t.Fatal(err)
	}
	if err := r.CreateProfile(second); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteProfile(first.ID); err != nil {
		t.Fatal(err)
	}
	current, err := r.DefaultProfile()
	if err != nil || current == nil || current.ID != second.ID {
		t.Fatalf("default=%#v err=%v", current, err)
	}
	if err = r.DeleteProfile(second.ID); err != nil {
		t.Fatal(err)
	}
	current, err = r.DefaultProfile()
	if err != nil || current != nil {
		t.Fatalf("default=%#v err=%v", current, err)
	}
}

func TestUnassignedMediaEvaluatesAgainstDefault(t *testing.T) {
	db, r, _, intentID := defaultProfileFixture(t)
	s := NewService(r)
	profile := englishProfile("English")
	if err := r.CreateProfile(profile); err != nil {
		t.Fatal(err)
	}
	if err := s.EvaluateIntent(intentID); err != nil {
		t.Fatal(err)
	}
	var mediaID int64
	if err := db.QueryRow(`SELECT id FROM fulfillment_verified_media_files WHERE intent_id=?`, intentID).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	wanted, err := r.ListWanted(mediaID)
	if err != nil || len(wanted) != 1 || wanted[0].State != StateWanted {
		t.Fatalf("wanted=%#v err=%v", wanted, err)
	}
	operations, err := r.ListOperations(mediaID)
	if err != nil || len(operations) != 1 || operations[0].Action != "search" {
		t.Fatalf("operations=%#v err=%v", operations, err)
	}
}

func TestExplicitAssignmentOverridesDefault(t *testing.T) {
	_, r, movieID, intentID := defaultProfileFixture(t)
	fallback, override := englishProfile("English"), englishProfile("Spanish")
	if err := r.CreateProfile(fallback); err != nil {
		t.Fatal(err)
	}
	if err := r.CreateProfile(override); err != nil {
		t.Fatal(err)
	}
	if err := r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: override.ID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	resolved, err := r.ProfileForIntent(intentID)
	if err != nil || resolved == nil || resolved.ID != override.ID {
		t.Fatalf("resolved=%#v err=%v", resolved, err)
	}
}
