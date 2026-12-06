package resolver

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/naming"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
)

func setup(t *testing.T) (*database.DB, *Resolver, *settings.Service) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	st := settings.NewService(db.DB)
	return db, New(db, st.Get), st
}

func exec(t *testing.T, db *database.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// attempt stores an intent, candidate and attempt, returning the attempt id.
func attempt(t *testing.T, db *database.DB, key, parsed string) int64 {
	t.Helper()
	exec(t, db, `INSERT INTO fulfillment_intents (id, media_type, external_key, title, state, created_at, updated_at) VALUES (1,'movie',?,'x','wanted','t','t')`, key)
	exec(t, db, `INSERT INTO fulfillment_search_runs (id, intent_id, trigger, query, state, started_at) VALUES (1,1,'t','q','done','t')`)
	exec(t, db, `INSERT INTO fulfillment_release_candidates (id, search_run_id, info_hash, indexer, title, parsed) VALUES (1,1,'h','i','t',?)`, parsed)
	exec(t, db, `INSERT INTO fulfillment_download_attempts (id, intent_id, candidate_id, attempt_number, state) VALUES (1,1,1,1,'queued')`)
	return 1
}

func TestMovieUsesMetadataAndCandidate(t *testing.T) {
	db, r, st := setup(t)
	exec(t, db, `INSERT INTO movies (tmdb_id, title, year, imdb_id) VALUES (603, 'The Matrix', 1999, 'tt0133093')`)
	id := attempt(t, db, "tmdb:603", `{"release":{"Source":"WEB-DL","Resolution":"1080p","Codec":"x265","Group":"GRP"},"warnings":null,"confidence":1}`)
	cfg := naming.Default()
	cfg.MovieFile = "{Movie Title} ({Release Year}) {Quality Full} {Release Group}"
	if err := naming.Save(st.Set, cfg); err != nil {
		t.Fatal(err)
	}
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:603", Title: "matrix", Year: 1}
	got, err := r.Destination(context.Background(), intent, id, "/dl/a.MKV", nil, "/lib")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join("/lib", "The Matrix (1999)", "The Matrix (1999) WEBDL-1080p GRP.mkv")
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestMovieFallsBackToIntent(t *testing.T) {
	_, r, _ := setup(t)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:9", Title: "Foo", Year: 2001}
	got, err := r.Destination(context.Background(), intent, 99, "/dl/a.mp4", nil, "/lib")
	if err != nil || got != filepath.Join("/lib", "Foo (2001)", "Foo (2001).mp4") {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestEpisodeDailyAndMulti(t *testing.T) {
	db, r, _ := setup(t)
	exec(t, db, `INSERT INTO shows (id, tmdb_id, title, year, series_type) VALUES (1, 77, 'Late Show', 2015, 'daily')`)
	exec(t, db, `INSERT INTO seasons (id, show_id, season_number) VALUES (1,1,1)`)
	exec(t, db, `INSERT INTO episodes (show_id, season_id, season_number, episode_number, title, air_date) VALUES (1,1,1,1,'Pilot','2020-01-02T00:00:00Z')`)
	exec(t, db, `INSERT INTO episodes (show_id, season_id, season_number, episode_number, title, air_date) VALUES (1,1,1,2,'Two','2020-01-03')`)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeEpisode, ExternalKey: "tmdb:77:s1e1", Title: "Late Show S01E01"}
	got, err := r.Destination(context.Background(), intent, 99, "/dl/a.mkv", []parser.EpisodeRef{{Season: 1, Episode: 1}}, "/lib")
	if err != nil || got != filepath.Join("/lib", "Late Show", "Season 1", "Late Show - 2020-01-02.mkv") {
		t.Fatalf("got %q, %v", got, err)
	}
	exec(t, db, `UPDATE shows SET series_type='standard'`)
	got, err = r.Destination(context.Background(), intent, 99, "/dl/a.mkv", []parser.EpisodeRef{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}}, "/lib")
	if err != nil || !strings.HasSuffix(got, filepath.Join("Season 1", "Late Show - S01E01-E02.mkv")) {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestRejectsRelativeRootAndMissingExtension(t *testing.T) {
	_, r, _ := setup(t)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:9", Title: "Foo"}
	if _, err := r.Destination(context.Background(), intent, 1, "/dl/a.mkv", nil, "lib"); err == nil {
		t.Fatal("relative root accepted")
	}
	if _, err := r.Destination(context.Background(), intent, 1, "/dl/a", nil, "/lib"); err == nil {
		t.Fatal("missing extension accepted")
	}
}
