package tmdb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

const secretKey = "s3cret-key"

func listsServer(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_key") != secretKey {
			t.Errorf("api_key = %q", r.URL.Query().Get("api_key"))
		}
		h(w, r)
	}))
	t.Cleanup(ts.Close)
	c := NewClient(secretKey)
	c.SetBaseURL(ts.URL)
	return c
}

func TestGetListPaginatesAndMapsMediaTypes(t *testing.T) {
	c := listsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/list/42" {
			t.Errorf("path = %s", r.URL.Path)
		}
		switch r.URL.Query().Get("page") {
		case "1":
			fmt.Fprint(w, `{"page":1,"total_pages":2,"items":[{"media_type":"movie","id":550,"title":"Fight Club","release_date":"1999-10-15"}]}`)
		case "2":
			fmt.Fprint(w, `{"page":2,"total_pages":2,"items":[{"media_type":"tv","id":1399,"name":"Game of Thrones","first_air_date":"2011-04-17"}]}`)
		default:
			t.Errorf("unexpected page %q", r.URL.Query().Get("page"))
		}
	})
	got, err := c.GetList(context.Background(), 42)
	if err != nil {
		t.Fatal(err)
	}
	want := []ListEntry{{550, "movie", "Fight Club", 1999}, {1399, "tv", "Game of Thrones", 2011}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestGetListWithoutPagingFieldsFetchesOnce(t *testing.T) {
	calls := 0
	c := listsServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, `{"items":[{"media_type":"movie","id":1,"title":"A"}]}`)
	})
	got, err := c.GetList(context.Background(), 1)
	if err != nil || len(got) != 1 || calls != 1 {
		t.Fatalf("got %+v, %v after %d calls", got, err, calls)
	}
}

func TestGetCollection(t *testing.T) {
	c := listsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/collection/10" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"id":10,"parts":[{"id":11,"title":"Star Wars","release_date":"1977-05-25"},{"id":1891,"title":"The Empire Strikes Back","release_date":""}]}`)
	})
	got, err := c.GetCollection(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []ListEntry{{11, "movie", "Star Wars", 1977}, {1891, "movie", "The Empire Strikes Back", 0}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestDiscoverQueryAndPageCap(t *testing.T) {
	calls := 0
	c := listsServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		q := r.URL.Query()
		if r.URL.Path != "/discover/tv" || q.Get("with_companies") != "49" || q.Get("sort_by") != "popularity.desc" {
			t.Errorf("request = %s", r.URL)
		}
		fmt.Fprintf(w, `{"page":%s,"total_pages":500,"results":[{"id":%d,"name":"Show","first_air_date":"2020-01-01"}]}`, q.Get("page"), calls)
	})
	got, err := c.Discover(context.Background(), "tv", "with_companies", 49)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 25 || len(got) != 25 || got[0] != (ListEntry{1, "tv", "Show", 2020}) {
		t.Fatalf("calls=%d len=%d first=%+v", calls, len(got), got[0])
	}
	if _, err := c.Discover(context.Background(), "show", "with_keywords", 1); err == nil {
		t.Fatal("bad media type accepted")
	}
	if _, err := c.Discover(context.Background(), "movie", "with_cast", 1); err == nil {
		t.Fatal("bad filter accepted")
	}
}

func TestFindIDsByIMDbID(t *testing.T) {
	c := listsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("external_source") != "imdb_id" {
			t.Errorf("external_source = %q", r.URL.Query().Get("external_source"))
		}
		switch r.URL.Path {
		case "/find/tt0137523":
			fmt.Fprint(w, `{"movie_results":[{"id":550}],"tv_results":[]}`)
		case "/find/tt0944947":
			fmt.Fprint(w, `{"movie_results":[],"tv_results":[{"id":1399}]}`)
		default:
			fmt.Fprint(w, `{"movie_results":[],"tv_results":[]}`)
		}
	})
	ctx := context.Background()
	for id, want := range map[string][2]int{"tt0137523": {550, 0}, "tt0944947": {0, 1399}, "tt0000001": {0, 0}} {
		m, tv, err := c.FindIDsByIMDbID(ctx, id)
		if err != nil || m != want[0] || tv != want[1] {
			t.Errorf("%s: got %d,%d,%v want %v", id, m, tv, err, want)
		}
	}
	for _, bad := range []string{"", "0137523", "tt", "tt123/../x", "nm0000001"} {
		if _, _, err := c.FindIDsByIMDbID(ctx, bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestListErrorsNeverLeakAPIKey(t *testing.T) {
	c := listsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/list/2" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/list/3" {
			fmt.Fprint(w, `<html>`)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	})
	ctx := context.Background()
	_, err1 := c.GetList(ctx, 1)
	_, err2 := c.GetList(ctx, 2)
	_, err3 := c.GetList(ctx, 3)
	_, err4 := c.GetCollection(ctx, 1)
	_, err5 := c.Discover(ctx, "movie", "with_keywords", 1)
	_, _, err6 := c.FindIDsByIMDbID(ctx, "tt1")
	unreachable := NewClient(secretKey)
	unreachable.SetBaseURL("http://127.0.0.1:1")
	_, err7 := unreachable.GetList(ctx, 1)
	for i, err := range []error{err1, err2, err3, err4, err5, err6, err7} {
		if err == nil {
			t.Fatalf("err%d is nil", i+1)
		}
		if strings.Contains(err.Error(), secretKey) {
			t.Errorf("err%d leaks the key: %v", i+1, err)
		}
	}
	if !strings.Contains(err2.Error(), ErrInvalidAPIKey.Error()) {
		t.Errorf("401 error = %v", err2)
	}
}

func TestPrivateList401IsNotInvalidKey(t *testing.T) {
	c := listsServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		if r.URL.Path == "/list/1" {
			fmt.Fprint(w, `{"status_code":39,"status_message":"The resource you requested could not be found."}`)
			return
		}
		fmt.Fprint(w, `{"status_code":7,"status_message":"Invalid API key"}`)
	})
	ctx := context.Background()
	_, err := c.GetList(ctx, 1)
	if err == nil || errors.Is(err, ErrInvalidAPIKey) || !strings.Contains(err.Error(), "private or not accessible") {
		t.Errorf("private list: %v", err)
	}
	if _, err := c.GetList(ctx, 2); !errors.Is(err, ErrInvalidAPIKey) {
		t.Errorf("bad key: %v", err)
	}
}

func TestFindByTVDBID(t *testing.T) {
	c := listsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("external_source") != "tvdb_id" {
			t.Errorf("external_source = %q", r.URL.Query().Get("external_source"))
		}
		if r.URL.Path == "/find/121361" {
			fmt.Fprint(w, `{"tv_results":[{"id":1399}]}`)
			return
		}
		fmt.Fprint(w, `{"tv_results":[]}`)
	})
	ctx := context.Background()
	if id, err := c.FindByTVDBID(ctx, 121361); id != 1399 || err != nil {
		t.Errorf("known: %d, %v", id, err)
	}
	if id, err := c.FindByTVDBID(ctx, 1); id != 0 || err != nil {
		t.Errorf("unknown: %d, %v", id, err)
	}
}
