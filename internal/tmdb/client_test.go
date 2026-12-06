package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClient_GetMovieDetails(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/movie/550" {
			t.Errorf("Expected path /movie/550, got %s", r.URL.Path)
		}
		if r.URL.Query().Get("api_key") != "test-key" {
			t.Errorf("Expected api_key=test-key, got %s", r.URL.Query().Get("api_key"))
		}

		resp := MovieDetails{
			ID:          550,
			Title:       "Fight Club",
			Overview:    "An insomniac office worker...",
			ReleaseDate: "1999-10-15",
			Runtime:     139,
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer ts.Close()

	config := NewClient("test-key")
	config.baseURL = ts.URL

	details, err := config.GetMovieDetails(550)
	if err != nil {
		t.Fatalf("Failed to get movie details: %v", err)
	}

	if details.Title != "Fight Club" {
		t.Errorf("Expected title 'Fight Club', got '%s'", details.Title)
	}
	if details.ID != 550 {
		t.Errorf("Expected ID 550, got %d", details.ID)
	}
}

func TestClient_SearchTV(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search/tv" {
			t.Errorf("Expected path /search/tv, got %s", r.URL.Path)
		}
		if r.URL.Query().Get("query") != "severance" {
			t.Errorf("Expected query=severance, got %s", r.URL.Query().Get("query"))
		}
		resp := TVSearchResult{
			Results: []TVShowResult{
				{ID: 95396, Name: "Severance", FirstAirDate: "2022-02-18"},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer ts.Close()

	c := NewClient("test-key")
	c.baseURL = ts.URL

	result, err := c.SearchTV("severance")
	if err != nil {
		t.Fatalf("Failed to search TV: %v", err)
	}
	if len(result.Results) != 1 || result.Results[0].Name != "Severance" || result.Results[0].ID != 95396 {
		t.Errorf("Unexpected search result: %+v", result.Results)
	}
}

func TestClient_FindTVByTVDBID(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/find/408629" {
			t.Errorf("Expected path /find/408629, got %s", r.URL.Path)
		}
		if r.URL.Query().Get("external_source") != "tvdb_id" {
			t.Errorf("Expected external_source=tvdb_id, got %s", r.URL.Query().Get("external_source"))
		}
		_ = json.NewEncoder(w).Encode(TVFindResult{TVResults: []TVShowResult{{ID: 9999, Name: "BLUE LOCK", FirstAirDate: "2022-10-09"}}})
	}))
	defer ts.Close()

	c := NewClient("test-key")
	c.baseURL = ts.URL
	result, err := c.FindTVByTVDBID(408629)
	if err != nil {
		t.Fatalf("FindTVByTVDBID: %v", err)
	}
	if result == nil || result.ID != 9999 || result.Name != "BLUE LOCK" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestClient_GetTVShowDetails(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tv/95396" {
			t.Errorf("Expected path /tv/95396, got %s", r.URL.Path)
		}
		resp := TVShowDetails{
			ID:           95396,
			Name:         "Severance",
			FirstAirDate: "2022-02-18",
			Status:       "Returning Series",
			Seasons: []TVSeasonSummary{
				{ID: 135425, Name: "Season 1", SeasonNumber: 1, EpisodeCount: 9},
				{ID: 206669, Name: "Season 2", SeasonNumber: 2, EpisodeCount: 10},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer ts.Close()

	c := NewClient("test-key")
	c.baseURL = ts.URL

	details, err := c.GetTVShowDetails(95396)
	if err != nil {
		t.Fatalf("Failed to get TV details: %v", err)
	}
	if details.Name != "Severance" || details.Status != "Returning Series" || len(details.Seasons) != 2 {
		t.Errorf("Unexpected details: %+v", details)
	}
}

func TestClient_GetTVExternalIDs(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tv/95396/external_ids" {
			t.Errorf("Expected path /tv/95396/external_ids, got %s", r.URL.Path)
		}
		resp := TVExternalIDs{ID: 95396, ImdbID: "tt11280740", TvdbID: 365912}
		json.NewEncoder(w).Encode(resp)
	}))
	defer ts.Close()

	c := NewClient("test-key")
	c.baseURL = ts.URL

	ids, err := c.GetTVExternalIDs(95396)
	if err != nil {
		t.Fatalf("Failed to get external IDs: %v", err)
	}
	if ids.ImdbID != "tt11280740" || ids.TvdbID != 365912 {
		t.Errorf("Unexpected external IDs: %+v", ids)
	}
}

