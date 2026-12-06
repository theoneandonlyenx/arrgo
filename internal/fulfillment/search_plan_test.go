package fulfillment

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

func planTexts(queries []plannedQuery) []string {
	texts := make([]string, 0, len(queries))
	for _, query := range queries {
		texts = append(texts, query.text)
	}
	return texts
}

func TestPlanSearchPrimaryQueries(t *testing.T) {
	cases := []struct {
		name   string
		target indexer.Target
		want   []string
	}{
		{"punctuated movie", indexer.Target{Kind: indexer.TargetMovie, Titles: []string{"Mission: Impossible - Dead Reckoning Part One"}, Year: 2023},
			[]string{"Mission Impossible Dead Reckoning Part One 2023", "Mission Impossible Dead Reckoning Part One"}},
		{"apostrophe movie", indexer.Target{Kind: indexer.TargetMovie, Titles: []string{"Ocean's Eleven"}, Year: 2001},
			[]string{"Oceans Eleven 2001", "Oceans Eleven"}},
		{"diacritic movie", indexer.Target{Kind: indexer.TargetMovie, Titles: []string{"Amélie"}, Year: 2001},
			[]string{"Amelie 2001", "Amelie"}},
		{"movie without year", indexer.Target{Kind: indexer.TargetMovie, Titles: []string{"Amélie"}},
			[]string{"Amelie"}},
		{"episode", indexer.Target{Kind: indexer.TargetEpisode, Titles: []string{"The Office"}, Season: 2, Episode: 5},
			[]string{"The Office S02E05", "The Office S02", "The Office"}},
		{"ampersand episode", indexer.Target{Kind: indexer.TargetEpisode, Titles: []string{"Law & Order"}, Season: 1, Episode: 1},
			[]string{"Law and Order S01E01", "Law and Order S01", "Law and Order"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := planTexts(planSearch(tc.target).primary); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("primary = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPlanSearchBroadenStage(t *testing.T) {
	movie := planSearch(indexer.Target{Kind: indexer.TargetMovie, Titles: []string{"Spirited Away", "千と千尋の神隠し", "Sen to Chihiro no Kamikakushi", "Chihiro's Reise ins Zauberland"}, Year: 2001})
	want := []string{"Spirited Away 2001", "Spirited Away", "Sen to Chihiro no Kamikakushi 2001", "Chihiros Reise ins Zauberland 2001"}
	if got := planTexts(movie.broaden); !reflect.DeepEqual(got, want) {
		t.Fatalf("broaden = %q, want %q", got, want)
	}
	for i, query := range movie.broaden {
		if wantPage := map[bool]int{true: 2, false: 1}[i < 2]; query.options.Page != wantPage {
			t.Fatalf("broaden %d page = %d, want %d", i, query.options.Page, wantPage)
		}
	}

	aliases := planSearch(indexer.Target{Kind: indexer.TargetMovie, Titles: []string{"Movie", "movie", "One", "Two", "Three", "Four"}, Year: 2020})
	if got := planTexts(aliases.broaden[2:]); !reflect.DeepEqual(got, []string{"One 2020", "Two 2020", "Three 2020"}) {
		t.Fatalf("alias queries = %q", got)
	}

	episode := planSearch(indexer.Target{Kind: indexer.TargetEpisode, Titles: []string{"Show", "Alias Show"}, Season: 1, Episode: 2, AbsoluteEpisode: 7, AirDate: "2020-03-04"})
	want = []string{"Show 07", "Show E07", "Show 2020 03 04", "Show 200304", "Show S01E02", "Show S01", "Show", "Alias Show S01E02"}
	if got := planTexts(episode.broaden); !reflect.DeepEqual(got, want) {
		t.Fatalf("episode broaden = %q, want %q", got, want)
	}

	// Releases of a show with hundreds of episodes pad numbers to its width ("E001").
	longRunner := planSearch(indexer.Target{Kind: indexer.TargetEpisode, Titles: []string{"Dash Club"}, Season: 1, Episode: 1, AbsoluteEpisode: 1, SeasonEpisodeCount: 833, AirDate: "2010-07-11"})
	want = []string{"Dash Club 001", "Dash Club E001", "Dash Club 2010 07 11", "Dash Club 100711"}
	if got := planTexts(longRunner.broaden[:4]); !reflect.DeepEqual(got, want) {
		t.Fatalf("long-runner broaden = %q, want %q", got, want)
	}
}

func TestPlanSearchStructuredOptions(t *testing.T) {
	episode := planSearch(indexer.Target{Kind: indexer.TargetEpisode, Titles: []string{"The Office", "Office US"}, ImdbID: "tt0386676", TmdbID: 2316, TvdbID: 73244, Season: 2, Episode: 5, Year: 2005})
	ids := indexer.SearchOptions{MediaKind: "episode", ImdbID: "tt0386676", TmdbID: 2316, TvdbID: 73244, Page: 1}
	exact, season, bare := ids, ids, indexer.SearchOptions{MediaKind: "episode", Page: 1}
	exact.Season, exact.Episode = 2, 5
	season.Season = 2
	if got := []indexer.SearchOptions{episode.primary[0].options, episode.primary[1].options, episode.primary[2].options}; !reflect.DeepEqual(got, []indexer.SearchOptions{exact, season, bare}) {
		t.Fatalf("episode options = %+v", got)
	}
	if alias := episode.broaden[len(episode.broaden)-1]; alias.text != "Office US S02E05" || alias.options != bare {
		t.Fatalf("alias query = %+v", alias)
	}
	if paged := episode.broaden[1].options; paged.Page != 2 || paged.Season != 2 || paged.Episode != 0 || paged.TmdbID != 2316 {
		t.Fatalf("page 2 season options = %+v", paged)
	}

	movie := planSearch(indexer.Target{Kind: indexer.TargetMovie, Titles: []string{"Dune"}, ImdbID: "tt1160419", TmdbID: 438631, Year: 2021})
	dated := indexer.SearchOptions{MediaKind: "movie", ImdbID: "tt1160419", TmdbID: 438631, Year: 2021, Page: 1}
	if movie.primary[0].options != dated || movie.primary[1].options != (indexer.SearchOptions{MediaKind: "movie", Page: 1}) {
		t.Fatalf("movie options = %+v", movie.primary)
	}
}

func TestSearchPlanRunsEveryPrimaryQuery(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(_ context.Context, query string, _ indexer.SearchOptions) ([]indexer.Torrent, error) {
		if query == "Test Show" {
			return []indexer.Torrent{validStrategyTorrent("Test.Show.S05.1080p.WEB-DL")}, nil
		}
		return nil, nil
	}}
	_, repo, service, _, _, _ := newSearchFixture(t, adapter)
	intent := mustCreateIntent(t, repo, newEpisodeIntent("tmdb:100:s5e1", "Test Show S05E01"))
	result, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "third-primary")
	if err != nil {
		t.Fatal(err)
	}
	want := []strategyCall{{"Test Show S05E01", indexer.CategoryTV, 1}, {"Test Show S05", indexer.CategoryTV, 1}, {"Test Show", indexer.CategoryTV, 1}}
	if calls := adapter.Calls(); !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %#v", calls)
	}
	if got := attemptActions(result.Attempts); !reflect.DeepEqual(got, []string{"next_query", "next_query", "stop_accepted_candidate"}) {
		t.Fatalf("next actions = %q", got)
	}
	if result.Run.Query != "Test Show S05E01" || len(result.Reservoir) != 1 || !result.Reservoir[0].Accepted {
		t.Fatalf("result = %#v", result)
	}
}

func TestSearchPlanAcceptsCandidateFromAliasQuery(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(_ context.Context, query string, _ indexer.SearchOptions) ([]indexer.Torrent, error) {
		if query == "Prova Film 2026" {
			return []indexer.Torrent{validStrategyTorrent("Prova.Film.2026.1080p")}, nil
		}
		return nil, nil
	}}
	_, _, service, intent, _, _ := newSearchFixture(t, adapter)
	service.SetTargetResolver(func(_ context.Context, _ *Intent, target *indexer.Target) error {
		target.Titles = append(target.Titles, "Prova Film")
		return nil
	})
	result, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "alias")
	if err != nil {
		t.Fatal(err)
	}
	want := []strategyCall{{"Test Movie 2026", "movies", 1}, {"Test Movie", "movies", 1}, {"Test Movie 2026", "movies", 2}, {"Test Movie", "movies", 2}, {"Prova Film 2026", "movies", 1}}
	if calls := adapter.Calls(); !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %#v", calls)
	}
	if got := attemptActions(result.Attempts); !reflect.DeepEqual(got, []string{"next_query", "broaden", "next_query", "next_query", "stop_accepted_candidate"}) {
		t.Fatalf("next actions = %q", got)
	}
	if len(result.Reservoir) != 1 || !result.Reservoir[0].Accepted || result.Run.State != SearchCompleted {
		t.Fatalf("result = %#v", result)
	}
}

