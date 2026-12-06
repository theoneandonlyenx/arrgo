package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

func TestMovieProcessingFlow_WithTMDb(t *testing.T) {
	tmdbMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/movie/550" {
			json.NewEncoder(w).Encode(tmdb.MovieDetails{
				ID:          550,
				Title:       "Fight Club",
				Overview:    "An insomniac office worker...",
				PosterPath:  "/pB8BM7r0OpY.jpg",
				ReleaseDate: "1999-10-15",
			})
			return
		}
		if r.URL.Path == "/search/movie" {
			q := r.URL.Query().Get("query")
			if q == "Fight Club" {
				json.NewEncoder(w).Encode(tmdb.SearchResult{
					Results: []tmdb.MovieResult{
						{ID: 550, Title: "Fight Club", Year: "1999-10-15"},
					},
					TotalResults: 1,
				})
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer tmdbMock.Close()

	db := newTestDatabase(t, config.DatabaseConfig{Path: ":memory:"})
	defer db.Close()

	cfg := &config.Config{
		Media: config.MediaConfig{MoviesPath: "/movies"},
	}

	tmdbClient := tmdb.NewClient("test-key")
	tmdbClient.SetBaseURL(tmdbMock.URL)

	movieSvc := movies.NewService(db, cfg, nil, tmdbClient, nil, nil, nil, nil)

	t.Run("Enrich Metadata on Add", func(t *testing.T) {
		movie := &movies.Movie{
			TmdbID:           550,
			Title:            "Fight Club", // Basic title
			Year:             1999,
			QualityProfileID: 1,
			RootFolderPath:   "/movies",
			Monitored:        true,
		}

		err := movieSvc.Add(movie, false)
		if err != nil {
			t.Fatalf("Failed to add movie: %v", err)
		}

		savedMovie, err := movieSvc.Get(movie.ID)
		if err != nil {
			t.Fatalf("Failed to get movie: %v", err)
		}

		if savedMovie.Overview != "An insomniac office worker..." {
			t.Errorf("Expected overview to be enriched, got: %s", savedMovie.Overview)
		}
		if savedMovie.PosterPath != "/pB8BM7r0OpY.jpg" {
			t.Errorf("Expected poster path to be enriched, got: %s", savedMovie.PosterPath)
		}
	})

	t.Run("Search Metadata", func(t *testing.T) {
		results, err := movieSvc.SearchMetadata("Fight Club")
		if err != nil {
			t.Fatalf("SearchMetadata failed: %v", err)
		}

		if len(results) == 0 {
			t.Fatal("Expected search results")
		}
		if results[0].ID != 550 {
			t.Errorf("Expected result ID 550, got %d", results[0].ID)
		}
	})
}
