package radarr

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/exclusions"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/tags"
)

func doJSON(t *testing.T, router *chi.Mux, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req, _ := http.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	return rr
}

func TestTagEndpoints(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()
	router := setupPublicRouter(api)

	// Without a tag store reads are empty and writes are unavailable.
	if rr := doJSON(t, router, "GET", "/tag", nil); rr.Code != 200 || rr.Body.String() != "[]\n" {
		t.Fatalf("nil store list = %d %q", rr.Code, rr.Body.String())
	}
	if rr := doJSON(t, router, "POST", "/tag", map[string]string{"label": "x"}); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil store create = %d", rr.Code)
	}

	api.SetServices(arrcommon.Services{Tags: tags.NewStore(db.DB)})
	var created Tag
	rr := doJSON(t, router, "POST", "/tag", map[string]string{"label": "requester"})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rr.Code, rr.Body.String())
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &created)
	var again Tag
	rr = doJSON(t, router, "POST", "/tag", map[string]string{"label": "requester"})
	_ = json.Unmarshal(rr.Body.Bytes(), &again)
	if created.ID == 0 || again.ID != created.ID {
		t.Fatalf("create twice = %+v then %+v, want the same id", created, again)
	}
	if rr := doJSON(t, router, "POST", "/tag", map[string]string{"label": " "}); rr.Code != http.StatusBadRequest {
		t.Fatalf("blank label = %d", rr.Code)
	}

	id := "/tag/" + itoa(created.ID)
	if rr := doJSON(t, router, "PUT", id, map[string]any{"id": created.ID, "label": "renamed"}); rr.Code != 200 || !bytes.Contains(rr.Body.Bytes(), []byte("renamed")) {
		t.Fatalf("rename = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doJSON(t, router, "GET", id, nil); rr.Code != 200 || !bytes.Contains(rr.Body.Bytes(), []byte("renamed")) {
		t.Fatalf("get = %d %s", rr.Code, rr.Body.String())
	}
	if rr := doJSON(t, router, "PUT", "/tag/999", map[string]string{"label": "x"}); rr.Code != http.StatusNotFound {
		t.Fatalf("rename unknown = %d", rr.Code)
	}

	rr = doJSON(t, router, "GET", "/tag/detail", nil)
	var details []map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &details); err != nil || len(details) != 1 {
		t.Fatalf("detail = %d %s", rr.Code, rr.Body.String())
	}
	for _, key := range []string{"delayProfileIds", "importListIds", "notificationIds", "restrictionIds", "indexerIds", "downloadClientIds", "autoTagIds", "movieIds"} {
		if v, ok := details[0][key].([]any); !ok || len(v) != 0 {
			t.Fatalf("detail[%s] = %#v, want an empty array", key, details[0][key])
		}
	}
	if rr := doJSON(t, router, "GET", id+"x", nil); rr.Code != http.StatusBadRequest && rr.Code != http.StatusNotFound {
		t.Fatalf("bad id = %d", rr.Code)
	}
	if rr := doJSON(t, router, "GET", "/tag/detail/"+itoa(created.ID), nil); rr.Code != 200 {
		t.Fatalf("detail by id = %d", rr.Code)
	}
	if rr := doJSON(t, router, "GET", "/tag/detail/999", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("detail unknown = %d", rr.Code)
	}

	if rr := doJSON(t, router, "DELETE", id, nil); rr.Code != 200 {
		t.Fatalf("delete = %d", rr.Code)
	}
	if rr := doJSON(t, router, "DELETE", id, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("delete again = %d", rr.Code)
	}
}

