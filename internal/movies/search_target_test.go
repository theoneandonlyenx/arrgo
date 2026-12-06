package movies

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

func countingIdentityTMDb(t *testing.T, code int, calls *atomic.Int32) *tmdb.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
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

func movieTarget(tmdbID int, title string, year int) (*fulfillment.Intent, *indexer.Target) {
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:" + strconv.Itoa(tmdbID), Title: title, Year: year}
	return intent, &indexer.Target{Kind: indexer.TargetMovie, Titles: []string{title}, Year: year, TmdbID: tmdbID}
}

func TestSearchTargetFillsMovieIdentityWithAliases(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	var calls atomic.Int32
	svc := NewService(db, &config.Config{}, nil, countingIdentityTMDb(t, http.StatusOK, &calls), nil, nil, nil, nil)
	synced := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	if err := svc.repo.Create(&Movie{TmdbID: 94329, Title: "The Raid", Year: 2011, QualityProfileID: 1, RootFolderPath: "/movies",
		OriginalTitle: "Serbuan maut", OriginalLanguage: "id", ImdbID: "tt1899353", RuntimeMinutes: 101,
		AlternateTitles: []string{"Serbuan Maut", "The Raid: Redemption", "the raid"}, IdentitySyncedAt: synced}); err != nil {
		t.Fatal(err)
	}

	intent, target := movieTarget(94329, "The Raid Redemption", 2012)
	if err := svc.SearchTarget(context.Background(), intent, target); err != nil {
		t.Fatal(err)
	}

	want := indexer.Target{Kind: indexer.TargetMovie, Titles: []string{"The Raid", "Serbuan maut", "The Raid: Redemption"}, Year: 2011,
		OriginalLanguage: "Indonesian", RuntimeMinutes: 101, ImdbID: "tt1899353", TmdbID: 94329}
	if !reflect.DeepEqual(*target, want) {
		t.Fatalf("target = %+v, want %+v", *target, want)
	}
	if calls.Load() != 0 {
		t.Fatalf("tmdb calls = %d, want none for a synced movie", calls.Load())
	}
}

func TestSearchTargetKeepsSnapshotTitleWhenMovieMissing(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	intent, target := movieTarget(1, "Unknown Movie", 2020)
	if err := svc.SearchTarget(context.Background(), intent, target); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(target.Titles, []string{"Unknown Movie"}) || target.Year != 2020 {
		t.Fatalf("target = %+v, want the intent snapshot", *target)
	}
}

func TestSearchTargetLazySyncsMovieIdentityOnce(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	var calls atomic.Int32
	svc := NewService(db, &config.Config{}, nil, countingIdentityTMDb(t, http.StatusOK, &calls), nil, nil, nil, nil)
	if err := svc.repo.Create(&Movie{TmdbID: 194, Title: "Amélie", Year: 2001, QualityProfileID: 1, RootFolderPath: "/movies"}); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		intent, target := movieTarget(194, "Amélie", 2001)
		if err := svc.SearchTarget(context.Background(), intent, target); err != nil {
			t.Fatal(err)
		}
		if want := []string{"Amélie", "Le Fabuleux Destin d'Amélie Poulain", "Die fabelhafte Welt der Amélie"}; !reflect.DeepEqual(target.Titles, want) {
			t.Fatalf("titles = %q, want %q", target.Titles, want)
		}
		if target.OriginalLanguage != "French" || target.RuntimeMinutes != 122 || target.ImdbID != "tt0211915" {
			t.Fatalf("target = %+v", *target)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("tmdb calls = %d, want exactly one lazy sync", calls.Load())
	}
}

func TestSearchTargetLazySyncFailureKeepsStoredTarget(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	var calls atomic.Int32
	svc := NewService(db, &config.Config{}, nil, countingIdentityTMDb(t, http.StatusInternalServerError, &calls), nil, nil, nil, nil)
	if err := svc.repo.Create(&Movie{TmdbID: 194, Title: "Amélie", Year: 2001, QualityProfileID: 1, RootFolderPath: "/movies"}); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		intent, target := movieTarget(194, "Amelie", 2001)
		if err := svc.SearchTarget(context.Background(), intent, target); err != nil {
			t.Fatalf("tmdb outage failed the search: %v", err)
		}
		want := indexer.Target{Kind: indexer.TargetMovie, Titles: []string{"Amélie"}, Year: 2001, TmdbID: 194}
		if !reflect.DeepEqual(*target, want) {
			t.Fatalf("target = %+v, want %+v", *target, want)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("tmdb calls = %d, want one attempt", calls.Load())
	}
}

type aliasAdapter struct{ torrents []indexer.Torrent }

func (a *aliasAdapter) Descriptor() indexer.Descriptor {
	return indexer.Descriptor{Kind: "fixture", Categories: []string{indexer.CategoryMovies}, Paged: true}
}
func (a *aliasAdapter) Probe(context.Context) error { return nil }
func (a *aliasAdapter) Search(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
	return a.torrents, nil
}

const aliasReleaseHash = "0123456789abcdef0123456789abcdef01234567"

