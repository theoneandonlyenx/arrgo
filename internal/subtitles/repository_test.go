package subtitles

import (
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"testing"
)

func TestProfileRepositoryRoundTrip(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	r := NewRepository(db.DB)
	p := SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}, EmbeddedPolicy: EmbeddedAllowed}
	if err := r.CreateProfile(&p); err != nil {
		t.Fatal(err)
	}
	profiles, err := r.ListProfiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 1 || profiles[0].Name != p.Name {
		t.Fatalf("profiles=%#v", profiles)
	}
}

func TestProviderRejectsArbitraryURL(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := NewRepository(db.DB).UpsertProvider(&ProviderConfig{Name: "bad", Kind: "opensubtitles", BaseURL: "http://127.0.0.1", Enabled: true}); err == nil {
		t.Fatal("expected SSRF-safe provider rejection")
	}
}

func TestProfileAssignmentTracksProfileRevision(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	r := NewRepository(db.DB)
	p := SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}, EmbeddedPolicy: EmbeddedAllowed}
	if err := r.CreateProfile(&p); err != nil {
		t.Fatal(err)
	}
	a := ProfileAssignment{OwnerKind: "movie", OwnerID: 42, ProfileID: p.ID, Monitored: true}
	if err := r.AssignProfile(&a); err != nil {
		t.Fatal(err)
	}
	if a.ProfileRevision != p.Revision {
		t.Fatalf("assignment=%#v profile=%#v", a, p)
	}
}

func TestProfileForMovieIntentUsesOwnerAssignment(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	r := NewRepository(db.DB)
	if _, err = db.Exec(`INSERT INTO movies (tmdb_id,title,year) VALUES (99,'Film',2024)`); err != nil {
		t.Fatal(err)
	}
	var movieID int64
	if err = db.QueryRow(`SELECT id FROM movies WHERE tmdb_id=99`).Scan(&movieID); err != nil {
		t.Fatal(err)
	}
	p := SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}, EmbeddedPolicy: EmbeddedAllowed}
	if err = r.CreateProfile(&p); err != nil {
		t.Fatal(err)
	}
	if err = r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: p.ID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_intents (media_type,external_key,title,state,created_at,updated_at) VALUES ('movie','tmdb:99','Film','intent_fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key='tmdb:99'`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	got, err := r.ProfileForIntent(intentID)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.ID != p.ID {
		t.Fatalf("profile=%#v", got)
	}
}
