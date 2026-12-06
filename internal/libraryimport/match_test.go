package libraryimport

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

type fakeTMDb struct {
	movies        map[string][]tmdb.MovieResult
	shows         map[string][]tmdb.TVShowResult
	movieDetails  map[int]*tmdb.MovieDetails
	showDetails   map[int]*tmdb.TVShowDetails
	tvdb          map[int]*tmdb.TVShowResult
	imdb          map[string]*tmdb.FindResult
	down          bool
	searchQueries []string
}

var errDown = errors.New("tmdb is down")

func (f *fakeTMDb) SearchMovies(q string) (*tmdb.SearchResult, error) {
	f.searchQueries = append(f.searchQueries, q)
	if f.down {
		return nil, errDown
	}
	return &tmdb.SearchResult{Results: f.movies[q]}, nil
}

func (f *fakeTMDb) SearchTV(q string) (*tmdb.TVSearchResult, error) {
	f.searchQueries = append(f.searchQueries, q)
	if f.down {
		return nil, errDown
	}
	return &tmdb.TVSearchResult{Results: f.shows[q]}, nil
}

func (f *fakeTMDb) GetMovieDetails(id int) (*tmdb.MovieDetails, error) {
	if f.down {
		return nil, errDown
	}
	if d := f.movieDetails[id]; d != nil {
		return d, nil
	}
	return nil, tmdb.ErrNotFound
}

func (f *fakeTMDb) GetTVShowDetails(id int) (*tmdb.TVShowDetails, error) {
	if f.down {
		return nil, errDown
	}
	if d := f.showDetails[id]; d != nil {
		return d, nil
	}
	return nil, tmdb.ErrNotFound
}

func (f *fakeTMDb) FindTVByTVDBID(id int) (*tmdb.TVShowResult, error) {
	if f.down {
		return nil, errDown
	}
	return f.tvdb[id], nil
}

func (f *fakeTMDb) FindByIMDbID(id string) (*tmdb.FindResult, error) {
	if f.down {
		return nil, errDown
	}
	if r := f.imdb[id]; r != nil {
		return r, nil
	}
	return &tmdb.FindResult{}, nil
}

func mr(id int, title, date string) tmdb.MovieResult {
	return tmdb.MovieResult{ID: id, Title: title, Year: date}
}

func tr(id int, name, date string) tmdb.TVShowResult {
	return tmdb.TVShowResult{ID: id, Name: name, FirstAirDate: date}
}

// scanned returns a service that has scanned the given movie and show folders.
func scanned(t *testing.T, tm TMDb, movieDirs, showDirs []string) (*Service, map[string]*Item) {
	t.Helper()
	movies, shows := t.TempDir(), t.TempDir()
	for _, d := range movieDirs {
		writeFile(t, filepath.Join(movies, d, "movie.mkv"), "m")
	}
	for _, d := range showDirs {
		writeFile(t, filepath.Join(shows, d, "Season 1", "ep.S01E01.mkv"), "e")
	}
	roots := Roots{Movies: []string{movies}, Shows: []string{shows}}
	s := newScanService(t, testDB(t), tm, &roots)
	o, err := s.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s, itemsByName(t, o)
}

func matchAll(t *testing.T, s *Service) map[string]*Item {
	t.Helper()
	if _, err := s.MatchNext(context.Background(), 100); err != nil {
		t.Fatal(err)
	}
	o, err := s.Overview()
	if err != nil {
		t.Fatal(err)
	}
	return itemsByName(t, o)
}

func TestMatchIDTagsAreHighConfidence(t *testing.T) {
	tm := &fakeTMDb{
		movieDetails: map[int]*tmdb.MovieDetails{949: {ID: 949, Title: "Heat", ReleaseDate: "1995-12-15"}},
		showDetails:  map[int]*tmdb.TVShowDetails{1396: {ID: 1396, Name: "Breaking Bad", FirstAirDate: "2008-01-20"}},
		tvdb:         map[int]*tmdb.TVShowResult{81189: {ID: 1396, Name: "Breaking Bad", FirstAirDate: "2008-01-20"}},
		imdb: map[string]*tmdb.FindResult{"tt0133093": {MovieResults: []tmdb.MovieResult{mr(603, "The Matrix", "1999-03-31")}},
			"tt0944947": {TVResults: []tmdb.TVShowResult{tr(1399, "Game of Thrones", "2011-04-17")}}},
	}
	s, _ := scanned(t, tm,
		[]string{"Whatever {tmdb-949}", "Other [tmdbid-949]", "Matrix {imdb-tt0133093}"},
		[]string{"BB [tvdbid-81189]", "Whatever {tmdb-1396}", "GoT {imdb-tt0944947}"})
	got := matchAll(t, s)
	want := map[string]struct {
		id     int
		source string
	}{
		"Whatever {tmdb-949}": {949, SourceTMDbTag}, "Other [tmdbid-949]": {949, SourceTMDbTag}, "Matrix {imdb-tt0133093}": {603, SourceIMDbTag},
		"BB [tvdbid-81189]": {1396, SourceTVDBTag}, "Whatever {tmdb-1396}": {1396, SourceTMDbTag}, "GoT {imdb-tt0944947}": {1399, SourceIMDbTag},
	}
	for name, w := range want {
		it := got[name]
		if it == nil || it.State != StateMatched || it.Confidence != ConfidenceHigh || it.Match == nil || it.Match.TmdbID != w.id || it.MatchSource != w.source {
			t.Errorf("%s = %#v", name, it)
		}
	}
	if len(tm.searchQueries) != 0 {
		t.Fatalf("tags must not search, searched %v", tm.searchQueries)
	}
}

