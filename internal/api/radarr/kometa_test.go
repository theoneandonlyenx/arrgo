package radarr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/exclusions"
	"github.com/theoneandonlyenx/arrgo/internal/tags"
)

// importBody is what arrapi's add_multiple_movies posts: a lookup resource plus its add options.
func importBody(tmdbID int, title string) map[string]any {
	return map[string]any{
		"tmdbId": tmdbID, "title": title, "year": 2000, "qualityProfileId": 1,
		"rootFolderPath": "/media/movies", "monitored": true, "minimumAvailability": "announced",
		"tags": []int{}, "addOptions": map[string]any{"searchForMovie": false},
	}
}

func decodeMovies(t *testing.T, body []byte) []RadarrMovie {
	t.Helper()
	var out []RadarrMovie
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return out
}

func TestKometaImportAndEditor(t *testing.T) {
	api, _, db, _ := setupLinkedMovieAPI(t, emptyQueueDownloader{})
	defer db.Close()
	store := tags.NewStore(db.DB)
	api.SetServices(arrcommon.Services{Tags: store, Exclusions: exclusions.NewStore(db.DB)})
	router := setupPublicRouter(api)
	keep, _ := store.Create("keep")
	drop, _ := store.Create("drop")

	body := []map[string]any{importBody(603, "The Matrix"), importBody(604, "Reloaded")}
	body[0]["tags"] = []int{keep.ID}
	rr := doJSON(t, router, "POST", "/movie/import", body)
	got := decodeMovies(t, rr.Body.Bytes())
	if rr.Code != http.StatusOK || len(got) != 2 || got[0].ID == 0 || !slices.Equal(got[0].Tags, []int{keep.ID}) {
		t.Fatalf("import = %d %s", rr.Code, rr.Body.String())
	}
	// Replaying the batch must not duplicate movies.
	rr = doJSON(t, router, "POST", "/movie/import", body)
	again := decodeMovies(t, rr.Body.Bytes())
	if rr.Code != http.StatusOK || len(again) != 2 || again[0].ID != got[0].ID || again[1].ID != got[1].ID {
		t.Fatalf("replayed import = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doJSON(t, router, "GET", "/movie", nil); len(decodeMovies(t, rr.Body.Bytes())) != 2 {
		t.Fatalf("list after replay = %s", rr.Body.String())
	}

	bad := importBody(700, "Elsewhere")
	bad["rootFolderPath"] = "/elsewhere"
	if rr := doJSON(t, router, "POST", "/movie/import", []any{bad}); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad root folder = %d", rr.Code)
	}
	if rr := doJSON(t, router, "POST", "/movie/import", map[string]any{}); rr.Code != http.StatusBadRequest {
		t.Fatalf("non-array body = %d", rr.Code)
	}

	ids := []int{got[0].ID, got[1].ID}
	edit := func(payload map[string]any) []RadarrMovie {
		t.Helper()
		payload["movieIds"] = append(slices.Clone(ids), 9999)
		rr := doJSON(t, router, "PUT", "/movie/editor", payload)
		if rr.Code != http.StatusAccepted {
			t.Fatalf("editor %v = %d %s", payload, rr.Code, rr.Body.String())
		}
		out := decodeMovies(t, rr.Body.Bytes())
		if len(out) != 2 {
			t.Fatalf("editor returned %d movies, want the 2 known ones", len(out))
		}
		return out
	}

	out := edit(map[string]any{"tags": []int{drop.ID}, "applyTags": "add", "moveFiles": false})
	if !slices.Equal(out[0].Tags, []int{keep.ID, drop.ID}) || !slices.Equal(out[1].Tags, []int{drop.ID}) {
		t.Fatalf("add tags = %v / %v", out[0].Tags, out[1].Tags)
	}
	out = edit(map[string]any{"tags": []int{drop.ID}, "applyTags": "remove"})
	if !slices.Equal(out[0].Tags, []int{keep.ID}) || len(out[1].Tags) != 0 {
		t.Fatalf("remove tags = %v / %v", out[0].Tags, out[1].Tags)
	}
	out = edit(map[string]any{"tags": []int{drop.ID}, "applyTags": "replace"})
	if !slices.Equal(out[0].Tags, []int{drop.ID}) || !slices.Equal(out[1].Tags, []int{drop.ID}) {
		t.Fatalf("replace tags = %v / %v", out[0].Tags, out[1].Tags)
	}
	out = edit(map[string]any{"monitored": false, "qualityProfileId": 2, "rootFolderPath": "/media/movies", "minimumAvailability": "released"})
	if out[0].Monitored || out[1].Monitored || out[0].QualityProfileID != 2 {
		t.Fatalf("monitored/profile edit = %+v", out)
	}
	if !slices.Equal(out[0].Tags, []int{drop.ID}) {
		t.Fatalf("an edit without tags must keep them, got %v", out[0].Tags)
	}

	for name, payload := range map[string]map[string]any{
		"root folder":     {"movieIds": ids, "rootFolderPath": "/elsewhere"},
		"profile":         {"movieIds": ids, "qualityProfileId": 4242},
		"applyTags":       {"movieIds": ids, "tags": []int{1}, "applyTags": "nope"},
		"no movie ids":    {"monitored": true},
		"empty movie ids": {"movieIds": []int{}, "monitored": true},
	} {
		if rr := doJSON(t, router, "PUT", "/movie/editor", payload); rr.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", name, rr.Code)
		}
	}

	del := map[string]any{"movieIds": []int{got[0].ID, 9999}, "deleteFiles": false, "addImportExclusion": true}
	for range 2 {
		if rr := doJSON(t, router, "DELETE", "/movie/editor", del); rr.Code != http.StatusOK {
			t.Fatalf("editor delete = %d %s", rr.Code, rr.Body.String())
		}
	}
	rr = doJSON(t, router, "GET", "/exclusions", nil)
	var excl []radarrExclusion
	_ = json.Unmarshal(rr.Body.Bytes(), &excl)
	if len(excl) != 1 || excl[0].TmdbID != 603 || excl[0].MovieTitle != "The Matrix" {
		t.Fatalf("exclusions after delete = %s", rr.Body.String())
	}
	if rr := doJSON(t, router, "DELETE", "/movie/editor", map[string]any{}); rr.Code != http.StatusBadRequest {
		t.Fatalf("delete without ids = %d", rr.Code)
	}
}

