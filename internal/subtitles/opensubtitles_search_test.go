package subtitles

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"testing"
)

func TestSearchAsksForAMovieByTMDbID(t *testing.T) {
	var queries []url.Values
	provider := fixtureProvider(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query())
		_, _ = w.Write(fixture(t, "opensubtitles_search_harbor.json"))
	})
	candidates, err := provider.Search(context.Background(), SearchRequest{Languages: []string{"en"}, TMDbID: 4242, Title: "Harbor Light", Year: 2001})
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) != 1 {
		t.Fatalf("an id search that finds subtitles needs no title search: %v", queries)
	}
	q := queries[0]
	if q.Get("tmdb_id") != "4242" || q.Get("type") != "movie" || q.Has("query") || q.Has("year") {
		t.Fatalf("movie id search parameters wrong: %v", q)
	}
	if len(candidates) == 0 || candidates[0].TMDbID != 4242 {
		t.Fatalf("the provider's TMDb id must reach the candidate: %+v", candidates)
	}
}

func TestSearchAsksForAnEpisodeByShowIDAndReadsTheParentTitle(t *testing.T) {
	var query url.Values
	provider := fixtureProvider(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query()
		_, _ = w.Write([]byte(`{"total_pages":1,"data":[{"attributes":{"language":"en","release":"Show.S02E05.720p.HDTV.x264-GRP","files":[{"file_id":55}],
			"feature_details":{"feature_type":"Episode","title":"The Episode Title","year":2021,"tmdb_id":999,"parent_title":"Show","parent_tmdb_id":77,"season_number":2,"episode_number":5}}}]}`))
	})
	candidates, err := provider.Search(context.Background(), SearchRequest{Languages: []string{"en"}, TMDbID: 77, Title: "Show", Year: 2019, Season: 2, Episode: 5})
	if err != nil {
		t.Fatal(err)
	}
	if query.Get("parent_tmdb_id") != "77" || query.Get("season_number") != "2" || query.Get("episode_number") != "5" || query.Get("type") != "episode" || query.Has("tmdb_id") {
		t.Fatalf("episode id search parameters wrong: %v", query)
	}
	if len(candidates) != 1 || candidates[0].Title != "Show" || candidates[0].TMDbID != 77 || candidates[0].ProviderID != "55" {
		t.Fatalf("an episode subtitle must carry its show's title and id: %+v", candidates)
	}
	media := Media{Title: "Show", Year: 2019, TMDbID: 77, Season: 2, Episode: 5}
	if got := Match(MatchInput{Candidate: candidates[0], Media: media, Wanted: englishFull}); got.Rejected {
		t.Fatalf("the episode subtitle must be downloadable: %#v", got)
	}
}

func TestSearchFallsBackToTheTitleWhenTheIDFindsNothing(t *testing.T) {
	var queries []url.Values
	provider := fixtureProvider(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query())
		if r.URL.Query().Has("tmdb_id") {
			_, _ = w.Write([]byte(`{"total_pages":0,"data":[]}`))
			return
		}
		_, _ = w.Write(fixture(t, "opensubtitles_search_harbor.json"))
	})
	candidates, err := provider.Search(context.Background(), SearchRequest{Languages: []string{"en"}, TMDbID: 4242, Title: "Harbor Light", Year: 2001})
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) != 2 || queries[1].Get("query") != "harbor light" || queries[1].Get("year") != "2001" || len(candidates) == 0 {
		t.Fatalf("title fallback wrong: queries=%v candidates=%d", queries, len(candidates))
	}
}

func TestSearchReadsEveryPage(t *testing.T) {
	var pages []string
	provider := fixtureProvider(t, func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		pages = append(pages, page)
		id := 1
		if page == "2" {
			id = 2
		}
		_, _ = fmt.Fprintf(w, `{"total_pages":2,"data":[{"attributes":{"language":"en","files":[{"file_id":%d}]}}]}`, id)
	})
	candidates, err := provider.Search(context.Background(), SearchRequest{Languages: []string{"en"}, TMDbID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 || pages[0] != "" || pages[1] != "2" || len(candidates) != 2 {
		t.Fatalf("pages=%v candidates=%+v", pages, candidates)
	}
}

func TestSearchMapsLanguagesToTheProviderAndBack(t *testing.T) {
	var query url.Values
	provider := fixtureProvider(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query()
		_, _ = w.Write([]byte(`{"total_pages":1,"data":[
			{"attributes":{"language":"pt-BR","files":[{"file_id":1}]}},
			{"attributes":{"language":"en","files":[{"file_id":2}]}},
			{"attributes":{"language":"en","files":[{"file_id":3},{"file_id":4}]}}]}`))
	})
	candidates, err := provider.Search(context.Background(), SearchRequest{Languages: []string{"pt", "eng"}, TMDbID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if query.Get("languages") != "en,pt-br,pt-pt" {
		t.Fatalf("languages=%q", query.Get("languages"))
	}
	if len(candidates) != 2 || candidates[0].Language != "pt" || candidates[1].Language != "en" {
		t.Fatalf("a regional subtitle must answer its plain language, and a multi-file one is skipped: %+v", candidates)
	}
}

func TestNormalizeLanguageCanonicalisesISO6392(t *testing.T) {
	for in, want := range map[string]string{"eng": "en", "ENG": "en", "ger": "de", "deu": "de", "pt_BR": "pt-br", "por-br": "pt-br", "nob": "no", "en": "en", "xx": "xx"} {
		if got := NormalizeLanguage(in); got != want {
			t.Errorf("NormalizeLanguage(%q)=%q want %q", in, got, want)
		}
	}
}
