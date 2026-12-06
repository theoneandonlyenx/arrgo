package tags

import (
	"errors"
	"slices"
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
	// Tag links reference real titles.
	for _, id := range []int{1, 3, 7} {
		if _, err := db.Exec(`INSERT INTO movies(id, tmdb_id, title) VALUES (?, ?, 'm')`, id, id+1000); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []int{5, 9} {
		if _, err := db.Exec(`INSERT INTO shows(id, tmdb_id, title) VALUES (?, ?, 's')`, id, id+2000); err != nil {
			t.Fatal(err)
		}
	}
	return NewStore(db.DB)
}

func TestCreateIsIdempotentByLabel(t *testing.T) {
	s := newStore(t)
	a, err := s.Create("  Requester ")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Create("Requester")
	if err != nil || b.ID != a.ID {
		t.Fatalf("second create = %+v, %v, want id %d", b, err, a.ID)
	}
	if _, err := s.Create("   "); !errors.Is(err, ErrInvalidLabel) {
		t.Fatalf("blank label err = %v", err)
	}
	if list, _ := s.List(); len(list) != 1 {
		t.Fatalf("list = %+v, want one tag", list)
	}
}

func TestRenameAndDelete(t *testing.T) {
	s := newStore(t)
	tag, _ := s.Create("old")
	renamed, err := s.Rename(tag.ID, "new")
	if err != nil || renamed.Label != "new" {
		t.Fatalf("rename = %+v, %v", renamed, err)
	}
	if got, _ := s.Get(tag.ID); got.Label != "new" {
		t.Fatalf("label after rename = %q", got.Label)
	}
	if _, err := s.Rename(999, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rename unknown = %v", err)
	}
	if _, err := s.Rename(tag.ID, ""); !errors.Is(err, ErrInvalidLabel) {
		t.Fatalf("rename blank = %v", err)
	}
	if err := s.Delete(tag.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(tag.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete = %v", err)
	}
	if _, err := s.Get(tag.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get deleted = %v", err)
	}
}

func TestDeleteCascadesLinks(t *testing.T) {
	s := newStore(t)
	tag, _ := s.Create("gone")
	keep, _ := s.Create("keep")
	if err := s.SetMovieTags(7, []int{tag.ID, keep.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetShowTags(9, []int{tag.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(tag.ID); err != nil {
		t.Fatal(err)
	}
	if ids, _ := s.MovieTags(7); !slices.Equal(ids, []int{keep.ID}) {
		t.Fatalf("movie tags = %v, want only the kept tag", ids)
	}
	if ids, _ := s.ShowTags(9); len(ids) != 0 {
		t.Fatalf("show tags = %v, want none", ids)
	}
}

func TestSetTagsReplacesAndIgnoresUnknownIDs(t *testing.T) {
	s := newStore(t)
	a, _ := s.Create("a")
	b, _ := s.Create("b")
	if err := s.SetMovieTags(1, []int{a.ID, 12345, a.ID}); err != nil {
		t.Fatal(err)
	}
	if ids, _ := s.MovieTags(1); !slices.Equal(ids, []int{a.ID}) {
		t.Fatalf("tags = %v, want [%d]", ids, a.ID)
	}
	if err := s.SetMovieTags(1, []int{b.ID}); err != nil {
		t.Fatal(err)
	}
	if ids, _ := s.MovieTags(1); !slices.Equal(ids, []int{b.ID}) {
		t.Fatalf("tags after replace = %v, want [%d]", ids, b.ID)
	}
	if err := s.SetMovieTags(1, nil); err != nil {
		t.Fatal(err)
	}
	if ids, err := s.MovieTags(1); err != nil || ids == nil || len(ids) != 0 {
		t.Fatalf("cleared tags = %v, %v, want empty non-nil", ids, err)
	}
}

func TestDetails(t *testing.T) {
	s := newStore(t)
	a, _ := s.Create("a")
	_, _ = s.Create("unused")
	_ = s.SetMovieTags(3, []int{a.ID})
	_ = s.SetMovieTags(1, []int{a.ID})
	_ = s.SetShowTags(5, []int{a.ID})
	details, err := s.Details()
	if err != nil || len(details) != 2 {
		t.Fatalf("details = %+v, %v", details, err)
	}
	if !slices.Equal(details[0].MovieIDs, []int{1, 3}) || !slices.Equal(details[0].SeriesIDs, []int{5}) {
		t.Fatalf("details[0] = %+v", details[0])
	}
	if details[1].MovieIDs == nil || details[1].SeriesIDs == nil || len(details[1].MovieIDs) != 0 {
		t.Fatalf("unused tag details = %+v, want empty non-nil slices", details[1])
	}
}
