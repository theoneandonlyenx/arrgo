package migration

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/subtitles"
)

func insertSubtitleProfileForTest(t *testing.T, db *sql.DB, name string, isDefault bool) int64 {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := db.Exec(
		`INSERT INTO subtitle_profiles
		 (name, enabled, languages, kinds, hearing_impaired, original_audio_aware, allow_fallback,
		  cutoff_language, embedded_policy, monitored, revision, created_at, updated_at, is_default)
		 VALUES (?, 1, '[]', '[]', 0, 0, 0, '', 'allowed', 1, 1, ?, ?, ?)`,
		name, now, now, isDefault)
	if err != nil {
		t.Fatalf("insert subtitle profile %q: %v", name, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("subtitle profile %q id: %v", name, err)
	}
	return id
}

func TestUndoKeepsPreexistingSubtitleAssignment(t *testing.T) {
	ctx := context.Background()
	env := newMigrationTestEnv(t)
	env.db.DB.SetMaxOpenConns(1)

	const profileName = "Movies EN/FR"
	profileID := insertSubtitleProfileForTest(t, env.db.DB, profileName, false)
	res, err := env.db.DB.Exec(`INSERT INTO movies (tmdb_id, title, year) VALUES (157336, 'Interstellar', 2014)`)
	if err != nil {
		t.Fatal(err)
	}
	movieID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	res, err = env.db.DB.Exec(
		`INSERT INTO subtitle_profile_assignments (owner_kind, owner_id, profile_id, monitored, profile_revision)
		 VALUES ('movie', ?, ?, 1, 1)`,
		movieID, profileID)
	if err != nil {
		t.Fatal(err)
	}
	assignmentID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}

	snapshotIDs := captureAllFixtures(t, env)
	batch, err := env.svc.Apply(ctx, Selection{
		SnapshotIDs:             snapshotIDs,
		IncludeSubtitleProfiles: true,
		IncludeMovies:           true,
		MovieTmdbIDs:            []int{157336},
	})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if err := env.svc.ProcessPendingBatchItems(ctx, batch.ID); err != nil {
		t.Fatalf("process pending items: %v", err)
	}

	if n := scalarInt(t, env.db.DB,
		`SELECT COUNT(*) FROM migration_batch_rows WHERE entity_kind = ?`, string(EntitySubtitleAssignment)); n != 0 {
		t.Fatalf("migration recorded %d subtitle assignment rows for assignments it did not create", n)
	}

	if _, err := env.svc.UndoBatch(ctx, batch.ID); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if n := scalarInt(t, env.db.DB,
		`SELECT COUNT(*) FROM subtitle_profile_assignments WHERE id = ? AND owner_kind = 'movie' AND owner_id = ? AND profile_id = ?`,
		assignmentID, movieID, profileID); n != 1 {
		t.Fatal("undo removed a subtitle assignment the migration never created")
	}
}

func TestSubtitleDefaultChangeIsRestoredByUndo(t *testing.T) {
	ctx := context.Background()
	for _, existingB := range []bool{false, true} {
		name := "new profile"
		if existingB {
			name = "existing profile"
		}
		t.Run(name, func(t *testing.T) {
			env := newMigrationTestEnv(t)
			const (
				profileA = "Movies EN/FR"
				profileB = "Anime JA Forced"
			)
			insertSubtitleProfileForTest(t, env.db.DB, profileA, true)
			if existingB {
				insertSubtitleProfileForTest(t, env.db.DB, profileB, false)
			}

			snap, err := env.svc.repo.CreateSnapshot(ctx, &Snapshot{
				SourceApp:  SourceBazarr,
				SourceMode: SourceModeArchive,
				Payload: &SnapshotPayload{
					SourceApp: SourceBazarr,
					SubtitleProfiles: []SubtitleProfileRecord{{
						Name:           profileB,
						Languages:      []subtitles.Language{{Code: "en"}},
						Kinds:          []subtitles.TrackKind{subtitles.TrackFull},
						EmbeddedPolicy: subtitles.EmbeddedAllowed,
						IsDefault:      true,
					}},
				},
			})
			if err != nil {
				t.Fatalf("create snapshot: %v", err)
			}

			batch, err := env.svc.Apply(ctx, Selection{
				SnapshotIDs:             []int64{snap.ID},
				IncludeSubtitleProfiles: true,
			})
			if err != nil {
				t.Fatalf("apply: %v", err)
			}
			if got := subtitleDefaultID(t, env, profileA); got != 0 {
				t.Fatalf("profile A is still the default after migration: %d", got)
			}
			bID := subtitleDefaultID(t, env, profileB)
			if bID == 0 {
				t.Fatal("profile B is not the default after migration")
			}
			if n := scalarInt(t, env.db.DB,
				`SELECT COUNT(*) FROM migration_batch_rows WHERE entity_kind = ? AND action = 'updated'`,
				string(EntitySubtitleProfile)); n == 0 {
				t.Fatal("migration did not record the cleared subtitle default for undo")
			}

			if _, err := env.svc.UndoBatch(ctx, batch.ID); err != nil {
				t.Fatalf("undo: %v", err)
			}
			if got := subtitleDefaultID(t, env, profileA); got == 0 {
				t.Fatal("undo did not restore the previous default subtitle profile")
			}
			if existingB {
				if got := subtitleDefaultID(t, env, profileB); got != 0 {
					t.Fatalf("undo left migrated profile B as the default: %d", got)
				}
			} else if n := scalarInt(t, env.db.DB,
				`SELECT COUNT(*) FROM subtitle_profiles WHERE name = ?`, profileB); n != 0 {
				t.Fatal("undo did not remove the profile the migration created")
			}
		})
	}
}

func subtitleDefaultID(t *testing.T, env *migrationTestEnv, name string) int64 {
	t.Helper()
	var id int64
	err := env.db.DB.QueryRow(`SELECT id FROM subtitle_profiles WHERE name = ? AND is_default = 1`, name).Scan(&id)
	if err == sql.ErrNoRows {
		return 0
	}
	if err != nil {
		t.Fatalf("read default subtitle profile %q: %v", name, err)
	}
	return id
}

func TestInsertShowRollsBackOnEpisodeFailure(t *testing.T) {
	ctx := context.Background()
	env := newMigrationTestEnv(t)
	if _, err := env.db.DB.Exec(
		`CREATE TRIGGER fail_episode_insert BEFORE INSERT ON episodes
		 BEGIN SELECT RAISE(ABORT, 'forced episode failure'); END`); err != nil {
		t.Fatal(err)
	}

	rec := ShowRecord{
		TmdbID:    424242,
		Title:     "Rollback Show",
		Monitored: true,
		Seasons:   []SeasonRecord{{SeasonNumber: 1, Monitored: true}},
		Episodes:  []EpisodeRecord{{SeasonNumber: 1, EpisodeNumber: 1, Monitored: true}},
	}
	if _, err := env.svc.insertShow(ctx, rec, rec.TmdbID, 1, "/tmp/media/shows"); err == nil {
		t.Fatal("expected episode insert to fail")
	}
	for _, table := range []string{"shows", "seasons", "episodes"} {
		if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM `+table); n != 0 {
			t.Fatalf("failed show insert left %d rows in %s", n, table)
		}
	}
}