func TestSearchPlanContactsUnpagedAdapterOncePerQuery(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", unpaged: true, search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return nil, nil
	}}
	_, repo, service, intent, _, _ := newSearchFixture(t, adapter)
	result, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "unpaged")
	if err != nil {
		t.Fatal(err)
	}
	if calls := adapter.Calls(); !reflect.DeepEqual(calls, []strategyCall{{"Test Movie 2026", "movies", 1}, {"Test Movie", "movies", 1}}) {
		t.Fatalf("calls = %#v", calls)
	}
	if len(result.Attempts) != 2 || result.Attempts[1].NextAction != "broaden" || result.Run.State != SearchCompleted {
		t.Fatalf("result = %#v", result)
	}
	if got, err := repo.GetIntent(intent.ID); err != nil || got.Reason != ReasonSearchEmpty {
		t.Fatalf("intent = %#v, %v", got, err)
	}

	failing := &strategyAdapter{name: "fixture", unpaged: true, search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return nil, errors.New("down")
	}}
	_, _, service, intent, _, _ = newSearchFixture(t, failing)
	result, err = service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "unpaged-failing")
	if err != nil {
		t.Fatal(err)
	}
	if len(failing.Calls()) != 2 || result.Run.State != SearchFailed {
		t.Fatalf("calls = %#v run = %#v", failing.Calls(), result.Run)
	}
}

