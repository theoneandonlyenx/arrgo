package movies

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

const identityMovieJSON = `{
  "id": 194,
  "title": "Amélie",
  "original_title": "Le Fabuleux Destin d'Amélie Poulain",
  "original_language": "fr",
  "imdb_id": "tt0211915",
  "runtime": 122,
  "release_date": "2001-04-25",
  "status": "Released",
  "alternative_titles": {"titles": [{"iso_3166_1": "US", "title": "Amelie", "type": ""}, {"iso_3166_1": "GB", "title": "amélie", "type": ""}]},
  "translations": {"translations": [{"iso_639_1": "de", "data": {"title": "Die fabelhafte Welt der Amélie"}}]}
}`

var identityMovieAliases = []string{"Le Fabuleux Destin d'Amélie Poulain", "Amelie", "Die fabelhafte Welt der Amélie"}

func newIdentityTMDb(t *testing.T, code int) *tmdb.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		if code == http.StatusOK {
			_, _ = w.Write([]byte(identityMovieJSON))
		}
	}))
	t.Cleanup(server.Close)
	client := tmdb.NewClient("test")
	client.SetBaseURL(server.URL)
	return client
}

func assertMovieIdentity(t *testing.T, m *Movie, syncedAt time.Time) {
	t.Helper()
	if m.OriginalTitle != "Le Fabuleux Destin d'Amélie Poulain" || m.OriginalLanguage != "fr" || m.ImdbID != "tt0211915" || m.RuntimeMinutes != 122 {
		t.Fatalf("identity = %q %q %q %d", m.OriginalTitle, m.OriginalLanguage, m.ImdbID, m.RuntimeMinutes)
	}
	if !reflect.DeepEqual(m.AlternateTitles, identityMovieAliases) {
		t.Fatalf("alternate titles = %q", m.AlternateTitles)
	}
	if !m.IdentitySyncedAt.Equal(syncedAt) {
		t.Fatalf("identity synced at = %v, want %v", m.IdentitySyncedAt, syncedAt)
	}
}

func TestLifecycleRefreshStoresIdentity(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{Media: config.MediaConfig{MoviesPath: "/movies"}}, nil, newIdentityTMDb(t, http.StatusOK), nil, nil, nil, nil)
	configureLifecycle(t, svc, svc.repo, clock)

	movie := &Movie{TmdbID: 194, Monitored: true}
	if err := svc.Add(movie, false); err != nil {
		t.Fatal(err)
	}

	byTmdb, err := svc.repo.GetByTmdbID(194)
	if err != nil || byTmdb == nil {
		t.Fatalf("get by tmdb: %v", err)
	}
	assertMovieIdentity(t, byTmdb, clock.now)
	byID, err := svc.repo.Get(byTmdb.ID)
	if err != nil || byID == nil {
		t.Fatalf("get: %v", err)
	}
	assertMovieIdentity(t, byID, clock.now)
	list, err := svc.repo.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %d", err, len(list))
	}
	assertMovieIdentity(t, &list[0], clock.now)
}

func TestSyncIdentityStoresMetadataForUnsyncedMovie(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, nil, newIdentityTMDb(t, http.StatusOK), nil, nil, nil, nil)
	if err := svc.repo.Create(&Movie{TmdbID: 194, Title: "Amélie", Year: 2001, QualityProfileID: 1, RootFolderPath: "/movies"}); err != nil {
		t.Fatal(err)
	}
	before, err := svc.repo.GetByTmdbID(194)
	if err != nil || !before.IdentitySyncedAt.IsZero() || len(before.AlternateTitles) != 0 {
		t.Fatalf("seeded movie already synced: %v %+v", err, before)
	}

	start := time.Now().Add(-time.Second)
	if err := svc.SyncIdentity(context.Background(), 194); err != nil {
		t.Fatal(err)
	}

	after, err := svc.repo.GetByTmdbID(194)
	if err != nil {
		t.Fatal(err)
	}
	if after.IdentitySyncedAt.Before(start) {
		t.Fatalf("identity synced at = %v, want after %v", after.IdentitySyncedAt, start)
	}
	assertMovieIdentity(t, after, after.IdentitySyncedAt)
	if after.Title != "Amélie" || after.QualityProfileID != 1 || after.RootFolderPath != "/movies" {
		t.Fatalf("sync changed non-identity fields: %+v", after)
	}
}

func TestSyncIdentityFailsWithoutClientOrOnFetchError(t *testing.T) {
	for name, client := range map[string]*tmdb.Client{"no client": nil, "fetch error": newIdentityTMDb(t, http.StatusInternalServerError)} {
		t.Run(name, func(t *testing.T) {
			db := newTestDB(t)
			defer db.Close()
			svc := NewService(db, &config.Config{}, nil, client, nil, nil, nil, nil)
			if err := svc.repo.Create(&Movie{TmdbID: 194, Title: "Amélie", QualityProfileID: 1, RootFolderPath: "/movies"}); err != nil {
				t.Fatal(err)
			}

			if err := svc.SyncIdentity(context.Background(), 194); err == nil {
				t.Fatal("SyncIdentity succeeded, want error")
			}

			movie, err := svc.repo.GetByTmdbID(194)
			if err != nil {
				t.Fatal(err)
			}
			if !movie.IdentitySyncedAt.IsZero() || movie.OriginalTitle != "" {
				t.Fatalf("failed sync stored identity: %+v", movie)
			}
		})
	}
}

func TestSyncIdentityStopsWaitingWhenContextEnds(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	client := tmdb.NewClient("test")
	client.SetBaseURL(server.URL)
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, nil, client, nil, nil, nil, nil)
	if err := svc.repo.Create(&Movie{TmdbID: 194, Title: "Amélie", QualityProfileID: 1, RootFolderPath: "/movies"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	if err := svc.SyncIdentity(ctx, 194); err == nil {
		t.Fatal("SyncIdentity succeeded, want error")
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("SyncIdentity waited %s after its context ended", elapsed)
	}
}
