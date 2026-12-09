package naming

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

var sampleRelease = Release{QualityFull: "Bluray-1080p Proper", QualityTitle: "Bluray-1080p", VideoCodec: "x264", AudioCodec: "DTS", Group: "SPARKS", Edition: "Extended"}

func movieWith(format string, m Movie) string {
	c := Default()
	c.MovieFile = format
	return filepath.Base(c.MoviePath(m, ".MKV"))
}

func TestMovieTokens(t *testing.T) {
	matrix := Movie{Title: "The Matrix: Reloaded?", Year: 2003, TmdbID: 604, ImdbID: "tt0234215", Release: sampleRelease}
	bare := Movie{Title: "Bare"}
	cases := []struct {
		format string
		movie  Movie
		want   string
	}{
		{"{Movie Title} ({Release Year})", matrix, "The Matrix: Reloaded? (2003).mkv"},
		{"{movie title}", matrix, "The Matrix: Reloaded?.mkv"},
		{"{Movie CleanTitle}", Movie{Title: "Tom & Jerry's: (Movie)!"}, "Tom and Jerrys Movie.mkv"},
		{"{Movie TitleThe}", matrix, "Matrix: Reloaded?, The.mkv"},
		{"{Movie TitleThe}", Movie{Title: "An Education"}, "Education, An.mkv"},
		{"{Movie TitleThe}", Movie{Title: "Theory"}, "Theory.mkv"},
		{"{TmdbId} {ImdbId}", matrix, "604 tt0234215.mkv"},
		{"{Movie Title} {tmdb-{TmdbId}} {imdb-{ImdbId}}", matrix, "The Matrix: Reloaded? {tmdb-604} {imdb-tt0234215}.mkv"},
		{"{Movie Title} {tmdb-{TmdbId}}", bare, "Bare.mkv"},
		{"{Movie Title} [tmdbid-{TmdbId}]", matrix, "The Matrix: Reloaded? [tmdbid-604].mkv"},
		{"{Movie Title} [tmdbid-{TmdbId}]", bare, "Bare.mkv"},
		{"{Movie Title} {[Quality Full]}{[MediaInfo VideoCodec]}{-Release Group}", matrix, "The Matrix: Reloaded? [Bluray-1080p Proper][x264]-SPARKS.mkv"},
		{"{Movie Title} {[Quality Full]}{[MediaInfo VideoCodec]}{-Release Group}", bare, "Bare.mkv"},
		{"{Movie Title} {(Release Year)}", bare, "Bare.mkv"},
		{"{Movie Title}{ MediaInfo VideoCodec]}", matrix, "The Matrix: Reloaded? x264].mkv"},
		{"{Movie Title} - {Edition Tags} - {Quality Title}", bare, "Bare.mkv"},
		{"{Movie Title} - {Edition Tags} - {Quality Title}", matrix, "The Matrix: Reloaded? - Extended - Bluray-1080p.mkv"},
		{"{Movie Title} {MediaInfo Simple}", matrix, "The Matrix: Reloaded? x264 DTS.mkv"},
		{"{Movie Title}", Movie{Title: "AC/DC\\Live\x00"}, "AC_DC_Live_.mkv"},
		{"{Movie Title}", Movie{Title: "  .. "}, "untitled.mkv"},
		{"{Release Year}", Movie{}, "untitled.mkv"},
	}
	for _, tc := range cases {
		if got := movieWith(tc.format, tc.movie); got != tc.want {
			t.Errorf("%q with %q = %q, want %q", tc.format, tc.movie.Title, got, tc.want)
		}
	}
}

