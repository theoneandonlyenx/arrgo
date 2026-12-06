package libraryimport

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

const maxAlternatives = 5

var (
	idTag     = regexp.MustCompile(`(?i)[\[{](tmdb|tvdb|imdb)(?:id)?[-=]([a-z0-9]+)[\]}]`)
	titleYear = regexp.MustCompile(`^(.+?)\s*\((\d{4})\)`)
)

// parsedName is what a folder or file name says about its title.
type parsedName struct {
	title  string
	year   int
	tmdbID int
	tvdbID int
	imdbID string
}

func parseName(name string) parsedName {
	var p parsedName
	for _, m := range idTag.FindAllStringSubmatch(name, -1) {
		switch strings.ToLower(m[1]) {
		case "tmdb":
			p.tmdbID, _ = strconv.Atoi(m[2])
		case "tvdb":
			p.tvdbID, _ = strconv.Atoi(m[2])
		case "imdb":
			if id := strings.ToLower(m[2]); strings.HasPrefix(id, "tt") {
				p.imdbID = id
			}
		}
	}
	rest := strings.TrimSpace(idTag.ReplaceAllString(name, " "))
	if m := titleYear.FindStringSubmatch(rest); m != nil {
		p.title = strings.TrimSpace(m[1])
		p.year, _ = strconv.Atoi(m[2])
		return p
	}
	if parsed := parser.Parse(rest); parsed.Title != "" {
		p.title, p.year = parsed.Title, parsed.Year
		return p
	}
	p.title = strings.Join(strings.Fields(strings.NewReplacer(".", " ", "_", " ").Replace(rest)), " ")
	return p
}

// normalizeTitle is the key two titles are compared by: case, punctuation,
// diacritics, "&"/"and" and stop words such as a leading "the" do not count.
func normalizeTitle(title string) string { return parser.CleanTitle(title) }

// matchResult is the outcome of matching one item.
type matchResult struct {
	match        *Candidate
	source       string
	confidence   Confidence
	alternatives []Candidate
}

// hit is one search result with every title it is known by.
type hit struct {
	candidate Candidate
	titles    []string
}

// MatchNext matches up to limit unmatched items against TMDb, saving each as
// it goes. A TMDb outage stops the batch and leaves the current item unmatched.
func (s *Service) MatchNext(ctx context.Context, limit int) (MatchProgress, error) {
	if s.deps.TMDb == nil {
		return MatchProgress{}, fmt.Errorf("match library items: %w", ErrTMDbUnavailable)
	}
	s.scanMu.Lock()
	defer s.scanMu.Unlock()

	items, err := s.repo.List(StateUnmatched)
	if err != nil {
		return MatchProgress{}, err
	}
	progress := MatchProgress{Remaining: len(items)}
	for _, item := range items {
		if progress.Matched >= limit {
			break
		}
		if err := ctx.Err(); err != nil {
			return progress, fmt.Errorf("match library items: %w", err)
		}
		result, err := s.matchItem(item)
		if err != nil {
			return progress, fmt.Errorf("match %s: %w: %w", item.Name, ErrTMDbUnavailable, err)
		}
		item.Match, item.MatchSource, item.Confidence, item.Alternatives = result.match, result.source, result.confidence, result.alternatives
		item.State, item.UpdatedAt = StateMatched, s.deps.Clock.Now()
		if err := s.repo.Upsert(item); err != nil {
			return progress, err
		}
		progress.Matched++
		progress.Remaining--
	}
	return progress, nil
}