func TestKometaNilServices(t *testing.T) {
	api, _, db, _ := setupLinkedMovieAPI(t, emptyQueueDownloader{})
	defer db.Close()
	router := setupPublicRouter(api)

	if rr := doJSON(t, router, "GET", "/exclusions", nil); rr.Code != 200 || rr.Body.String() != "[]\n" {
		t.Fatalf("nil list = %d %q", rr.Code, rr.Body.String())
	}
	var page struct {
		TotalRecords int   `json:"totalRecords"`
		Records      []any `json:"records"`
	}
	rr := doJSON(t, router, "GET", "/exclusions/paged?page=1&pageSize=250", nil)
	if err := json.Unmarshal(rr.Body.Bytes(), &page); err != nil || rr.Code != 200 || page.TotalRecords != 0 || page.Records == nil {
		t.Fatalf("nil paged = %d %s", rr.Code, rr.Body.String())
	}
	one := map[string]any{"tmdbId": 1, "movieTitle": "x", "movieYear": 2000}
	for name, rr := range map[string]*httptest.ResponseRecorder{
		"add":    doJSON(t, router, "POST", "/exclusions", one),
		"bulk":   doJSON(t, router, "POST", "/exclusions/bulk", []any{one}),
		"delete": doJSON(t, router, "DELETE", "/exclusions/1", nil),
	} {
		if rr.Code != http.StatusServiceUnavailable {
			t.Errorf("nil %s = %d, want 503", name, rr.Code)
		}
	}

	// Without tags a tag edit is unavailable, but a plain edit works.
	rr = doJSON(t, router, "POST", "/movie/import", []any{importBody(603, "The Matrix")})
	m := decodeMovies(t, rr.Body.Bytes())
	if rr.Code != 200 || len(m) != 1 {
		t.Fatalf("import = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doJSON(t, router, "PUT", "/movie/editor", map[string]any{"movieIds": []int{m[0].ID}, "tags": []int{1}}); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil tags edit = %d", rr.Code)
	}
	if rr := doJSON(t, router, "PUT", "/movie/editor", map[string]any{"movieIds": []int{m[0].ID}, "monitored": false}); rr.Code != http.StatusAccepted {
		t.Fatalf("plain edit = %d", rr.Code)
	}
	// Deleting with an exclusion requested but no store still removes the movie.
	if rr := doJSON(t, router, "DELETE", "/movie/editor", map[string]any{"movieIds": []int{m[0].ID}, "addImportExclusion": true}); rr.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", rr.Code, rr.Body.String())
	}
}

