package tmdblists

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/importlists"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

const key = "tmdb-secret"

func fakeTMDb(t *testing.T) *tmdb.Client {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/list/7":
			fmt.Fprint(w, `{"items":[{"media_type":"movie","id":550,"title":"Fight Club","release_date":"1999-10-15"},
				{"media_type":"tv","id":1399,"name":"Game of Thrones","first_air_date":"2011-04-17"}]}`)
		case r.URL.Path == "/collection/10":
			fmt.Fprint(w, `{"parts":[{"id":11,"title":"Star Wars","release_date":"1977-05-25"}]}`)
		case r.URL.Path == "/discover/movie" && q.Get("with_keywords") == "9715":
			fmt.Fprint(w, `{"page":1,"total_pages":1,"results":[{"id":299536,"title":"Avengers: Infinity War","release_date":"2018-04-25"}]}`)
		case r.URL.Path == "/discover/tv" && q.Get("with_companies") == "3":
			fmt.Fprint(w, `{"page":1,"total_pages":1,"results":[{"id":60625,"name":"Rick and Morty","first_air_date":"2013-12-02"}]}`)
		case r.URL.Path == "/find/tt0944947":
			fmt.Fprint(w, `{"movie_results":[],"tv_results":[{"id":1399}]}`)
		case r.URL.Path == "/find/121361" && q.Get("external_source") == "tvdb_id":
			fmt.Fprint(w, `{"tv_results":[{"id":1399}]}`)
		case strings.HasPrefix(r.URL.Path, "/find/"):
			fmt.Fprint(w, `{"movie_results":[],"tv_results":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(ts.Close)
	c := tmdb.NewClient(key)
	c.SetBaseURL(ts.URL)
	return c
}

func TestFetchKinds(t *testing.T) {
	p := New(fakeTMDb(t))
	cases := []struct {
		kind   importlists.Kind
		source string
		media  importlists.MediaType
		want   []importlists.Item
	}{
		{importlists.KindTMDbList, "7", importlists.MediaMovie, []importlists.Item{{TmdbID: 550, Title: "Fight Club", Year: 1999}}},
		{importlists.KindTMDbList, "7", importlists.MediaShow, []importlists.Item{{TmdbID: 1399, Title: "Game of Thrones", Year: 2011}}},
		{importlists.KindTMDbCollection, "10", importlists.MediaMovie, []importlists.Item{{TmdbID: 11, Title: "Star Wars", Year: 1977}}},
		{importlists.KindTMDbKeyword, "9715", importlists.MediaMovie, []importlists.Item{{TmdbID: 299536, Title: "Avengers: Infinity War", Year: 2018}}},
		{importlists.KindTMDbCompany, "3", importlists.MediaShow, []importlists.Item{{TmdbID: 60625, Title: "Rick and Morty", Year: 2013}}},
	}
	for _, tc := range cases {
		got, err := p.Fetch(context.Background(), importlists.List{Kind: tc.kind, Source: tc.source, MediaType: tc.media})
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s %s %s: got %+v, %v", tc.kind, tc.source, tc.media, got, err)
		}
	}
}

func TestFetchErrors(t *testing.T) {
	ctx := context.Background()
	p := New(fakeTMDb(t))
	if _, err := p.Fetch(ctx, importlists.List{Kind: importlists.KindTMDbList, Source: "abc"}); err == nil {
		t.Error("non-numeric source accepted")
	}
	if _, err := p.Fetch(ctx, importlists.List{Kind: importlists.KindIMDbList, Source: "1"}); err == nil {
		t.Error("foreign kind accepted")
	}
	_, err := p.Fetch(ctx, importlists.List{Kind: importlists.KindTMDbList, Source: "404", MediaType: importlists.MediaMovie})
	if err == nil || strings.Contains(err.Error(), key) {
		t.Errorf("missing list: %v", err)
	}
	if _, err := New(tmdb.NewClient("")).Fetch(ctx, importlists.List{Kind: importlists.KindTMDbList, Source: "7"}); !errors.Is(err, ErrNoAPIKey) {
		t.Errorf("no key: %v", err)
	}
}

func TestResolver(t *testing.T) {
	ctx := context.Background()
	r := NewResolver(fakeTMDb(t))
	if id, err := r.TmdbFromIMDb(ctx, "tt0944947", importlists.MediaShow); id != 1399 || err != nil {
		t.Errorf("show: %d, %v", id, err)
	}
	if id, err := r.TmdbFromIMDb(ctx, "tt0944947", importlists.MediaMovie); id != 0 || err != nil {
		t.Errorf("movie: %d, %v", id, err)
	}
	if _, err := r.TmdbFromIMDb(ctx, "bad", importlists.MediaMovie); err == nil {
		t.Error("invalid IMDb ID accepted")
	}
	if id, err := r.TmdbFromTVDB(ctx, 121361); id != 1399 || err != nil {
		t.Errorf("tvdb: %d, %v", id, err)
	}
	if id, err := r.TmdbFromTVDB(ctx, 1); id != 0 || err != nil {
		t.Errorf("unknown tvdb: %d, %v", id, err)
	}
	if _, err := NewResolver(tmdb.NewClient("")).TmdbFromTVDB(ctx, 1); !errors.Is(err, ErrNoAPIKey) {
		t.Errorf("no key: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := r.TmdbFromTVDB(cancelled, 121361); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}