func addMatrix(t *testing.T, router *chi.Mux, tagIDs []int) RadarrMovie {
	t.Helper()
	rr := doJSON(t, router, "POST", "/movie", map[string]any{
		"title": "The Matrix", "tmdbId": 603, "year": 1999, "qualityProfileId": 1,
		"rootFolderPath": "/media/movies", "monitored": true, "tags": tagIDs,
		"addOptions": map[string]any{"searchForMovie": false},
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("add movie = %d %s", rr.Code, rr.Body.String())
	}
	var movie RadarrMovie
	if err := json.Unmarshal(rr.Body.Bytes(), &movie); err != nil {
		t.Fatal(err)
	}
	return movie
}

func TestMovieTagsAndTmdbFilter(t *testing.T) {
	api, _, db := setupPublicTestAPI(t)
	defer db.Close()
	store := tags.NewStore(db.DB)
	api.SetServices(arrcommon.Services{Tags: store})
	router := setupPublicRouter(api)
	tag, _ := store.Create("requester")

	movie := addMatrix(t, router, []int{tag.ID, 4242})
	if !slices.Equal(movie.Tags, []int{tag.ID}) {
		t.Fatalf("tags = %v, want only the known tag", movie.Tags)
	}

	var list []RadarrMovie
	rr := doJSON(t, router, "GET", "/movie?tmdbId=603", nil)
	_ = json.Unmarshal(rr.Body.Bytes(), &list)
	if len(list) != 1 || list[0].ID != movie.ID || !slices.Equal(list[0].Tags, []int{tag.ID}) {
		t.Fatalf("filter hit = %s", rr.Body.String())
	}
	rr = doJSON(t, router, "GET", "/movie?tmdbId=1", nil)
	if rr.Body.String() != "[]\n" {
		t.Fatalf("filter miss = %q, want an empty list", rr.Body.String())
	}
	if rr := doJSON(t, router, "GET", "/movie?tmdbId=abc", nil); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad tmdbId = %d", rr.Code)
	}

	// A movie without tags still serializes an array.
	var plain map[string]json.RawMessage
	rr = doJSON(t, router, "GET", "/movie/"+itoa(movie.ID), nil)
	_ = json.Unmarshal(rr.Body.Bytes(), &plain)
	if string(plain["tags"]) != "["+itoa(tag.ID)+"]" {
		t.Fatalf("tags json = %s", plain["tags"])
	}

	// PUT can replace tags, and an unknown quality profile is refused.
	put := func(path string, body map[string]any) *httptest.ResponseRecorder {
		return doJSON(t, router, "PUT", path, body)
	}
	if rr := put("/movie", map[string]any{"id": movie.ID, "tags": []int{}}); rr.Code != http.StatusAccepted {
		t.Fatalf("clear tags = %d %s", rr.Code, rr.Body.String())
	}
	if ids, _ := store.MovieTags(movie.ID); len(ids) != 0 {
		t.Fatalf("tags after clear = %v", ids)
	}
	if rr := put("/movie", map[string]any{"id": movie.ID, "qualityProfileId": 9999}); rr.Code != http.StatusBadRequest {
		t.Fatalf("unknown profile = %d", rr.Code)
	}
	if rr := put("/movie", map[string]any{"id": 9999}); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown movie = %d", rr.Code)
	}
	if rr := put("/movie", map[string]any{}); rr.Code != http.StatusBadRequest {
		t.Fatalf("missing id = %d", rr.Code)
	}
	if rr := put("/movie/"+itoa(movie.ID), map[string]any{"id": 9999, "qualityProfileId": 2}); rr.Code != http.StatusAccepted {
		t.Fatalf("path id must win: %d %s", rr.Code, rr.Body.String())
	}
	var updated RadarrMovie
	rr = doJSON(t, router, "GET", "/movie/"+itoa(movie.ID), nil)
	_ = json.Unmarshal(rr.Body.Bytes(), &updated)
	if updated.QualityProfileID != 2 {
		t.Fatalf("quality profile = %d, want 2", updated.QualityProfileID)
	}
}