func TestExclusionsCRUD(t *testing.T) {
	api, _, db, _ := setupLinkedMovieAPI(t, emptyQueueDownloader{})
	defer db.Close()
	store := exclusions.NewStore(db.DB)
	api.SetServices(arrcommon.Services{Exclusions: store})
	router := setupPublicRouter(api)
	if _, err := store.Add(exclusions.Exclusion{MediaType: exclusions.Show, TvdbID: 5, Title: "A Show"}); err != nil {
		t.Fatal(err)
	}

	// arrapi add_exclusion body.
	one := map[string]any{"movieTitle": "The Matrix", "tmdbId": 603, "movieYear": 1999}
	rr := doJSON(t, router, "POST", "/exclusions", one)
	var first radarrExclusion
	_ = json.Unmarshal(rr.Body.Bytes(), &first)
	if rr.Code != http.StatusCreated || first.ID == 0 || first.TmdbID != 603 || first.MovieTitle != "The Matrix" || first.MovieYear != 1999 {
		t.Fatalf("add = %d %s", rr.Code, rr.Body.String())
	}
	var second radarrExclusion
	rr = doJSON(t, router, "POST", "/exclusions", one)
	_ = json.Unmarshal(rr.Body.Bytes(), &second)
	if second.ID != first.ID {
		t.Fatalf("repeat add id = %d, want %d", second.ID, first.ID)
	}
	if rr := doJSON(t, router, "POST", "/exclusions", map[string]any{"movieTitle": "no id"}); rr.Code != http.StatusBadRequest {
		t.Fatalf("missing tmdbId = %d", rr.Code)
	}

	rr = doJSON(t, router, "POST", "/exclusions/bulk", []map[string]any{one, {"tmdbId": 604, "movieTitle": "Reloaded", "movieYear": 2003}})
	var bulk []radarrExclusion
	_ = json.Unmarshal(rr.Body.Bytes(), &bulk)
	if rr.Code != http.StatusOK || len(bulk) != 2 || bulk[0].ID != first.ID {
		t.Fatalf("bulk = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doJSON(t, router, "POST", "/exclusions/bulk", []map[string]any{{"tmdbId": 605}, {"movieTitle": "bad"}}); rr.Code != http.StatusBadRequest {
		t.Fatalf("bulk with a bad entry = %d", rr.Code)
	}
	if rr := doJSON(t, router, "GET", "/exclusions", nil); len(decodeExclusions(t, rr.Body.Bytes())) != 2 {
		t.Fatalf("a bad bulk must add nothing and show exclusions are movie-only, got %s", rr.Body.String())
	}

	var page struct {
		Page, PageSize, TotalRecords int
		Records                      []radarrExclusion
	}
	rr = doJSON(t, router, "GET", "/exclusions/paged?page=2&pageSize=1&sortKey=id&sortDirection=ascending", nil)
	_ = json.Unmarshal(rr.Body.Bytes(), &page)
	if page.Page != 2 || page.TotalRecords != 2 || len(page.Records) != 1 || page.Records[0].TmdbID != 604 {
		t.Fatalf("paged = %s", rr.Body.String())
	}

	shows, _ := store.List(exclusions.Show)
	if rr := doJSON(t, router, "DELETE", "/exclusions/"+itoa(shows[0].ID), nil); rr.Code != http.StatusNotFound {
		t.Fatalf("deleting a show exclusion via Radarr = %d, want 404", rr.Code)
	}
	if rr := doJSON(t, router, "DELETE", "/exclusions/"+itoa(first.ID), nil); rr.Code != http.StatusOK {
		t.Fatalf("delete = %d", rr.Code)
	}
	if rr := doJSON(t, router, "DELETE", "/exclusions/"+itoa(first.ID), nil); rr.Code != http.StatusNotFound {
		t.Fatalf("delete again = %d, want 404", rr.Code)
	}
	if rr := doJSON(t, router, "DELETE", "/exclusions/abc", nil); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad id = %d", rr.Code)
	}
}

func decodeExclusions(t *testing.T, body []byte) []radarrExclusion {
	t.Helper()
	var out []radarrExclusion
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	return out
}