var aliasRelease = indexer.Torrent{Name: "Serbuan.Maut.2011.1080p.BluRay.x264-GRP", Magnet: "magnet:?xt=urn:btih:" + aliasReleaseHash, Source: "fixture", Seeds: 20, SizeBytes: 6 << 30}

func newAliasSearch(t *testing.T, db *database.DB, adapter *aliasAdapter) (*fulfillment.Repository, *fulfillment.SearchService, *quality.Service) {
	t.Helper()
	repo := fulfillment.NewRepository(db.DB)
	qualitySvc := quality.NewService(quality.NewRepository(db))
	indexerRepo := indexer.NewRepository(db.DB)
	if _, err := indexerRepo.SaveConfiguration(context.Background(), indexer.Configuration{Kind: "fixture", Name: "fixture", BaseURL: "https://indexer.example", Enabled: true, RateLimit: time.Millisecond, Timeout: time.Second}); err != nil {
		t.Fatal(err)
	}
	managed := indexer.NewService(indexerRepo, indexer.NewRegistry(map[string]indexer.Factory{"fixture": func(indexer.Configuration) (indexer.Indexer, error) { return adapter, nil }}), fulfillment.RealClock{})
	if err := managed.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	search, err := fulfillment.NewSearchService(repo, fulfillment.NewEngine(repo, fulfillment.RealClock{}, nil), managed, qualitySvc, fulfillment.RealClock{}, fulfillment.DefaultSourceReliabilityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	return repo, search, qualitySvc
}

func seedAliasMovie(t *testing.T, svc *Service, repo *fulfillment.Repository) *fulfillment.Intent {
	t.Helper()
	if err := svc.repo.Create(&Movie{TmdbID: 94329, Title: "The Raid", Year: 2011, QualityProfileID: 1, RootFolderPath: "/movies", IdentitySyncedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:94329", Title: "The Raid", Year: 2011, Monitored: true,
		QualityProfileID: 1, RootFolderPath: "/movies", State: fulfillment.IntentWanted, Reason: fulfillment.ReasonIntentCreated, PolicyVersion: 1, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	return intent
}

func storeAlias(t *testing.T, svc *Service) {
	t.Helper()
	movie, err := svc.repo.GetByTmdbID(94329)
	if err != nil || movie == nil {
		t.Fatalf("get movie: %v", err)
	}
	movie.OriginalTitle = "Serbuan maut"
	movie.AlternateTitles = []string{"Serbuan maut"}
	if err := svc.repo.UpdateIdentity(movie); err != nil {
		t.Fatal(err)
	}
}

func TestSearchAcceptsAlternativeTitleOnlyWithStoredAlias(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	repo, search, _ := newAliasSearch(t, db, &aliasAdapter{torrents: []indexer.Torrent{aliasRelease}})
	search.SetTargetResolver(svc.SearchTarget)
	intent := seedAliasMovie(t, svc, repo)

	result, err := search.Search(context.Background(), intent.ID, fulfillment.TriggerManual, fulfillment.ActorSystem, "no-alias")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Reservoir) != 1 || result.Reservoir[0].Accepted || result.Reservoir[0].RejectReason != "identity_mismatch" {
		t.Fatalf("without the alias the release must be rejected as identity_mismatch, got %+v", result.Reservoir)
	}

	storeAlias(t, svc)
	result, err = search.Search(context.Background(), intent.ID, fulfillment.TriggerManual, fulfillment.ActorSystem, "with-alias")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Reservoir) != 1 || !result.Reservoir[0].Accepted {
		t.Fatalf("the stored alias must make the release acceptable, got %+v", result.Reservoir)
	}
}

func TestReRankStaleUsesEnrichedMovieTarget(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	repo, search, qualitySvc := newAliasSearch(t, db, &aliasAdapter{})
	search.SetTargetResolver(svc.SearchTarget)
	intent := seedAliasMovie(t, svc, repo)
	storeAlias(t, svc)
	profile, err := qualitySvc.Get(1)
	if err != nil || profile == nil {
		t.Fatalf("profile: %v", err)
	}
	raw := `[{"name":"Serbuan.Maut.2011.1080p.BluRay.x264-GRP","magnet":"magnet:?xt=urn:btih:` + aliasReleaseHash + `","source":"fixture","sizeBytes":6442450944,"seeds":20}]`
	if err := repo.UpsertReservoirEntry(&fulfillment.CandidateReservoirEntry{IntentID: intent.ID, InfoHash: aliasReleaseHash, Title: aliasRelease.Name, Raw: raw,
		PolicyVersion: profile.PolicyVersion - 1, FirstSeenAt: time.Now(), LastSeenAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	if _, err := search.ReRankStale(context.Background()); err != nil {
		t.Fatal(err)
	}

	entries, err := repo.ListReservoirByIntent(intent.ID)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %d (%v), want 1", len(entries), err)
	}
	if !entries[0].Accepted {
		t.Fatalf("re-rank rejected the alias release (%s); it must evaluate against the enriched target", entries[0].RejectReason)
	}
}
