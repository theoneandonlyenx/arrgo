package plex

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
)

const token = "plex-secret-token"

type fakeStore struct {
	token string
	err   error
}

func (f fakeStore) GetCredentials(_ context.Context, provider string) (*importlists.Credentials, error) {
	return &importlists.Credentials{Provider: provider, AccessToken: f.token}, f.err
}

func (fakeStore) SaveCredentials(context.Context, *importlists.Credentials) error { return nil }

func server(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/library/sections/watchlist/all" || r.URL.Query().Get("includeGuids") != "1" ||
			r.Header.Get("Accept") != "application/json" || r.Header.Get("X-Plex-Client-Identifier") != "arrgo" ||
			r.Header.Get("X-Plex-Product") != "ArrGo" || strings.Contains(r.URL.RawQuery, token) {
			t.Errorf("request = %s %v", r.URL, r.Header)
		}
		if r.Header.Get("X-Plex-Token") != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

func watchlist(m importlists.MediaType) importlists.List {
	return importlists.List{Kind: importlists.KindPlexWatchlist, MediaType: m}
}

func TestFetchPaginatesAndFiltersByMediaType(t *testing.T) {
	var starts []string
	url := server(t, func(w http.ResponseWriter, r *http.Request) {
		start := r.URL.Query().Get("X-Plex-Container-Start")
		starts = append(starts, start)
		if r.URL.Query().Get("X-Plex-Container-Size") != "100" {
			t.Errorf("size = %s", r.URL.Query().Get("X-Plex-Container-Size"))
		}
		page, ok := map[string]string{"0": "testdata/watchlist_page1.json", "3": "testdata/watchlist_page2.json"}[start]
		if !ok {
			fmt.Fprint(w, `{"MediaContainer":{"totalSize":101}}`)
			return
		}
		http.ServeFile(w, r, page)
	})
	p := New(fakeStore{token: token}, nil, url)
	movies, err := p.Fetch(context.Background(), watchlist(importlists.MediaMovie))
	want := []importlists.Item{{TmdbID: 550, TvdbID: 1234, ImdbID: "tt0137523", Title: "Fight Club", Year: 1999}, {Title: "No Guids", Year: 2020}}
	if err != nil || !reflect.DeepEqual(movies, want) {
		t.Errorf("movies = %+v, %v", movies, err)
	}
	shows, err := p.Fetch(context.Background(), watchlist(importlists.MediaShow))
	want = []importlists.Item{{TmdbID: 1399, TvdbID: 121361, ImdbID: "tt0944947", Title: "Game of Thrones", Year: 2011}, {TvdbID: 371980, Title: "Severance", Year: 2022}}
	if err != nil || !reflect.DeepEqual(shows, want) {
		t.Errorf("shows = %+v, %v", shows, err)
	}
	if fmt.Sprint(starts) != "[0 3 4 0 3 4]" {
		t.Errorf("starts = %v", starts)
	}
}

func TestFetchCapsPages(t *testing.T) {
	calls := 0
	url := server(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, `{"MediaContainer":{"totalSize":100000,"Metadata":[{"type":"movie","title":"x","Guid":[{"id":"tmdb://1"}]}]}}`)
	})
	items, err := New(fakeStore{token: token}, nil, url).Fetch(context.Background(), watchlist(importlists.MediaMovie))
	if err != nil || calls != maxPages || len(items) != maxPages {
		t.Fatalf("calls=%d items=%d err=%v", calls, len(items), err)
	}
}

func TestFetchErrors(t *testing.T) {
	ctx := context.Background()
	url := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("X-Plex-Container-Start") == "0" {
			w.WriteHeader(http.StatusBadGateway)
		}
	})
	_, errStatus := New(fakeStore{token: token}, nil, url).Fetch(ctx, watchlist(importlists.MediaMovie))
	_, errRejected := New(fakeStore{token: "wrong-" + token}, nil, url).Fetch(ctx, watchlist(importlists.MediaMovie))
	_, errNoToken := New(fakeStore{}, nil, url).Fetch(ctx, watchlist(importlists.MediaMovie))
	_, errStore := New(fakeStore{err: errors.New("db locked")}, nil, url).Fetch(ctx, watchlist(importlists.MediaMovie))
	_, errDown := New(fakeStore{token: token}, nil, "http://127.0.0.1:1").Fetch(ctx, watchlist(importlists.MediaMovie))
	_, errKind := New(fakeStore{token: token}, nil, url).Fetch(ctx, importlists.List{Kind: importlists.KindIMDbList})
	if errStatus == nil || !strings.Contains(errStatus.Error(), "502") {
		t.Errorf("status: %v", errStatus)
	}
	if !errors.Is(errRejected, ErrTokenRejected) || !errors.Is(errNoToken, ErrNoToken) {
		t.Errorf("rejected: %v, no token: %v", errRejected, errNoToken)
	}
	for i, err := range []error{errStatus, errRejected, errNoToken, errStore, errDown, errKind} {
		if err == nil || strings.Contains(err.Error(), token) {
			t.Errorf("error %d = %v", i, err)
		}
	}
}