func TestMatchTitleYearConfidence(t *testing.T) {
	tm := &fakeTMDb{movies: map[string][]tmdb.MovieResult{
		"Heat":       {mr(1, "Heat Wave", "2001-01-01"), mr(949, "Heat", "1995-12-15"), mr(2, "Heat", "1986-01-01"), mr(3, "Heat", "2013-01-01")},
		"Alien":      {mr(10, "Alien", "1979-05-25")},
		"Odd Movie":  {mr(20, "Odd Movie", "2002-01-01")},
		"Same Title": {mr(30, "Same Title", "2000-01-01"), mr(31, "Same Title", "2010-01-01")},
		"Nothing":    {},
		"Many":       {mr(41, "A", "2000-01-01"), mr(42, "B", "2000-01-01"), mr(43, "C", "2000-01-01"), mr(44, "D", "2000-01-01"), mr(45, "E", "2000-01-01"), mr(46, "F", "2000-01-01"), mr(47, "G", "2000-01-01")},
	}}
	s, _ := scanned(t, tm, []string{"Heat (1995)", "Alien (1980)", "Alien", "Odd Movie (2015)", "Same Title", "Nothing (2020)", "Many (1999)"}, nil)
	got := matchAll(t, s)

	if h := got["Heat (1995)"]; h.Confidence != ConfidenceHigh || h.MatchSource != SourceTitleYear || h.Match.TmdbID != 949 || len(h.Alternatives) != 3 {
		t.Errorf("Heat (1995) = %#v", h)
	}
	if a := got["Alien (1980)"]; a.Confidence != ConfidenceMedium || a.Match.TmdbID != 10 {
		t.Errorf("year off by one = %#v", a)
	}
	if a := got["Alien"]; a.Confidence != ConfidenceMedium || a.Match.TmdbID != 10 {
		t.Errorf("year missing = %#v", a)
	}
	if o := got["Odd Movie (2015)"]; o.Confidence != ConfidenceLow || o.Match.TmdbID != 20 {
		t.Errorf("year far off = %#v", o)
	}
	if st := got["Same Title"]; st.Confidence != ConfidenceLow || st.Match == nil || len(st.Alternatives) != 1 {
		t.Errorf("ambiguous title = %#v", st)
	}
	if n := got["Nothing (2020)"]; n.Confidence != ConfidenceNone || n.Match != nil || n.State != StateMatched || n.Alternatives == nil {
		t.Errorf("no results = %#v", n)
	}
	if m := got["Many (1999)"]; m.Confidence != ConfidenceLow || m.Match.TmdbID != 41 || len(m.Alternatives) != maxAlternatives {
		t.Errorf("many = %#v", m)
	}
}

func TestMatchShowSearch(t *testing.T) {
	tm := &fakeTMDb{shows: map[string][]tmdb.TVShowResult{
		"The Office": {tr(2316, "The Office", "2005-03-24"), tr(2996, "The Office", "2001-07-09")},
	}}
	s, _ := scanned(t, tm, nil, []string{"The Office (2005)"})
	got := matchAll(t, s)
	if o := got["The Office (2005)"]; o.Confidence != ConfidenceHigh || o.Match.TmdbID != 2316 || len(o.Alternatives) != 1 || o.Alternatives[0].TmdbID != 2996 {
		t.Fatalf("office = %#v", o)
	}
}

func TestMatchUnknownTagFallsThroughToSearch(t *testing.T) {
	tm := &fakeTMDb{movies: map[string][]tmdb.MovieResult{"Heat": {mr(949, "Heat", "1995-12-15")}}}
	s, _ := scanned(t, tm, []string{"Heat (1995) {tmdb-999999} {imdb-tt0000001}"}, nil)
	for _, it := range matchAll(t, s) {
		if it.Match == nil || it.Match.TmdbID != 949 || it.MatchSource != SourceTitleYear || it.Confidence != ConfidenceHigh {
			t.Fatalf("item = %#v", it)
		}
	}
}

func TestMatchOutageLeavesItemUnmatchedAndRetries(t *testing.T) {
	tm := &fakeTMDb{down: true, movies: map[string][]tmdb.MovieResult{"Heat": {mr(949, "Heat", "1995-12-15")}}}
	s, _ := scanned(t, tm, []string{"Heat (1995)"}, nil)
	progress, err := s.MatchNext(context.Background(), 10)
	if !errors.Is(err, ErrTMDbUnavailable) || progress.Matched != 0 || progress.Remaining != 1 {
		t.Fatalf("progress=%+v err=%v", progress, err)
	}
	o, _ := s.Overview()
	if o.Summary[StateUnmatched] != 1 {
		t.Fatalf("summary = %#v", o.Summary)
	}
	tm.down = false
	if progress, err = s.MatchNext(context.Background(), 10); err != nil || progress.Matched != 1 || progress.Remaining != 0 {
		t.Fatalf("after recovery progress=%+v err=%v", progress, err)
	}
}