// Seerr re-requests a removed movie by reading it from lookup (with its id, unmonitored) and
// sending PUT /movie with the whole resource plus monitored=true; the download must restart.
func TestRemovedMovieIsRevivedByPut(t *testing.T) {
	api, _, db, fulfillRepo := setupLinkedMovieAPI(t, emptyQueueDownloader{})
	defer db.Close()
	excl := exclusions.NewStore(db.DB)
	api.SetServices(arrcommon.Services{Tags: tags.NewStore(db.DB), Exclusions: excl})
	router := setupPublicRouter(api)

	movie := addMatrix(t, router, nil)
	intentState := func() fulfillment.IntentState {
		t.Helper()
		intent, err := fulfillRepo.GetIntent(movie.FulfillmentIntentID)
		if err != nil {
			t.Fatal(err)
		}
		return intent.State
	}
	if intentState() == fulfillment.IntentCancelled {
		t.Fatal("a fresh movie must not start cancelled")
	}

	del := "/movie/" + itoa(movie.ID) + "?deleteFiles=true&addImportExclusion=true"
	for i := 0; i < 2; i++ {
		if rr := doJSON(t, router, "DELETE", del, nil); rr.Code != http.StatusOK {
			t.Fatalf("delete #%d = %d %s", i+1, rr.Code, rr.Body.String())
		}
	}
	if intentState() != fulfillment.IntentCancelled {
		t.Fatalf("intent after removal = %v, want cancelled", intentState())
	}
	if list, _ := excl.List(exclusions.Movie); len(list) != 1 || list[0].TmdbID != 603 {
		t.Fatalf("exclusions = %+v, want one entry for tmdb 603", list)
	}

	// The row stays, unmonitored, so lookup and GET /movie?tmdbId= still return its id.
	var found []map[string]any
	rr := doJSON(t, router, "GET", "/movie?tmdbId=603", nil)
	_ = json.Unmarshal(rr.Body.Bytes(), &found)
	if len(found) != 1 || found[0]["monitored"] != false {
		t.Fatalf("removed movie = %s, want one unmonitored row", rr.Body.String())
	}

	// Seerr spreads the movie it read and overrides these fields.
	found[0]["monitored"] = true
	found[0]["title"] = "The Matrix"
	found[0]["titleSlug"] = "603"
	found[0]["minimumAvailability"] = "released"
	found[0]["rootFolderPath"] = "/media/movies"
	found[0]["tags"] = []int{}
	found[0]["addOptions"] = map[string]any{"searchForMovie": true}
	rr = doJSON(t, router, "PUT", "/movie", found[0])
	if rr.Code != http.StatusAccepted {
		t.Fatalf("PUT /movie = %d %s", rr.Code, rr.Body.String())
	}
	var revived RadarrMovie
	_ = json.Unmarshal(rr.Body.Bytes(), &revived)
	if !revived.Monitored {
		t.Fatalf("response monitored = false, Seerr treats that as a failure: %s", rr.Body.String())
	}
	if intentState() != fulfillment.IntentWanted {
		t.Fatalf("intent after PUT = %v, want wanted", intentState())
	}
	if fenced, err := fulfillRepo.IsImportFenced(movie.FulfillmentIntentID); err != nil || fenced {
		t.Fatalf("import fence survived the PUT: %v %v", fenced, err)
	}

	// Repeating the PUT changes nothing.
	if rr := doJSON(t, router, "PUT", "/movie", found[0]); rr.Code != http.StatusAccepted || intentState() != fulfillment.IntentWanted {
		t.Fatalf("repeat PUT = %d, intent %v", rr.Code, intentState())
	}
}

func TestDeleteMovieUnknownAndCancelOnly(t *testing.T) {
	api, movieSvc, db, fulfillRepo := setupLinkedMovieAPI(t, emptyQueueDownloader{})
	defer db.Close()
	router := setupPublicRouter(api)

	if rr := doJSON(t, router, "DELETE", "/movie/9999?deleteFiles=true", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("delete unknown = %d", rr.Code)
	}
	movie := addMatrix(t, router, nil)
	if rr := doJSON(t, router, "DELETE", "/movie/"+itoa(movie.ID), nil); rr.Code != http.StatusOK {
		t.Fatalf("cancel-only delete = %d %s", rr.Code, rr.Body.String())
	}
	intent, _ := fulfillRepo.GetIntent(movie.FulfillmentIntentID)
	if intent.State != fulfillment.IntentCancelled {
		t.Fatalf("intent = %v, want cancelled", intent.State)
	}
	if got, _ := movieSvc.Get(movie.ID); got == nil {
		t.Fatal("cancel-only delete must keep the movie")
	}
}