func TestEpisodeTokens(t *testing.T) {
	ep := Episode{SeriesTitle: "The Office", SeriesYear: 2005, TmdbID: 2316, TvdbID: 73244, Season: 2, Episodes: []int{3},
		Absolute: []int{9}, EpisodeTitle: "Office: Olympics", AirDate: "2005-10-04", Release: sampleRelease}
	multi := ep
	multi.Episodes, multi.Absolute = []int{3, 4, 5}, []int{9, 10}
	bare := Episode{SeriesTitle: "Bare", Season: 1, Episodes: []int{1}}
	cases := []struct {
		format string
		ep     Episode
		want   string
	}{
		{"{Series Title} - S{season:00}E{episode:00}", ep, "The Office - S02E03"},
		{"{Series Title} - S{season:00}E{episode:00}", multi, "The Office - S02E03-E04-E05"},
		{"{season:0}x{episode:0}", ep, "2x3"},
		{"{absolute:000}", multi, "009-010"},
		{"{Series TitleYear} - {Series CleanTitle} - {Series TitleThe}", ep, "The Office (2005) - The Office - Office, The"},
		{"{Series TitleYear}", Episode{SeriesTitle: "Doctor Who (2005)", SeriesYear: 2005}, "Doctor Who (2005)"},
		{"{Series TitleYear}", bare, "Bare"},
		{"{Episode Title} - {Episode CleanTitle}", ep, "Office: Olympics - Office Olympics"},
		{"{Air-Date} {Air Date}", ep, "2005-10-04 2005 10 04"},
		{"{Series Title} {tvdb-{TvdbId}} [tvdbid-{TvdbId}] {tmdb-{TmdbId}}", ep, "The Office {tvdb-73244} [tvdbid-73244] {tmdb-2316}"},
		{"{Series Title} {tvdb-{TvdbId}} [tvdbid-{TvdbId}]", bare, "Bare"},
		{"{Series Title} - S{season:00}E{episode:00} - {absolute:000} - {Episode CleanTitle} {[Quality Full]}", bare, "Bare - S01E01"},
		{"{Series Title} - S{season:00}E{episode:00} - {absolute:000} - {Episode CleanTitle}", Episode{SeriesTitle: "X", Season: 1, Episodes: []int{2}, EpisodeTitle: "Two"}, "X - S01E02 - Two"},
	}
	for _, tc := range cases {
		c := Default()
		c.StandardEpisode = tc.format
		if got := strings.TrimSuffix(filepath.Base(c.EpisodePath(tc.ep, ".mkv")), ".mkv"); got != tc.want {
			t.Errorf("%q = %q, want %q", tc.format, got, tc.want)
		}
	}
}

func TestEpisodeSeriesTypePicksFormat(t *testing.T) {
	c := Default()
	c.DailyEpisode = "daily {Air-Date}"
	c.AnimeEpisode = "anime {absolute:000}"
	ep := Episode{SeriesTitle: "Show", Season: 0, Episodes: []int{1}, Absolute: []int{7}, AirDate: "2024-01-02"}
	for seriesType, want := range map[string]string{
		"":             "Show/Season 0/Show - S00E01.mkv",
		SeriesStandard: "Show/Season 0/Show - S00E01.mkv",
		SeriesDaily:    "Show/Season 0/daily 2024-01-02.mkv",
		SeriesAnime:    "Show/Season 0/anime 007.mkv",
	} {
		ep.SeriesType = seriesType
		if got := c.EpisodePath(ep, ".MKV"); got != want {
			t.Errorf("%q: got %q, want %q", seriesType, got, want)
		}
	}
	ep.SeriesType, ep.AirDate = SeriesDaily, ""
	if got := c.EpisodePath(ep, ".mkv"); got != "Show/Season 0/Show - S00E01.mkv" {
		t.Errorf("daily without air date should fall back to the standard format, got %q", got)
	}
}

func TestDefaultLayout(t *testing.T) {
	c := Default()
	if got := c.MoviePath(Movie{Title: "Heat", Year: 1995}, ".MKV"); got != "Heat (1995)/Heat (1995).mkv" {
		t.Fatalf("movie: %q", got)
	}
	if got := c.MoviePath(Movie{Title: "Heat"}, ".mkv"); got != "Heat/Heat.mkv" {
		t.Fatalf("movie without year: %q", got)
	}
	if got := c.EpisodePath(Episode{SeriesTitle: "Show", Season: 1, Episodes: []int{1, 2}}, ".mkv"); got != "Show/Season 1/Show - S01E01-E02.mkv" {
		t.Fatalf("episode: %q", got)
	}
}

