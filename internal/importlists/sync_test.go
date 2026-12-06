package importlists_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/importlists"
	"github.com/theoneandonlyenx/arrgo/internal/testkit"
)

type fakeProvider struct {
	items   []importlists.Item
	err     error
	calls   int
	onFetch func()
}

func (p *fakeProvider) Fetch(context.Context, importlists.List) ([]importlists.Item, error) {
	p.calls++
	if p.onFetch != nil {
		p.onFetch()
	}
	return p.items, p.err
}

type fakeLibrary struct {
	titles map[importlists.MediaType]map[int]importlists.List
	adds   int
	fail   map[int]error
}

func newFakeLibrary() *fakeLibrary {
	return &fakeLibrary{titles: map[importlists.MediaType]map[int]importlists.List{importlists.MediaMovie: {}, importlists.MediaShow: {}}}
}

func (l *fakeLibrary) Has(mediaType importlists.MediaType, tmdbID int) (bool, error) {
	_, ok := l.titles[mediaType][tmdbID]
	return ok, nil
}

func (l *fakeLibrary) Add(_ context.Context, list importlists.List, item importlists.Item) error {
	if err := l.fail[item.TmdbID]; err != nil {
		return err
	}
	l.adds++
	l.titles[list.MediaType][item.TmdbID] = list
	return nil
}

type fakeResolver struct {
	imdb map[string]int
	tvdb map[int]int
}

func (r fakeResolver) TmdbFromIMDb(_ context.Context, id string, _ importlists.MediaType) (int, error) {
	return r.imdb[id], nil
}
func (r fakeResolver) TmdbFromTVDB(_ context.Context, id int) (int, error) {
	return r.tvdb[id], nil
}

type fixture struct {
	db       *database.DB
	clock    *testkit.FakeClock
	store    *importlists.Store
	provider *fakeProvider
	library  *fakeLibrary
	service  *importlists.Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &fixture{db: db, clock: testkit.NewFakeClock(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)), provider: &fakeProvider{}, library: newFakeLibrary()}
	f.store = importlists.NewStore(db.DB, f.clock)
	f.service = f.newService()
	return f
}

// newService builds a fresh service over the same database, as a restart would.
func (f *fixture) newService() *importlists.Service {
	resolver := fakeResolver{imdb: map[string]int{"tt0111161": 278}, tvdb: map[int]int{81189: 1396}}
	return importlists.NewService(f.store, map[importlists.Kind]importlists.Provider{importlists.KindTMDbList: f.provider}, resolver, f.library, f.clock)
}

