package exclusions

import (
	"errors"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return NewStore(db.DB)
}

func TestAddIsIdempotent(t *testing.T) {
	s := newStore(t)
	first, err := s.Add(Exclusion{MediaType: Movie, TmdbID: 603, Title: "The Matrix", Year: 1999})
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.Add(Exclusion{MediaType: Movie, TmdbID: 603, Title: "Matrix", Year: 1999})
	if err != nil || again.ID != first.ID || again.Title != "Matrix" {
		t.Fatalf("repeat add = %+v, %v; want id %d with the refreshed title", again, err, first.ID)
	}
	if list, _ := s.List(Movie); len(list) != 1 {
		t.Fatalf("list = %d entries, want 1", len(list))
	}
}

func TestExcludedByTmdbAndTvdb(t *testing.T) {
	s := newStore(t)
	_, _ = s.Add(Exclusion{MediaType: Movie, TmdbID: 603, Title: "The Matrix"})
	_, _ = s.Add(Exclusion{MediaType: Show, TvdbID: 81189, Title: "Breaking Bad"})

	cases := []struct {
		name       string
		mt         MediaType
		tmdb, tvdb int
		want       bool
	}{
		{"movie by tmdb", Movie, 603, 0, true},
		{"other movie", Movie, 604, 0, false},
		{"movie id 0 never matches", Movie, 0, 0, false},
		{"show by tvdb", Show, 0, 81189, true},
		{"show other tvdb", Show, 0, 1, false},
		{"movie exclusion does not hide a show", Show, 603, 0, false},
		{"show exclusion does not hide a movie", Movie, 81189, 81189, false},
	}
	for _, c := range cases {
		got, err := s.Excluded(c.mt, c.tmdb, c.tvdb)
		if err != nil || got != c.want {
			t.Errorf("%s: Excluded = %v, %v; want %v", c.name, got, err, c.want)
		}
	}
}

func TestDeleteUnknown(t *testing.T) {
	s := newStore(t)
	if err := s.Delete(42); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete unknown = %v, want ErrNotFound", err)
	}
	if _, err := s.Get(42); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get unknown = %v, want ErrNotFound", err)
	}
	e, _ := s.Add(Exclusion{MediaType: Movie, TmdbID: 1})
	if err := s.Delete(e.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(e.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete = %v, want ErrNotFound", err)
	}
}

func TestAddRejectsInvalidInput(t *testing.T) {
	s := newStore(t)
	if _, err := s.Add(Exclusion{MediaType: "episode", TmdbID: 1}); err == nil {
		t.Fatal("invalid media type accepted")
	}
	if _, err := s.Add(Exclusion{MediaType: Movie}); err == nil {
		t.Fatal("exclusion without an ID accepted")
	}
}
