package shows

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

const identityShowJSON = `{
  "id": 1429,
  "name": "Attack on Titan",
  "original_name": "進撃の巨人",
  "original_language": "ja",
  "origin_country": ["JP"],
  "episode_run_time": [0, 24],
  "first_air_date": "2013-04-07",
  "status": "Ended",
  "seasons": [{"season_number": 1, "episode_count": 2}],
  "alternative_titles": {"results": [{"iso_3166_1": "JP", "title": "Shingeki no Kyojin", "type": "romaji"}, {"iso_3166_1": "US", "title": "ATTACK ON TITAN", "type": ""}]},
  "translations": {"translations": [{"iso_639_1": "fr", "data": {"name": "L'Attaque des Titans"}}]}
}`

const identitySeasonJSON = `{
  "id": 3781,
  "season_number": 1,
  "episodes": [
    {"id": 1, "season_number": 1, "episode_number": 1, "name": "To You, 2,000 Years From Now", "air_date": "2013-04-07", "runtime": 25},
    {"id": 2, "season_number": 1, "episode_number": 2, "name": "That Day", "air_date": "2013-04-14", "runtime": 24}
  ]
}`

var identityShowAliases = []string{"進撃の巨人", "Shingeki no Kyojin", "L'Attaque des Titans"}

func newIdentityTMDb(t *testing.T, fail *atomic.Bool) *tmdb.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail != nil && fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		switch r.URL.Path {
		case "/tv/1429":
			_, _ = w.Write([]byte(identityShowJSON))
		case "/tv/1429/external_ids":
			_, _ = w.Write([]byte(`{"id": 1429, "imdb_id": "tt2560140", "tvdb_id": 267440}`))
		case "/tv/1429/season/1":
			_, _ = w.Write([]byte(identitySeasonJSON))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := tmdb.NewClient("test")
	client.SetBaseURL(server.URL)
	return client
}

func assertShowIdentity(t *testing.T, s *Show, syncedAt time.Time) {
	t.Helper()
	if s.OriginalTitle != "進撃の巨人" || s.OriginalLanguage != "ja" || s.EpisodeRuntimeMinutes != 24 {
		t.Fatalf("identity = %q %q %d", s.OriginalTitle, s.OriginalLanguage, s.EpisodeRuntimeMinutes)
	}
	if !reflect.DeepEqual(s.OriginCountries, []string{"JP"}) || !reflect.DeepEqual(s.AlternateTitles, identityShowAliases) {
		t.Fatalf("countries/aliases = %q %q", s.OriginCountries, s.AlternateTitles)
	}
	if !s.IdentitySyncedAt.Equal(syncedAt) {
		t.Fatalf("identity synced at = %v, want %v", s.IdentitySyncedAt, syncedAt)
	}
}

func TestLifecycleMetadataSyncStoresIdentity(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newIdentityTMDb(t, nil), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)

	if _, err := svc.Add(&Show{TmdbID: 1429, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows"}); err != nil {
		t.Fatal(err)
	}

	byTmdb, err := svc.repo.GetByTmdbID(1429)
	if err != nil || byTmdb == nil {
		t.Fatalf("get by tmdb: %v", err)
	}
	assertShowIdentity(t, byTmdb, clock.now)
	list, err := svc.repo.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %d", err, len(list))
	}
	assertShowIdentity(t, &list[0], clock.now)

	episodes, err := svc.repo.Episodes(byTmdb.ID)
	if err != nil || len(episodes) != 2 {
		t.Fatalf("episodes: %v %d", err, len(episodes))
	}
	if episodes[0].RuntimeMinutes != 25 || episodes[1].RuntimeMinutes != 24 {
		t.Fatalf("episode runtimes = %d %d", episodes[0].RuntimeMinutes, episodes[1].RuntimeMinutes)
	}
	episode, err := svc.repo.Episode(byTmdb.ID, 1, 2)
	if err != nil || episode == nil || episode.RuntimeMinutes != 24 {
		t.Fatalf("episode: %v %+v", err, episode)
	}
}

func TestLifecycleRefreshOutageKeepsStoredIdentity(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	var fail atomic.Bool
	svc := NewService(db, &config.Config{}, newIdentityTMDb(t, &fail), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)
	if _, err := svc.Add(&Show{TmdbID: 1429, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows"}); err != nil {
		t.Fatal(err)
	}

	fail.Store(true)
	if err := svc.RefreshIntake(&Show{TmdbID: 1429, Title: "Attack on Titan", Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows"}); err != nil {
		t.Fatal(err)
	}

	show, err := svc.repo.GetByTmdbID(1429)
	if err != nil {
		t.Fatal(err)
	}
	if show.MetadataStatus != "tmdb_degraded" {
		t.Fatalf("metadata status = %q, want tmdb_degraded", show.MetadataStatus)
	}
	assertShowIdentity(t, show, clock.now)
}

func TestShowSyncIdentityStoresMetadataForUnsyncedShow(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, newIdentityTMDb(t, nil), nil, nil, nil, nil)
	if err := svc.repo.Create(&Show{TmdbID: 1429, Title: "Attack on Titan", ImdbID: "tt2560140", QualityProfileID: 1, RootFolderPath: "/shows", WatchOrder: WatchOrderStandard}); err != nil {
		t.Fatal(err)
	}
	before, err := svc.repo.GetByTmdbID(1429)
	if err != nil || !before.IdentitySyncedAt.IsZero() || len(before.AlternateTitles) != 0 || len(before.OriginCountries) != 0 {
		t.Fatalf("seeded show already synced: %v %+v", err, before)
	}

	start := time.Now().Add(-time.Second)
	if err := svc.SyncIdentity(context.Background(), 1429); err != nil {
		t.Fatal(err)
	}

	after, err := svc.repo.GetByTmdbID(1429)
	if err != nil {
		t.Fatal(err)
	}
	if after.IdentitySyncedAt.Before(start) {
		t.Fatalf("identity synced at = %v, want after %v", after.IdentitySyncedAt, start)
	}
	assertShowIdentity(t, after, after.IdentitySyncedAt)
	if after.Title != "Attack on Titan" || after.ImdbID != "tt2560140" || after.RootFolderPath != "/shows" {
		t.Fatalf("sync changed non-identity fields: %+v", after)
	}
}

func TestShowSyncIdentityFailsWithoutClientOrOnFetchError(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	for name, client := range map[string]*tmdb.Client{"no client": nil, "fetch error": newIdentityTMDb(t, &fail)} {
		t.Run(name, func(t *testing.T) {
			db := newTestDB(t)
			defer db.Close()
			svc := NewService(db, &config.Config{}, client, nil, nil, nil, nil)
			if err := svc.repo.Create(&Show{TmdbID: 1429, Title: "Attack on Titan", QualityProfileID: 1, RootFolderPath: "/shows", WatchOrder: WatchOrderStandard}); err != nil {
				t.Fatal(err)
			}

			if err := svc.SyncIdentity(context.Background(), 1429); err == nil {
				t.Fatal("SyncIdentity succeeded, want error")
			}

			show, err := svc.repo.GetByTmdbID(1429)
			if err != nil {
				t.Fatal(err)
			}
			if !show.IdentitySyncedAt.IsZero() || show.OriginalTitle != "" {
				t.Fatalf("failed sync stored identity: %+v", show)
			}
		})
	}
}