func (f *fixture) createList(t *testing.T, mediaType importlists.MediaType) *importlists.List {
	t.Helper()
	list, err := f.store.CreateList(context.Background(), importlists.ListInput{
		Name: "Favourites", Kind: importlists.KindTMDbList, Source: "42", MediaType: mediaType,
		Enabled: true, SearchOnAdd: true, SyncIntervalMinutes: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestSyncAddsMissingTitlesOnceAcrossRepeatedSyncsAndRestarts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.library.titles[importlists.MediaMovie][603] = importlists.List{}
	f.provider.items = []importlists.Item{
		{TmdbID: 550, Title: "Fight Club", Year: 1999},
		{TmdbID: 603, Title: "The Matrix", Year: 1999},
		{ImdbID: "tt0111161", Title: "The Shawshank Redemption"},
		{TmdbID: 550, Title: "Fight Club duplicate"},
		{ImdbID: "tt9999999", Title: "Unknown to TMDb"},
	}
	list := f.createList(t, importlists.MediaMovie)

	if err := f.service.SyncDue(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := f.store.GetList(ctx, list.ID)
	if got.LastStatus != importlists.StatusOK || got.LastFound != 4 || got.LastAdded != 2 || got.LastExisting != 1 || got.LastUnresolved != 1 {
		t.Fatalf("first sync = %+v", got)
	}
	if f.library.adds != 2 {
		t.Fatalf("adds = %d, want 2", f.library.adds)
	}
	if !got.NextSyncAt.Equal(f.clock.Now().Add(time.Hour)) {
		t.Fatalf("next sync = %v", got.NextSyncAt)
	}

	// Not due yet: nothing runs.
	if err := f.service.SyncDue(ctx); err != nil || f.provider.calls != 1 {
		t.Fatalf("early tick ran the provider: calls=%d err=%v", f.provider.calls, err)
	}

	// A restart rebuilds the service from the database; the schedule and outcome survive.
	f.clock.Advance(time.Hour)
	f.service = f.newService()
	if err := f.service.SyncDue(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ = f.store.GetList(ctx, list.ID)
	if f.provider.calls != 2 || f.library.adds != 2 || got.LastAdded != 0 || got.LastExisting != 3 {
		t.Fatalf("second sync duplicated adds: calls=%d adds=%d list=%+v", f.provider.calls, f.library.adds, got)
	}
}

func TestSyncSkipsExcludedTitlesPerMediaType(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.store.AddExclusion(ctx, importlists.Exclusion{MediaType: importlists.MediaMovie, TmdbID: 550, Title: "Fight Club"}); err != nil {
		t.Fatal(err)
	}
	// The same TMDb ID excluded as a show must not block the movie, and vice versa.
	if _, err := f.store.AddExclusion(ctx, importlists.Exclusion{MediaType: importlists.MediaShow, TmdbID: 603}); err != nil {
		t.Fatal(err)
	}
	f.provider.items = []importlists.Item{{TmdbID: 550}, {TmdbID: 603}}
	list := f.createList(t, importlists.MediaMovie)

	got, err := f.service.Sync(ctx, list.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastExcluded != 1 || got.LastAdded != 1 {
		t.Fatalf("sync = %+v", got)
	}
	if _, ok := f.library.titles[importlists.MediaMovie][550]; ok {
		t.Fatal("excluded movie was added")
	}

	exclusions, err := f.store.ListExclusions(ctx, importlists.MediaMovie)
	if err != nil || len(exclusions) != 1 {
		t.Fatalf("exclusions = %v, %v", exclusions, err)
	}
	if err := f.store.DeleteExclusion(ctx, exclusions[0].ID); err != nil {
		t.Fatal(err)
	}
	if got, _ = f.service.Sync(ctx, list.ID); got.LastAdded != 1 || got.LastExcluded != 0 {
		t.Fatalf("after removing the exclusion = %+v", got)
	}
}

func TestSyncResolvesShowsByTVDBID(t *testing.T) {
	f := newFixture(t)
	f.provider.items = []importlists.Item{{TvdbID: 81189, Title: "Breaking Bad"}}
	list := f.createList(t, importlists.MediaShow)
	got, err := f.service.Sync(context.Background(), list.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastAdded != 1 || f.library.titles[importlists.MediaShow][1396].ID != list.ID {
		t.Fatalf("sync = %+v", got)
	}
}

func TestSyncRecordsFailuresAndKeepsOtherListsRunning(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	failing := f.createList(t, importlists.MediaMovie)
	f.provider.err = errors.New("list is private")
	if err := f.service.SyncDue(ctx); err == nil {
		t.Fatal("want the provider error from SyncDue")
	}
	got, _ := f.store.GetList(ctx, failing.ID)
	if got.LastStatus != importlists.StatusError || !strings.Contains(got.LastError, "list is private") {
		t.Fatalf("failed sync = %+v", got)
	}
	if !got.NextSyncAt.After(f.clock.Now()) {
		t.Fatal("a failed list must wait for its interval instead of retrying every tick")
	}

	// One title failing to add still adds the rest and reports the failure.
	f.provider.err = nil
	f.provider.items = []importlists.Item{{TmdbID: 1, Title: "Broken"}, {TmdbID: 2}}
	f.library.fail = map[int]error{1: errors.New("tmdb down")}
	got, err := f.service.Sync(ctx, failing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastStatus != importlists.StatusError || got.LastAdded != 1 || !strings.Contains(got.LastError, `"Broken"`) {
		t.Fatalf("partial sync = %+v", got)
	}
}

func TestSyncDueSkipsDisabledLists(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	list := f.createList(t, importlists.MediaMovie)
	in := importlists.ListInput{Name: list.Name, Kind: list.Kind, Source: list.Source, MediaType: list.MediaType, Enabled: false, SyncIntervalMinutes: 60}
	if _, err := f.store.UpdateList(ctx, list.ID, in); err != nil {
		t.Fatal(err)
	}
	if err := f.service.SyncDue(ctx); err != nil || f.provider.calls != 0 {
		t.Fatalf("disabled list synced: calls=%d err=%v", f.provider.calls, err)
	}
}

func TestShutdownLeavesListDue(t *testing.T) {
	f := newFixture(t)
	list := f.createList(t, importlists.MediaMovie)
	ctx, cancel := context.WithCancel(context.Background())
	f.provider.onFetch = cancel
	f.provider.err = context.Canceled
	_ = f.service.SyncDue(ctx)
	if f.provider.calls != 1 {
		t.Fatalf("provider calls = %d", f.provider.calls)
	}
	got, _ := f.store.GetList(context.Background(), list.ID)
	if got.LastStatus != importlists.StatusPending || got.NextSyncAt.After(f.clock.Now()) {
		t.Fatalf("cancelled sync changed the schedule: %+v", got)
	}
	f.provider.onFetch, f.provider.err = nil, nil
	if err := f.service.SyncDue(context.Background()); err != nil || f.provider.calls != 2 {
		t.Fatalf("list was not retried after the restart: calls=%d err=%v", f.provider.calls, err)
	}
}

func TestSyncSkipsTVDBExcludedShowsWithoutResolving(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.store.AddExclusion(ctx, importlists.Exclusion{MediaType: importlists.MediaShow, TvdbID: 81189, Title: "Breaking Bad"}); err != nil {
		t.Fatal(err)
	}
	f.provider.items = []importlists.Item{{TvdbID: 81189, Title: "Breaking Bad"}}
	list := f.createList(t, importlists.MediaShow)
	got, err := f.service.Sync(ctx, list.ID)
	if err != nil || got.LastExcluded != 1 || got.LastAdded != 0 || got.LastFound != 1 {
		t.Fatalf("sync = %+v, %v", got, err)
	}
}

func TestListInputValidation(t *testing.T) {
	valid := importlists.ListInput{Name: "x", Kind: importlists.KindIMDbList, Source: "ls012345678", MediaType: importlists.MediaMovie}
	if err := valid.Normalize(); err != nil || valid.SyncIntervalMinutes != importlists.DefaultSyncInterval || valid.Monitor != importlists.MonitorAll {
		t.Fatalf("valid input: %v %+v", err, valid)
	}
	cases := map[string]func(*importlists.ListInput){
		"empty name":           func(in *importlists.ListInput) { in.Name = " " },
		"unknown kind":         func(in *importlists.ListInput) { in.Kind = "letterboxd" },
		"bad media type":       func(in *importlists.ListInput) { in.MediaType = "book" },
		"bad imdb source":      func(in *importlists.ListInput) { in.Source = "https://imdb.com/list/ls1" },
		"source on sourceless": func(in *importlists.ListInput) { in.Kind = importlists.KindTraktPopular },
		"collection of shows": func(in *importlists.ListInput) {
			in.Kind, in.Source, in.MediaType = importlists.KindTMDbCollection, "10", importlists.MediaShow
		},
		"relative root":         func(in *importlists.ListInput) { in.RootFolderPath = "movies" },
		"interval too short":    func(in *importlists.ListInput) { in.SyncIntervalMinutes = 5 },
		"show monitor on movie": func(in *importlists.ListInput) { in.Monitor = importlists.MonitorFuture },
	}
	for name, mutate := range cases {
		in := valid
		mutate(&in)
		if err := in.Normalize(); !errors.Is(err, importlists.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestExclusionStoreIsIdempotent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var store importlists.ExclusionStore = f.store
	first, err := store.AddExclusion(ctx, importlists.Exclusion{MediaType: importlists.MediaShow, TmdbID: 1396, TvdbID: 81189, Title: "Breaking Bad", Year: 2008})
	if err != nil {
		t.Fatal(err)
	}
	again, err := store.AddExclusion(ctx, importlists.Exclusion{MediaType: importlists.MediaShow, TmdbID: 1396, TvdbID: 81189, Title: "Other"})
	if err != nil || again.ID != first.ID || again.Title != "Breaking Bad" {
		t.Fatalf("second add = %+v, %v", again, err)
	}
	if _, err := store.AddExclusion(ctx, importlists.Exclusion{MediaType: importlists.MediaShow}); !errors.Is(err, importlists.ErrInvalid) {
		t.Fatalf("missing tmdb id: %v", err)
	}
	if _, err := store.GetExclusion(ctx, first.ID+100); !errors.Is(err, importlists.ErrNotFound) {
		t.Fatalf("missing exclusion: %v", err)
	}
	all, _ := store.ListExclusions(ctx, "")
	if len(all) != 1 || all[0].TvdbID != 81189 {
		t.Fatalf("all = %+v", all)
	}
	if err := store.DeleteExclusion(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteExclusion(ctx, first.ID); !errors.Is(err, importlists.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestCredentialsRoundTrip(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	empty, err := f.store.GetCredentials(ctx, importlists.ProviderTrakt)
	if err != nil || empty.ClientID != "" || empty.Provider != importlists.ProviderTrakt {
		t.Fatalf("empty = %+v, %v", empty, err)
	}
	c := &importlists.Credentials{Provider: importlists.ProviderTrakt, ClientID: "id", ClientSecret: "secret", AccessToken: "token", ExpiresAt: f.clock.Now().Add(time.Hour)}
	if err := f.store.SaveCredentials(ctx, c); err != nil {
		t.Fatal(err)
	}
	c.AccessToken = "rotated"
	if err := f.store.SaveCredentials(ctx, c); err != nil {
		t.Fatal(err)
	}
	got, _ := f.store.GetCredentials(ctx, importlists.ProviderTrakt)
	if got.AccessToken != "rotated" || got.ClientSecret != "secret" || !got.ExpiresAt.Equal(c.ExpiresAt) {
		t.Fatalf("got = %+v", got)
	}
}

func TestRequestSyncMakesListDue(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	list := f.createList(t, importlists.MediaMovie)
	if err := f.service.SyncDue(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.RequestSync(ctx, list.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.service.SyncDue(ctx); err != nil || f.provider.calls != 2 {
		t.Fatalf("requested sync did not run: calls=%d err=%v", f.provider.calls, err)
	}
	if _, err := f.service.RequestSync(ctx, list.ID+1); !errors.Is(err, importlists.ErrNotFound) {
		t.Fatalf("unknown list: %v", err)
	}
}