func TestSearchPlanSiblingEpisodesShareSeasonQueryCache(t *testing.T) {
	searchSiblings := func(t *testing.T, adapter *strategyAdapter) int {
		t.Helper()
		_, repo, service, _, _, _ := newSearchFixture(t, adapter)
		for _, key := range []string{"tmdb:100:s5e1", "tmdb:100:s5e2"} {
			intent := mustCreateIntent(t, repo, newEpisodeIntent(key, "Test Show S05E0"+key[len(key)-1:]))
			if _, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, key); err != nil {
				t.Fatal(err)
			}
		}
		seasonContacts := 0
		for _, call := range adapter.Calls() {
			if call.query == "Test Show S05" && call.page == 1 {
				seasonContacts++
			}
		}
		return seasonContacts
	}

	healthy := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return nil, nil
	}}
	if got := searchSiblings(t, healthy); got != 1 {
		t.Fatalf("season query contacts = %d, want 1; calls = %#v", got, healthy.Calls())
	}

	failing := &strategyAdapter{name: "fixture", search: func(_ context.Context, query string, _ indexer.SearchOptions) ([]indexer.Torrent, error) {
		if query == "Test Show S05" {
			return nil, errors.New("down")
		}
		return nil, nil
	}}
	if got := searchSiblings(t, failing); got != 2 {
		t.Fatalf("failed season query contacts = %d, want 2; calls = %#v", got, failing.Calls())
	}
}

func attemptActions(attempts []*SearchQueryAttempt) []string {
	actions := make([]string, 0, len(attempts))
	for _, attempt := range attempts {
		actions = append(actions, attempt.NextAction)
	}
	return actions
}

