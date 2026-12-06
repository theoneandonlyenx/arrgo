package tmdb

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

func fixtureServer(t *testing.T, path, fixture string) *Client {
	t.Helper()
	body, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			t.Errorf("path = %s, want %s", r.URL.Path, path)
		}
		want := "alternative_titles,translations"
		if strings.HasPrefix(path, "/movie/") {
			want += ",release_dates"
		}
		if got := r.URL.Query().Get("append_to_response"); got != want {
			t.Errorf("append_to_response = %q, want %q", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(ts.Close)
	c := NewClient("test-key")
	c.SetBaseURL(ts.URL)
	return c
}

func TestClient_GetMovieDetailsDecodesIdentity(t *testing.T) {
	c := fixtureServer(t, "/movie/194", "testdata/movie_details.json")

	details, err := c.GetMovieDetails(194)
	if err != nil {
		t.Fatal(err)
	}
	if details.Title != "Amélie" || details.OriginalTitle != "Le Fabuleux Destin d'Amélie Poulain" || details.OriginalLanguage != "fr" {
		t.Fatalf("titles/language = %q %q %q", details.Title, details.OriginalTitle, details.OriginalLanguage)
	}
	if details.Runtime != 122 || details.ImdbID != "tt0211915" {
		t.Fatalf("runtime/imdb = %d %q", details.Runtime, details.ImdbID)
	}
	if len(details.AlternativeTitles.Titles) != 5 || details.AlternativeTitles.Titles[0].Title != "Amelie" {
		t.Fatalf("alternative titles = %+v", details.AlternativeTitles)
	}
	if len(details.Translations.Translations) != 3 || details.Translations.Translations[2].Data.Title != "Il favoloso mondo di Amélie" {
		t.Fatalf("translations = %+v", details.Translations)
	}

	want := []string{"Le Fabuleux Destin d'Amélie Poulain", "Amelie", "Die fabelhafte Welt der Amélie", "Il favoloso mondo di Amélie"}
	if got := details.AlternateTitles(); !reflect.DeepEqual(got, want) {
		t.Fatalf("AlternateTitles() = %q, want %q", got, want)
	}
}

func TestClient_GetTVShowDetailsDecodesIdentity(t *testing.T) {
	c := fixtureServer(t, "/tv/1429", "testdata/tv_details.json")

	details, err := c.GetTVShowDetails(1429)
	if err != nil {
		t.Fatal(err)
	}
	if details.Name != "Attack on Titan" || details.OriginalName != "進撃の巨人" || details.OriginalLanguage != "ja" {
		t.Fatalf("names/language = %q %q %q", details.Name, details.OriginalName, details.OriginalLanguage)
	}
	if !reflect.DeepEqual(details.OriginCountry, []string{"JP"}) || !reflect.DeepEqual(details.EpisodeRunTime, []int{24, 25}) {
		t.Fatalf("countries/runtime = %v %v", details.OriginCountry, details.EpisodeRunTime)
	}
	if len(details.AlternativeTitles.Results) != 3 || details.AlternativeTitles.Results[0].Title != "Shingeki no Kyojin" {
		t.Fatalf("alternative titles = %+v", details.AlternativeTitles)
	}
	if len(details.Translations.Translations) != 3 || details.Translations.Translations[1].Data.Name != "Ataque a los titanes" {
		t.Fatalf("translations = %+v", details.Translations)
	}

	want := []string{"進撃の巨人", "Shingeki no Kyojin", "L'Attaque des Titans", "Ataque a los titanes"}
	if got := details.AlternateTitles(); !reflect.DeepEqual(got, want) {
		t.Fatalf("AlternateTitles() = %q, want %q", got, want)
	}
}

func TestAlternateTitlesCapsAtSixty(t *testing.T) {
	details := MovieDetails{Title: "Primary"}
	for i := 0; i < 70; i++ {
		details.AlternativeTitles.Titles = append(details.AlternativeTitles.Titles, AlternativeTitle{Title: fmt.Sprintf("Alias %d", i)})
	}

	got := details.AlternateTitles()
	if len(got) != 60 || got[0] != "Alias 0" || got[59] != "Alias 59" {
		t.Fatalf("AlternateTitles() len=%d first=%q last=%q", len(got), got[0], got[len(got)-1])
	}
}