// matchItem tries ID tags first, then a title search. Any returned error is a
// TMDb outage; a tag TMDb does not know falls through to the next source.
func (s *Service) matchItem(item *Item) (matchResult, error) {
	name := item.Name
	if item.Path == firstFilePath(item) {
		name = strings.TrimSuffix(name, filepath.Ext(name))
	}
	p := parseName(name)
	tm := s.deps.TMDb
	if item.MediaType == MediaShow {
		if p.tvdbID > 0 {
			show, err := tm.FindTVByTVDBID(p.tvdbID)
			if err != nil {
				return matchResult{}, err
			}
			if show != nil {
				return tagMatch(showCandidate(*show), SourceTVDBTag), nil
			}
		}
		if p.tmdbID > 0 {
			show, err := tm.GetTVShowDetails(p.tmdbID)
			if err != nil && !errors.Is(err, tmdb.ErrNotFound) {
				return matchResult{}, err
			}
			if err == nil {
				return tagMatch(showDetailsCandidate(show), SourceTMDbTag), nil
			}
		}
		if p.imdbID != "" {
			found, err := tm.FindByIMDbID(p.imdbID)
			if err != nil {
				return matchResult{}, err
			}
			if len(found.TVResults) > 0 {
				return tagMatch(showCandidate(found.TVResults[0]), SourceIMDbTag), nil
			}
		}
		if p.title == "" {
			return rank(p, nil), nil
		}
		results, err := tm.SearchTV(p.title)
		if err != nil {
			return matchResult{}, err
		}
		hits := make([]hit, 0, len(results.Results))
		for _, r := range results.Results {
			hits = append(hits, hit{showCandidate(r), []string{r.Name, r.OriginalName}})
		}
		return rank(p, hits), nil
	}

	if p.tmdbID > 0 {
		movie, err := tm.GetMovieDetails(p.tmdbID)
		if err != nil && !errors.Is(err, tmdb.ErrNotFound) {
			return matchResult{}, err
		}
		if err == nil {
			return tagMatch(movieDetailsCandidate(movie), SourceTMDbTag), nil
		}
	}
	if p.imdbID != "" {
		found, err := tm.FindByIMDbID(p.imdbID)
		if err != nil {
			return matchResult{}, err
		}
		if len(found.MovieResults) > 0 {
			return tagMatch(movieCandidate(found.MovieResults[0]), SourceIMDbTag), nil
		}
	}
	if p.title == "" {
		return rank(p, nil), nil
	}
	results, err := tm.SearchMovies(p.title)
	if err != nil {
		return matchResult{}, err
	}
	hits := make([]hit, 0, len(results.Results))
	for _, r := range results.Results {
		hits = append(hits, hit{movieCandidate(r), []string{r.Title, r.OriginalTitle}})
	}
	return rank(p, hits), nil
}

func firstFilePath(item *Item) string {
	if len(item.Files) == 0 {
		return ""
	}
	return item.Files[0].Path
}

func tagMatch(c Candidate, source string) matchResult {
	return matchResult{match: &c, source: source, confidence: ConfidenceHigh, alternatives: []Candidate{}}
}