func TestLeadingDotsNeverHideAFolderOrFile(t *testing.T) {
	c := Default()
	if got := c.MoviePath(Movie{Title: "...And Justice for All", Year: 1979}, ".mkv"); got != "And Justice for All (1979)/And Justice for All (1979).mkv" {
		t.Fatalf("movie: %q", got)
	}
	if got := c.EpisodePath(Episode{SeriesTitle: ".hack//Sign", Season: 1, Episodes: []int{1}}, ".mkv"); got != "hack__Sign/Season 1/hack__Sign - S01E01.mkv" {
		t.Fatalf("episode: %q", got)
	}
	c.MovieFile = "{Movie Title} - {Release Year}"
	if got := c.MoviePath(Movie{Title: "Heat", Year: 1995}, ".mkv"); !strings.HasSuffix(got, "/Heat - 1995.mkv") {
		t.Fatalf("dots inside the name must stay: %q", got)
	}
}

func TestValidate(t *testing.T) {
	if errs := Default().Validate(); errs != nil {
		t.Fatalf("default invalid: %v", errs)
	}
	for _, p := range Presets() {
		if errs := p.Config.Validate(); errs != nil {
			t.Fatalf("preset %s invalid: %v", p.Name, errs)
		}
	}
	bad := Config{
		MovieFolder:     "",
		MovieFile:       "{Movie Title} {Series Title}",
		SeriesFolder:    "{Series Title",
		SeasonFolder:    "Season/{season:0}",
		StandardEpisode: "{Series Title}} x",
		DailyEpisode:    "{Bogus}",
		AnimeEpisode:    "{season:00x}",
	}
	errs := bad.Validate()
	for _, field := range []string{"movieFolder", "movieFile", "seriesFolder", "seasonFolder", "standardEpisode", "dailyEpisode", "animeEpisode"} {
		if errs[field] == "" {
			t.Errorf("expected error for %s, got %v", field, errs)
		}
	}
	ok := Default()
	ok.MovieFile = "{movie title} {[QUALITY FULL]} {tmdb-{TmdbId}}"
	ok.SeasonFolder = "S{season:000}"
	if errs := ok.Validate(); errs != nil {
		t.Fatalf("case-insensitive and padded tokens should validate: %v", errs)
	}
	movieOnly := Default()
	movieOnly.SeriesFolder = "{Movie Title}"
	if movieOnly.Validate()["seriesFolder"] == "" {
		t.Fatal("movie tokens must be rejected in series formats")
	}
}

func TestValidateRequiresIdentifyingTokens(t *testing.T) {
	cases := []struct {
		field  string
		change func(*Config)
		ok     bool
	}{
		{"movieFile", func(c *Config) { c.MovieFolder, c.MovieFile = "Movies", "{Movie Title}" }, false},
		{"movieFile", func(c *Config) { c.MovieFolder, c.MovieFile = "{Release Year}", "{Quality Full}" }, false},
		{"movieFile", func(c *Config) { c.MovieFolder, c.MovieFile = "{Movie Title}", "{Movie CleanTitle} {tmdb-{TmdbId}}" }, true},
		{"movieFile", func(c *Config) { c.MovieFolder, c.MovieFile = "{Movie TitleThe} ({Release Year})", "{Quality Full}" }, true},
		{"standardEpisode", func(c *Config) { c.StandardEpisode = "{Series Title} - {Episode Title}" }, false},
		{"standardEpisode", func(c *Config) { c.StandardEpisode = "{Series Title} - E{episode:00}" }, false},
		{"standardEpisode", func(c *Config) { c.StandardEpisode = "{Series Title} {season:0}x{episode:000}" }, true},
		{"dailyEpisode", func(c *Config) { c.DailyEpisode = "{Series Title} - {Episode Title}" }, false},
		{"dailyEpisode", func(c *Config) { c.DailyEpisode = "{Series Title} {Air Date}" }, true},
		{"animeEpisode", func(c *Config) { c.AnimeEpisode = "{Series Title} - {Episode Title}" }, false},
		{"animeEpisode", func(c *Config) { c.AnimeEpisode = "{Series Title} - {absolute:000}" }, true},
	}
	for _, tc := range cases {
		c := Default()
		tc.change(&c)
		errs := c.Validate()
		if tc.ok && errs != nil {
			t.Errorf("%+v: unexpected %v", c, errs)
		}
		if !tc.ok && errs[tc.field] == "" {
			t.Errorf("%+v: want an error for %s, got %v", c, tc.field, errs)
		}
	}
	c := Default()
	c.StandardEpisode = "{Series Title}"
	if err := Save(func(string, string) error { return nil }, c); err == nil {
		t.Fatal("a colliding episode format was saved")
	}
	raw := `{"standardEpisode":"{Series Title}"}`
	if _, err := Load(func(string) (string, error) { return raw, nil }); err != nil {
		t.Fatalf("a stored config without the identifying tokens must still load: %v", err)
	}
}