func TestMatchNextRespectsLimitAndCancellation(t *testing.T) {
	tm := &fakeTMDb{}
	s, _ := scanned(t, tm, []string{"A (2000)", "B (2000)", "C (2000)"}, nil)
	progress, err := s.MatchNext(context.Background(), 2)
	if err != nil || progress.Matched != 2 || progress.Remaining != 1 {
		t.Fatalf("progress=%+v err=%v", progress, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.MatchNext(ctx, 2); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	s.deps.TMDb = nil
	if _, err := s.MatchNext(context.Background(), 2); !errors.Is(err, ErrTMDbUnavailable) {
		t.Fatalf("no tmdb err = %v", err)
	}
}

func TestUpdateItemManualMatchSkipRestore(t *testing.T) {
	tm := &fakeTMDb{movieDetails: map[int]*tmdb.MovieDetails{949: {ID: 949, Title: "Heat", ReleaseDate: "1995-12-15"}}}
	s, items := scanned(t, tm, []string{"Mystery"}, nil)
	id := items["Mystery"].ID
	ctx := context.Background()
	ptr := func(b bool) *bool { return &b }
	num := func(n int) *int { return &n }

	it, err := s.UpdateItem(ctx, id, ItemUpdate{TmdbID: num(949)})
	if err != nil || it.State != StateMatched || it.MatchSource != SourceManual || it.Confidence != ConfidenceHigh || it.Match.Title != "Heat" || it.Match.Year != 1995 {
		t.Fatalf("manual = %#v err=%v", it, err)
	}
	if it, err = s.UpdateItem(ctx, id, ItemUpdate{Skip: ptr(true)}); err != nil || it.State != StateSkipped || it.Match == nil {
		t.Fatalf("skip = %#v err=%v", it, err)
	}
	if it, err = s.UpdateItem(ctx, id, ItemUpdate{Skip: ptr(false)}); err != nil || it.State != StateMatched {
		t.Fatalf("restore matched = %#v err=%v", it, err)
	}

	s2, items2 := scanned(t, tm, []string{"Never Matched"}, nil)
	id2 := items2["Never Matched"].ID
	if _, err = s2.UpdateItem(ctx, id2, ItemUpdate{Skip: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if it, err = s2.UpdateItem(ctx, id2, ItemUpdate{Skip: ptr(false)}); err != nil || it.State != StateUnmatched {
		t.Fatalf("restore unmatched = %#v err=%v", it, err)
	}

	for name, u := range map[string]ItemUpdate{"empty": {}, "bad id": {TmdbID: num(0)}, "unknown id": {TmdbID: num(5)}} {
		if _, err := s.UpdateItem(ctx, id, u); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: err = %v, want ErrInvalidRequest", name, err)
		}
	}
	if _, err := s.UpdateItem(ctx, 9999, ItemUpdate{Skip: ptr(true)}); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing err = %v", err)
	}
	tm.down = true
	if _, err := s.UpdateItem(ctx, id, ItemUpdate{TmdbID: num(949)}); !errors.Is(err, ErrTMDbUnavailable) {
		t.Errorf("outage err = %v", err)
	}
}

func TestUpdateItemRefusesBusyAndImportedItems(t *testing.T) {
	s, items := scanned(t, &fakeTMDb{}, []string{"Busy (2000)", "Done (2000)"}, nil)
	ctx := context.Background()
	for name, state := range map[string]State{"Busy (2000)": StateQueued, "Done (2000)": StateImported} {
		item, err := s.repo.Get(items[name].ID)
		if err != nil {
			t.Fatal(err)
		}
		item.State = state
		if err := s.repo.Upsert(item); err != nil {
			t.Fatal(err)
		}
		skip := true
		if _, err := s.UpdateItem(ctx, item.ID, ItemUpdate{Skip: &skip}); !errors.Is(err, ErrItemBusy) {
			t.Errorf("%s: err = %v, want ErrItemBusy", name, err)
		}
	}
}

func TestParseNameForms(t *testing.T) {
	cases := map[string]parsedName{
		"Heat (1995) {tmdb-949}":             {title: "Heat", year: 1995, tmdbID: 949},
		"Show [tvdbid-81189] [imdbid-tt123]": {title: "Show", tvdbID: 81189, imdbID: "tt123"},
		"Heat.1995.1080p.BluRay.x264-GRP":    {title: "Heat", year: 1995},
		"Some_Movie (2010)":                  {title: "Some_Movie", year: 2010},
	}
	for in, want := range cases {
		if got := parseName(in); got != want {
			t.Errorf("parseName(%q) = %+v, want %+v", in, got, want)
		}
	}
}
