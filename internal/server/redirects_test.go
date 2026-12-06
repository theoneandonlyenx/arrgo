package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

func TestResolveLibraryID(t *testing.T) {
	items := []movies.Movie{
		{ID: 1, Title: "Project Hail Mary", Year: 2026},
		{ID: 2, Title: "The Matrix (Extra: Cut)", Year: 1999},
	}
	fields := func(m movies.Movie) (int, string, int) { return m.ID, m.Title, m.Year }

	tests := []struct {
		name   string
		slug   string
		wantID int
		wantOK bool
	}{
		{name: "numeric id", slug: "1", wantID: 1, wantOK: true},
		{name: "title slug with year", slug: "project-hail-mary-2026", wantID: 1, wantOK: true},
		{name: "title slug without year", slug: "project-hail-mary", wantID: 1, wantOK: true},
		{name: "punctuation folded", slug: "the-matrix-extra-cut-1999", wantID: 2, wantOK: true},
		{name: "wrong year", slug: "project-hail-mary-1999", wantID: 0, wantOK: false},
		{name: "unknown title", slug: "no-such-movie-2026", wantID: 0, wantOK: false},
		{name: "unknown numeric", slug: "999", wantID: 0, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, ok := resolveLibraryID(func() ([]movies.Movie, error) { return items, nil }, fields, tt.slug)
			if ok != tt.wantOK || id != tt.wantID {
				t.Errorf("resolveLibraryID(%q) = (%d, %v), want (%d, %v)", tt.slug, id, ok, tt.wantID, tt.wantOK)
			}
		})
	}
}

func TestSlugify(t *testing.T) {
	tests := map[string]string{
		"Project Hail Mary":     "project-hail-mary",
		"The Matrix (1999)":     "the-matrix-1999",
		"Dune: Part Two":        "dune-part-two",
		"  Odd  Spacing  Here ": "odd-spacing-here",
		"À la carte":            "à-la-carte",
	}
	for in, want := range tests {
		if got := slugify(in); got != want {
			t.Errorf("slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSplitSlugYear(t *testing.T) {
	tests := []struct {
		in       string
		wantSlug string
		wantYear int
	}{
		{in: "project-hail-mary-2026", wantSlug: "project-hail-mary", wantYear: 2026},
		{in: "no-year", wantSlug: "no-year", wantYear: 0},
		{in: "short-25", wantSlug: "short-25", wantYear: 0},
	}
	for _, tt := range tests {
		slug, year := splitSlugYear(tt.in)
		if slug != tt.wantSlug || year != tt.wantYear {
			t.Errorf("splitSlugYear(%q) = (%q, %d), want (%q, %d)", tt.in, slug, year, tt.wantSlug, tt.wantYear)
		}
	}
}

func TestSeerrRedirectsWithoutServices(t *testing.T) {
	cfg := &config.Config{Server: config.ServerConfig{Port: 8080, Host: "localhost"}}
	mockUser, mockSession := NewMockAuthServices()
	srv := New(cfg, nil, nil, nil, nil, nil, nil, NewMockSettingsService(), mockUser, mockSession, nil, nil, nil, nil)
	for _, path := range []string{"/movie/project-hail-mary-2026", "/movie/1", "/series/whatever"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rr := httptest.NewRecorder()
		srv.router.ServeHTTP(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Errorf("%s: got %d, want 404 (no services wired)", path, rr.Code)
		}
	}
}