func TestLoadSave(t *testing.T) {
	store := map[string]string{}
	get := func(k string) (string, error) { return store[k], nil }
	set := func(k, v string) error { store[k] = v; return nil }

	c, err := Load(get)
	if err != nil || c != Default() {
		t.Fatalf("empty store: %+v %v", c, err)
	}
	custom := Presets()[1].Config
	if err := Save(set, custom); err != nil {
		t.Fatal(err)
	}
	if c, err = Load(get); err != nil || c != custom {
		t.Fatalf("round trip: %+v %v", c, err)
	}
	store[SettingsKey] = `{"movieFile":"{Movie CleanTitle}"}`
	c, err = Load(get)
	if err != nil || c.MovieFile != "{Movie CleanTitle}" || c.MovieFolder != Default().MovieFolder {
		t.Fatalf("partial config should fill defaults: %+v %v", c, err)
	}

	invalid := Default()
	invalid.MovieFile = "{Nope}"
	err = Save(set, invalid)
	var fieldErrs FieldErrors
	if !errors.As(err, &fieldErrs) || fieldErrs["movieFile"] == "" {
		t.Fatalf("save must validate: %v", err)
	}
	if store[SettingsKey] != `{"movieFile":"{Movie CleanTitle}"}` {
		t.Fatal("invalid config was stored")
	}

	store[SettingsKey] = "{not json"
	if _, err := Load(get); err == nil {
		t.Fatal("corrupt config must error")
	}
	if _, err := Load(func(string) (string, error) { return "", errors.New("db down") }); err == nil {
		t.Fatal("read failure must error")
	}
	if err := Save(func(string, string) error { return errors.New("db down") }, Default()); err == nil {
		t.Fatal("write failure must error")
	}
}

func TestPresetExamples(t *testing.T) {
	plex := Presets()[1].Config.Examples()
	want := map[string]string{
		"movie":        "The Matrix (1999) {tmdb-603}/The Matrix (1999) {tmdb-603} - [Bluray-1080p Proper][x264]-SPARKS.mkv",
		"episode":      "The Office (2005) {tvdb-73244}/Season 02/The Office (2005) - S02E03 - Office Olympics [Bluray-1080p Proper][x264]-SPARKS.mkv",
		"multiEpisode": "The Office (2005) {tvdb-73244}/Season 02/The Office (2005) - S02E03-E04 - Office Olympics + The Fire [Bluray-1080p Proper][x264]-SPARKS.mkv",
		"daily":        "The Daily Show (1996) {tvdb-71256}/Season 2024/The Daily Show (1996) - 2024-03-05 - Guest Night [Bluray-1080p Proper][x264]-SPARKS.mkv",
		"anime":        "One Piece (1999) {tvdb-81797}/Season 01/One Piece (1999) - S01E05 - 005 - A Terrifying Mysterious Power [Bluray-1080p Proper][x264]-SPARKS.mkv",
	}
	for k, w := range want {
		if plex[k] != w {
			t.Errorf("%s:\n got %q\nwant %q", k, plex[k], w)
		}
	}
	jelly := Presets()[2].Config.Examples()
	if !strings.HasPrefix(jelly["movie"], "The Matrix (1999) [tmdbid-603]/") || !strings.HasPrefix(jelly["episode"], "The Office (2005) [tvdbid-73244]/") {
		t.Errorf("jellyfin ids: %v", jelly)
	}
}