func TestPlanSearchSkipsTitlesThatCleanToNothing(t *testing.T) {
	empty := planSearch(indexer.Target{Kind: indexer.TargetEpisode, Titles: []string{"!!!"}, Season: 1, Episode: 2, AbsoluteEpisode: 7, AirDate: "2020-03-04"})
	if len(empty.primary) != 0 || len(empty.broaden) != 0 || empty.firstQuery() != "" {
		t.Fatalf("plan = %+v, want no queries", empty)
	}
	aliased := planSearch(indexer.Target{Kind: indexer.TargetMovie, Titles: []string{"!!!", "Alias"}, Year: 2020})
	if len(aliased.primary) != 0 || !reflect.DeepEqual(planTexts(aliased.broaden), []string{"Alias 2020"}) || aliased.firstQuery() != "Alias 2020" {
		t.Fatalf("plan = %+v, want only the alias query", aliased)
	}
}

func TestSearchWithNoQueriesEndsEmpty(t *testing.T) {
	adapter := &strategyAdapter{name: "fixture", search: func(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
		return nil, nil
	}}
	_, repo, service, intent, _, _ := newSearchFixture(t, adapter)
	service.SetTargetResolver(func(_ context.Context, _ *Intent, target *indexer.Target) error {
		target.Titles = []string{"!!!"}
		return nil
	})
	result, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "no-queries")
	if err != nil {
		t.Fatal(err)
	}
	if calls := adapter.Calls(); len(calls) != 0 {
		t.Fatalf("calls = %#v, want none", calls)
	}
	if result.Run.State != SearchCompleted {
		t.Fatalf("run = %#v, want completed", result.Run)
	}
	if got, err := repo.GetIntent(intent.ID); err != nil || got.State != IntentWanted {
		t.Fatalf("intent = %#v err=%v, want wanted", got, err)
	}
}

func TestSearchRefreshWrapsResolverErrorAsConfiguration(t *testing.T) {
	_, _, service, intent, _, _ := newSearchFixture(t, &strategyAdapter{name: "fixture"})
	service.SetTargetResolver(func(context.Context, *Intent, *indexer.Target) error {
		return errors.New("identity unavailable")
	})
	if _, err := service.Refresh(context.Background(), intent.ID, TriggerManual, ActorSystem, "refresh"); !errors.Is(err, ErrSearchConfiguration) {
		t.Fatalf("refresh err = %v, want ErrSearchConfiguration", err)
	}
}

func TestSearchKeepsLookingPastAPoorlySeededRelease(t *testing.T) {
	seeded := func(name, hash string, seeds int) indexer.Torrent {
		torrent := validStrategyTorrent(name)
		torrent.Magnet, torrent.ReportedSeeds = "magnet:?xt=urn:btih:"+hash, &seeds
		return torrent
	}
	weak := seeded("Test.Movie.2026.1080p.WEB-DL.x264-GRP", strings.Repeat("a", 40), 2)
	strong := seeded("Test.Movie.2026.1080p.BluRay.x264-GRP", strings.Repeat("b", 40), 40)
	adapter := &strategyAdapter{name: "fixture", search: func(_ context.Context, _ string, options indexer.SearchOptions) ([]indexer.Torrent, error) {
		if options.Page == 2 {
			return []indexer.Torrent{strong}, nil
		}
		return []indexer.Torrent{weak}, nil
	}}
	_, _, service, intent, _, _ := newSearchFixture(t, adapter)
	result, err := service.Search(context.Background(), intent.ID, TriggerManual, ActorSystem, "weak-first")
	if err != nil {
		t.Fatal(err)
	}
	calls := adapter.Calls()
	if len(calls) != 3 || calls[2].page != 2 {
		t.Fatalf("calls = %#v, want both primary queries then the first page-2 query", calls)
	}
	if got := attemptActions(result.Attempts); !reflect.DeepEqual(got, []string{"next_query", "broaden", "stop_accepted_candidate"}) {
		t.Fatalf("next actions = %q", got)
	}
	if len(result.Reservoir) != 2 || result.Reservoir[0].InfoHash != strong.Magnet[len("magnet:?xt=urn:btih:"):] {
		t.Fatalf("reservoir = %+v, want the well-seeded release ranked first", result.Reservoir)
	}
}
