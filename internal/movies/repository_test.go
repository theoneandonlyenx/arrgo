package movies

import (
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"testing"
	"time"
)

func newTestDB(t *testing.T) *database.DB {
	t.Helper()
	cfg := config.DatabaseConfig{Path: ":memory:"}
	db, err := database.New(cfg)
	if err != nil {
		t.Fatalf("Failed to create database: %v", err)
	}
	return db
}

func TestRepository(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()

	repo := NewRepository(db)

	t.Run("Create and Get", func(t *testing.T) {
		movie := &Movie{
			TmdbID:           123,
			Title:            "Test Movie",
			Year:             2023,
			Overview:         "A test movie",
			PosterPath:       "/path.jpg",
			Monitored:        true,
			QualityProfileID: 1,
			RootFolderPath:   "/movies",
		}

		err := repo.Create(movie)
		if err != nil {
			t.Fatalf("Failed to create movie: %v", err)
		}

		if movie.ID == 0 {
			t.Error("Expected ID to be set after create")
		}

		fetched, err := repo.Get(movie.ID)
		if err != nil {
			t.Fatalf("Failed to get movie: %v", err)
		}

		if fetched.Title != movie.Title {
			t.Errorf("Expected title %q, got %q", movie.Title, fetched.Title)
		}
		if fetched.TmdbID != movie.TmdbID {
			t.Errorf("Expected TmdbID %d, got %d", movie.TmdbID, fetched.TmdbID)
		}
	})

	t.Run("GetByTmdbID", func(t *testing.T) {
		movie := &Movie{
			TmdbID:           456,
			Title:            "Another Movie",
			Year:             2024,
			Monitored:        true,
			QualityProfileID: 1,
		}
		if err := repo.Create(movie); err != nil {
			t.Fatalf("Failed to create movie: %v", err)
		}

		fetched, err := repo.GetByTmdbID(456)
		if err != nil {
			t.Fatalf("Failed to get movie by TmdbID: %v", err)
		}
		if fetched == nil {
			t.Fatal("Expected movie to be found")
		}
		if fetched.ID != movie.ID {
			t.Errorf("Expected ID %d, got %d", movie.ID, fetched.ID)
		}
	})

	t.Run("List", func(t *testing.T) {

		movies, err := repo.List()
		if err != nil {
			t.Fatalf("Failed to list movies: %v", err)
		}

		if len(movies) < 2 {
			t.Errorf("Expected at least 2 movies, got %d", len(movies))
		}
	})

	t.Run("Delete", func(t *testing.T) {
		movie := &Movie{
			TmdbID:           789,
			Title:            "Delete Me",
			Year:             2020,
			Monitored:        false,
			QualityProfileID: 1,
		}
		repo.Create(movie)

		if err := repo.Tombstone(movie.ID, time.Now()); err != nil {
			t.Fatalf("Failed to tombstone movie: %v", err)
		}

		fetched, err := repo.Get(movie.ID)
		if err != nil {
			t.Fatalf("Failed to check deleted movie: %v", err)
		}
		if fetched != nil {
			t.Error("Expected movie to be deleted, but found it")
		}
	})

	t.Run("Non Existent", func(t *testing.T) {
		fetched, err := repo.Get(99999)
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}
		if fetched != nil {
			t.Error("Expected nil for non-existent movie")
		}
	})
}