// rank picks the best search result and how sure the pick is: high needs a
// unique title and year match, medium a unique title within a year.
func rank(p parsedName, hits []hit) matchResult {
	if len(hits) == 0 {
		return matchResult{source: SourceSearch, confidence: ConfidenceNone, alternatives: []Candidate{}}
	}
	key := normalizeTitle(p.title)
	var sameTitle, sameTitleYear []Candidate
	for _, h := range hits {
		for _, t := range h.titles {
			if t != "" && normalizeTitle(t) == key {
				sameTitle = append(sameTitle, h.candidate)
				if p.year != 0 && h.candidate.Year == p.year {
					sameTitleYear = append(sameTitleYear, h.candidate)
				}
				break
			}
		}
	}
	result := matchResult{source: SourceSearch, confidence: ConfidenceLow}
	best := hits[0].candidate
	switch {
	case len(sameTitleYear) == 1:
		best, result.source, result.confidence = sameTitleYear[0], SourceTitleYear, ConfidenceHigh
	case len(sameTitle) == 1 && (p.year == 0 || abs(sameTitle[0].Year-p.year) <= 1):
		best, result.confidence = sameTitle[0], ConfidenceMedium
	case len(sameTitleYear) > 0:
		best = sameTitleYear[0]
	case len(sameTitle) > 0:
		best = sameTitle[0]
	}
	result.match = &best
	seen := map[int]bool{best.TmdbID: true}
	result.alternatives = []Candidate{}
	for _, h := range hits {
		if len(result.alternatives) == maxAlternatives {
			break
		}
		if !seen[h.candidate.TmdbID] {
			seen[h.candidate.TmdbID] = true
			result.alternatives = append(result.alternatives, h.candidate)
		}
	}
	return result
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// UpdateItem applies a review decision: a manual TMDb match and/or skipping.
func (s *Service) UpdateItem(ctx context.Context, id int64, u ItemUpdate) (*Item, error) {
	if u.TmdbID == nil && u.Skip == nil {
		return nil, fmt.Errorf("update item %d: nothing to change: %w", id, ErrInvalidRequest)
	}
	s.scanMu.Lock()
	defer s.scanMu.Unlock()

	item, err := s.repo.Get(id)
	if err != nil {
		return nil, fmt.Errorf("update item %d: %w", id, err)
	}
	switch item.State {
	case StateUnmatched, StateMatched, StateSkipped, StateFailed:
	default:
		return nil, fmt.Errorf("update item %d in state %s: %w", id, item.State, ErrItemBusy)
	}
	if u.TmdbID != nil {
		match, err := s.lookup(item.MediaType, *u.TmdbID)
		if err != nil {
			return nil, fmt.Errorf("update item %d: %w", id, err)
		}
		item.Match, item.MatchSource, item.Confidence = match, SourceManual, ConfidenceHigh
		item.State, item.Reason = StateMatched, ""
	}
	if u.Skip != nil {
		switch {
		case *u.Skip:
			item.State = StateSkipped
		case item.Match != nil || item.Confidence != "":
			item.State = StateMatched
		default:
			item.State = StateUnmatched
		}
	}
	item.UpdatedAt = s.deps.Clock.Now()
	if err := s.repo.Upsert(item); err != nil {
		return nil, err
	}
	return item, nil
}

// lookup resolves a manually chosen TMDb ID to a candidate of the item's type.
func (s *Service) lookup(media MediaType, tmdbID int) (*Candidate, error) {
	if tmdbID <= 0 {
		return nil, fmt.Errorf("tmdb id %d: %w", tmdbID, ErrInvalidRequest)
	}
	if s.deps.TMDb == nil {
		return nil, ErrTMDbUnavailable
	}
	var c Candidate
	var err error
	if media == MediaShow {
		var show *tmdb.TVShowDetails
		if show, err = s.deps.TMDb.GetTVShowDetails(tmdbID); err == nil {
			c = showDetailsCandidate(show)
		}
	} else {
		var movie *tmdb.MovieDetails
		if movie, err = s.deps.TMDb.GetMovieDetails(tmdbID); err == nil {
			c = movieDetailsCandidate(movie)
		}
	}
	switch {
	case errors.Is(err, tmdb.ErrNotFound):
		return nil, fmt.Errorf("tmdb id %d: %w", tmdbID, ErrInvalidRequest)
	case err != nil:
		return nil, fmt.Errorf("look up tmdb id %d: %w: %w", tmdbID, ErrTMDbUnavailable, err)
	}
	return &c, nil
}

func movieCandidate(r tmdb.MovieResult) Candidate {
	return Candidate{TmdbID: r.ID, Title: r.Title, Year: yearOf(r.Year), PosterPath: r.PosterPath}
}

func movieDetailsCandidate(d *tmdb.MovieDetails) Candidate {
	return Candidate{TmdbID: d.ID, Title: d.Title, Year: yearOf(d.ReleaseDate), PosterPath: d.PosterPath}
}

func showCandidate(r tmdb.TVShowResult) Candidate {
	return Candidate{TmdbID: r.ID, Title: r.Name, Year: yearOf(r.FirstAirDate), PosterPath: r.PosterPath}
}

func showDetailsCandidate(d *tmdb.TVShowDetails) Candidate {
	return Candidate{TmdbID: d.ID, Title: d.Name, Year: yearOf(d.FirstAirDate), PosterPath: d.PosterPath}
}

// yearOf reads the year of a TMDb date such as "1995-12-15"; 0 when unknown.
func yearOf(date string) int {
	if len(date) < 4 {
		return 0
	}
	year, _ := strconv.Atoi(date[:4])
	return year
}