func TestClient_GetTVSeason(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tv/95396/season/1" {
			t.Errorf("Expected path /tv/95396/season/1, got %s", r.URL.Path)
		}
		resp := TVSeasonDetails{
			SeasonNumber: 1,
			Episodes: []TVEpisode{
				{ID: 2754503, Name: "Good News About Hell", EpisodeNumber: 1, SeasonNumber: 1, AirDate: "2022-02-18"},
				{ID: 2754504, Name: "Half Loop", EpisodeNumber: 2, SeasonNumber: 1, AirDate: "2022-02-18"},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer ts.Close()

	c := NewClient("test-key")
	c.baseURL = ts.URL

	season, err := c.GetTVSeason(95396, 1)
	if err != nil {
		t.Fatalf("Failed to get TV season: %v", err)
	}
	if season.SeasonNumber != 1 || len(season.Episodes) != 2 || season.Episodes[0].Name != "Good News About Hell" {
		t.Errorf("Unexpected season: %+v", season)
	}
}

func TestClient_GetTVShowDetailsError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer ts.Close()

	c := NewClient("test-key")
	c.baseURL = ts.URL

	if _, err := c.GetTVShowDetails(999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("404 = %v, want ErrNotFound", err)
	}
	if _, err := c.GetMovieDetails(999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("404 = %v, want ErrNotFound", err)
	}
}

func TestClient_FindByIMDbID(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/find/tt0113277" {
			t.Errorf("Expected path /find/tt0113277, got %s", r.URL.Path)
		}
		if r.URL.Query().Get("external_source") != "imdb_id" {
			t.Errorf("Expected external_source=imdb_id, got %s", r.URL.Query().Get("external_source"))
		}
		_, _ = w.Write([]byte(`{"movie_results":[{"id":949,"title":"Heat","release_date":"1995-12-15"}],"tv_results":[]}`))
	}))
	defer ts.Close()

	c := NewClient("test-key")
	c.baseURL = ts.URL
	result, err := c.FindByIMDbID("tt0113277")
	if err != nil {
		t.Fatalf("FindByIMDbID: %v", err)
	}
	if len(result.MovieResults) != 1 || result.MovieResults[0].ID != 949 || len(result.TVResults) != 0 {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestClient_SetAPIKeyAppliesToLaterRequests(t *testing.T) {
	var got []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Query().Get("api_key"))
		json.NewEncoder(w).Encode(MovieDetails{ID: 1})
	}))
	defer ts.Close()

	c := NewClient("")
	c.baseURL = ts.URL
	if c.HasAPIKey() {
		t.Fatal("empty client must report no key")
	}
	c.SetAPIKey("new&key")
	if _, err := c.GetMovieDetails(1); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "new&key" {
		t.Fatalf("api_key sent = %q, want the escaped new key", got)
	}
}

func TestClient_CheckAPIKey(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/configuration" {
			t.Errorf("path = %s", r.URL.Path)
		}
		switch r.URL.Query().Get("api_key") {
		case "good":
			w.Write([]byte(`{}`))
		case "down":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer ts.Close()

	c := NewClient("saved")
	c.baseURL = ts.URL
	if err := c.CheckAPIKey(context.Background(), "good"); err != nil {
		t.Fatalf("good key: %v", err)
	}
	if err := c.CheckAPIKey(context.Background(), "bad"); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("bad key err = %v, want ErrInvalidAPIKey", err)
	}
	if err := c.CheckAPIKey(context.Background(), "down"); err == nil || errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("outage must be an error other than ErrInvalidAPIKey, got %v", err)
	}
	if c.key() != "saved" {
		t.Fatal("CheckAPIKey must not change the client's key")
	}
}

func TestClient_ErrorsNeverContainAPIKey(t *testing.T) {
	const key = "secret-tmdb-key"
	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL
	server.Close() // refused connections yield *url.Error carrying the full request URL
	client := NewClient(key)
	client.SetBaseURL(url)

	_, err1 := client.GetMovieDetails(1)
	_, err2 := client.SearchMovies("x")
	_, err3 := client.SearchTV("x")
	_, err4 := client.FindTVByTVDBID(1)
	_, err5 := client.GetTVExternalIDs(1)
	_, err6 := client.GetTVSeason(1, 1)
	err7 := client.CheckAPIKey(context.Background(), key)
	_, err8 := client.FindByIMDbID("tt1")
	for i, err := range []error{err1, err2, err3, err4, err5, err6, err7, err8} {
		if err == nil {
			t.Fatalf("call %d: expected error", i+1)
		}
		if strings.Contains(err.Error(), key) {
			t.Fatalf("call %d: error leaks api key: %v", i+1, err)
		}
	}
}
