package server

import (
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/shows"

	"github.com/go-chi/chi/v5"
)

// Seerr's "Open in Radarr/Sonarr" links point at Radarr/Sonarr UI paths that
// ArrGo's SPA does not have; these handlers map them to ArrGo detail views.

func (s *Server) handleMovieRedirect(w http.ResponseWriter, r *http.Request) {
	if s.movieService == nil {
		http.NotFound(w, r)
		return
	}
	id, ok := resolveLibraryID(s.movieService.List, func(m movies.Movie) (int, string, int) {
		return m.ID, m.Title, m.Year
	}, chi.URLParam(r, "idOrSlug"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/#movies/"+strconv.Itoa(id), http.StatusFound)
}

func (s *Server) handleShowRedirect(w http.ResponseWriter, r *http.Request) {
	if s.showService == nil {
		http.NotFound(w, r)
		return
	}
	id, ok := resolveLibraryID(s.showService.List, func(sh shows.Show) (int, string, int) {
		return sh.ID, sh.Title, sh.Year
	}, chi.URLParam(r, "idOrSlug"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/#shows/"+strconv.Itoa(id), http.StatusFound)
}

// resolveLibraryID accepts a numeric id or a Seerr slug with an optional year,
// e.g. project-hail-mary-2026.
func resolveLibraryID[T any](list func() ([]T, error), fields func(T) (id int, title string, year int), idOrSlug string) (int, bool) {
	items, err := list()
	if err != nil {
		return 0, false
	}
	titleSlug, year := splitSlugYear(idOrSlug)
	for _, item := range items {
		id, title, itemYear := fields(item)
		if n, err := strconv.Atoi(idOrSlug); err == nil {
			if id == n {
				return id, true
			}
			continue
		}
		if year > 0 && itemYear != year {
			continue
		}
		if slugify(title) == titleSlug {
			return id, true
		}
	}
	return 0, false
}

func splitSlugYear(slug string) (string, int) {
	if len(slug) < 6 {
		return slug, 0
	}
	idx := strings.LastIndexByte(slug, '-')
	if idx < 0 || len(slug)-idx-1 != 4 {
		return slug, 0
	}
	year, err := strconv.Atoi(slug[idx+1:])
	if err != nil || year < 1900 {
		return slug, 0
	}
	return slug[:idx], year
}

// slugify matches Seerr's slug form: lowercase, non-alphanumeric runs collapsed to one hyphen.
func slugify(title string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(title) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevDash = false
			continue
		}
		if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}
