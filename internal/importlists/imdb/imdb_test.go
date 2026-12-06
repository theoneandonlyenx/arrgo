package imdb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/importlists"
)

func fakeIMDb(t *testing.T) *Provider {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "text/csv" || !strings.HasPrefix(r.Header.Get("User-Agent"), "Mozilla/") {
			t.Errorf("headers = %v", r.Header)
		}
		switch r.URL.Path {
		case "/list/ls000000001/export":
			http.ServeFile(w, r, "testdata/list.csv")
		case "/user/ur000000001/watchlist/export":
			http.ServeFile(w, r, "testdata/watchlist.csv")
		case "/list/ls000000002/export":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte("<!DOCTYPE html><html><body>Sign in</body></html>"))
		case "/list/ls000000003/export":
			w.WriteHeader(http.StatusForbidden)
		case "/list/ls000000004/export":
			w.Write([]byte("foo,bar\n1,2\n"))
		case "/list/ls000000005/export":
			w.Write([]byte("Const,Title,Title Type\n" + strings.Repeat("tt1,x,movie\n", maxBody/12+1)))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(ts.Close)
	return New(ts.Client(), ts.URL)
}

func list(source string, m importlists.MediaType) importlists.List {
	return importlists.List{Kind: importlists.KindIMDbList, Source: source, MediaType: m}
}

func TestFetchList(t *testing.T) {
	p := fakeIMDb(t)
	movies, err := p.Fetch(context.Background(), list("ls000000001", importlists.MediaMovie))
	if err != nil {
		t.Fatal(err)
	}
	want := []importlists.Item{
		{ImdbID: "tt0137523", Title: "Fight Club", Year: 1999},
		{ImdbID: "tt0115641", Title: "Beavis, and Butt-Head Do America", Year: 1996},
		{ImdbID: "tt0118694", Title: "The Making Of"},
	}
	if !reflect.DeepEqual(movies, want) {
		t.Errorf("movies = %+v", movies)
	}
	shows, err := p.Fetch(context.Background(), list("ls000000001", importlists.MediaShow))
	want = []importlists.Item{{ImdbID: "tt0944947", Title: "Game of Thrones", Year: 2011}, {ImdbID: "tt0185906", Title: "Band of Brothers", Year: 2001}}
	if err != nil || !reflect.DeepEqual(shows, want) {
		t.Errorf("shows = %+v, %v", shows, err)
	}
}

func TestFetchWatchlistWithBOMAndReorderedColumns(t *testing.T) {
	p := fakeIMDb(t)
	movies, err := p.Fetch(context.Background(), list("ur000000001", importlists.MediaMovie))
	if err != nil || !reflect.DeepEqual(movies, []importlists.Item{{ImdbID: "tt0468569", Title: "The Dark Knight", Year: 2008}}) {
		t.Errorf("movies = %+v, %v", movies, err)
	}
	shows, err := p.Fetch(context.Background(), list("ur000000001", importlists.MediaShow))
	if err != nil || len(shows) != 2 || shows[1].ImdbID != "tt7366338" {
		t.Errorf("shows = %+v, %v", shows, err)
	}
}

func TestFetchErrors(t *testing.T) {
	p := fakeIMDb(t)
	cases := map[string]string{
		"ls000000002": "did not return an export",
		"ls000000003": "did not return an export",
		"ls000000004": "not an IMDb list CSV",
		"ls000000005": "10 MB",
		"ls000000009": "status 500",
		"ls1/../x":    "invalid IMDb list",
	}
	for source, want := range cases {
		_, err := p.Fetch(context.Background(), list(source, importlists.MediaMovie))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", source, err, want)
		}
	}
	if _, err := p.Fetch(context.Background(), importlists.List{Kind: importlists.KindTMDbList, Source: "ls1"}); err == nil {
		t.Error("foreign kind accepted")
	}
}

func TestFixturesAreCSV(t *testing.T) {
	for _, f := range []string{"testdata/list.csv", "testdata/watchlist.csv"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parseCSV(b, importlists.MediaMovie); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}
