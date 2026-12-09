// Package naming renders library folder and file names from Radarr/Sonarr
// style token formats such as "{Movie Title} ({Release Year})".
package naming

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// SettingsKey is the settings row holding the JSON-encoded Config.
const SettingsKey = "media_naming"

const (
	SeriesStandard = "standard"
	SeriesDaily    = "daily"
	SeriesAnime    = "anime"
)

type Config struct {
	MovieFolder     string `json:"movieFolder"`
	MovieFile       string `json:"movieFile"`
	SeriesFolder    string `json:"seriesFolder"`
	SeasonFolder    string `json:"seasonFolder"`
	StandardEpisode string `json:"standardEpisode"`
	DailyEpisode    string `json:"dailyEpisode"`
	AnimeEpisode    string `json:"animeEpisode"`
}

// Default reproduces the layout ArrGo used before naming was configurable, so
// existing libraries keep their paths byte for byte.
func Default() Config {
	return Config{
		MovieFolder:     "{Movie Title} ({Release Year})",
		MovieFile:       "{Movie Title} ({Release Year})",
		SeriesFolder:    "{Series Title}",
		SeasonFolder:    "Season {season:0}",
		StandardEpisode: "{Series Title} - S{season:00}E{episode:00}",
		DailyEpisode:    "{Series Title} - {Air-Date}",
		AnimeEpisode:    "{Series Title} - S{season:00}E{episode:00}",
	}
}

type Preset struct {
	Name   string `json:"name"`
	Config Config `json:"config"`
}

// Presets follow the TRaSH Guides Radarr/Sonarr recommendations, minus the
// tokens ArrGo cannot fill (custom formats, audio and HDR media info).
func Presets() []Preset {
	const release = "{[Quality Full]}{[MediaInfo VideoCodec]}{-Release Group}"
	trash := func(movieID, seriesID string) Config {
		return Config{
			MovieFolder:     "{Movie CleanTitle} ({Release Year}) " + movieID,
			MovieFile:       "{Movie CleanTitle} {(Release Year)} " + movieID + " - {Edition Tags }" + release,
			SeriesFolder:    "{Series TitleYear} " + seriesID,
			SeasonFolder:    "Season {season:00}",
			StandardEpisode: "{Series TitleYear} - S{season:00}E{episode:00} - {Episode CleanTitle} " + release,
			DailyEpisode:    "{Series TitleYear} - {Air-Date} - {Episode CleanTitle} " + release,
			AnimeEpisode:    "{Series TitleYear} - S{season:00}E{episode:00} - {absolute:000} - {Episode CleanTitle} " + release,
		}
	}
	return []Preset{
		{Name: "ArrGo default", Config: Default()},
		{Name: "TRaSH (Plex)", Config: trash("{tmdb-{TmdbId}}", "{tvdb-{TvdbId}}")},
		{Name: "TRaSH (Jellyfin/Emby)", Config: trash("[tmdbid-{TmdbId}]", "[tvdbid-{TvdbId}]")},
	}
}

var releaseTokens = []string{"{Quality Full}", "{Quality Title}", "{MediaInfo VideoCodec}", "{MediaInfo Simple}", "{Release Group}", "{Edition Tags}"}

// MovieTokens and SeriesTokens list the tokens each kind of format accepts.
var (
	MovieTokens = append([]string{"{Movie Title}", "{Movie CleanTitle}", "{Movie TitleThe}", "{Release Year}",
		"{TmdbId}", "{ImdbId}", "{tmdb-{TmdbId}}", "{imdb-{ImdbId}}"}, releaseTokens...)
	SeriesTokens = append([]string{"{Series Title}", "{Series CleanTitle}", "{Series TitleYear}", "{Series TitleThe}",
		"{TmdbId}", "{TvdbId}", "{ImdbId}", "{tmdb-{TmdbId}}", "{tvdb-{TvdbId}}", "{imdb-{ImdbId}}",
		"{season:0}", "{season:00}", "{episode:0}", "{episode:00}", "{absolute:000}",
		"{Episode Title}", "{Episode CleanTitle}", "{Air-Date}", "{Air Date}"}, releaseTokens...)
)

var paddedToken = regexp.MustCompile(`^(season|episode|absolute):0+$`)

func tokenSet(tokens []string) map[string]bool {
	set := make(map[string]bool, len(tokens))
	for _, t := range tokens {
		set[strings.ToLower(t[1:len(t)-1])] = true
	}
	return set
}

var movieTokenSet, seriesTokenSet = tokenSet(MovieTokens), tokenSet(SeriesTokens)

// FieldErrors maps a Config JSON field name to what is wrong with it.
type FieldErrors map[string]string

func (e FieldErrors) Error() string {
	fields := make([]string, 0, len(e))
	for field, msg := range e {
		fields = append(fields, field+": "+msg)
	}
	sort.Strings(fields)
	return "invalid naming config: " + strings.Join(fields, "; ")
}

// Validate returns nil when every format parses, uses only known tokens,
// stays a single path segment, and names files uniquely: a movie path needs a
// title and a year or id, an episode file its season and episode (an air date
// for daily shows, or an absolute number for anime).
func (c Config) Validate() FieldErrors {
	errs, used := c.validateSyntax()
	has := func(field string, names ...string) bool {
		for _, n := range names {
			if used[field][n] {
				return true
			}
		}
		return false
	}
	movie := func(names ...string) bool { return has("movieFolder", names...) || has("movieFile", names...) }
	if errs["movieFolder"] == "" && errs["movieFile"] == "" &&
		(!movie("movie title", "movie cleantitle", "movie titlethe") || !movie("release year", "tmdbid", "imdbid", "tmdb-{tmdbid}", "imdb-{imdbid}")) {
		errs["movieFile"] = "the movie folder and file must include a title token and a year or id token, or different movies get the same name"
	}
	seasonEpisode := func(field string) bool { return has(field, "season") && has(field, "episode") }
	for _, f := range []struct {
		field string
		ok    bool
		msg   string
	}{
		{"standardEpisode", seasonEpisode("standardEpisode"), "must include season and episode tokens"},
		{"dailyEpisode", seasonEpisode("dailyEpisode") || has("dailyEpisode", "air-date", "air date"), "must include an air date token, or season and episode tokens"},
		{"animeEpisode", seasonEpisode("animeEpisode") || has("animeEpisode", "absolute"), "must include season and episode tokens, or an absolute episode token"},
	} {
		if errs[f.field] == "" && !f.ok {
			errs[f.field] = f.msg + ", or different episodes get the same name"
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return errs
}

// validateSyntax checks that each format parses, uses only known tokens and
// stays one path segment. It returns the token names each field uses, with
// padded numbers reduced to season, episode or absolute.
func (c Config) validateSyntax() (FieldErrors, map[string]map[string]bool) {
	errs := FieldErrors{}
	used := map[string]map[string]bool{}
	check := func(field, format string, tokens map[string]bool) {
		if strings.TrimSpace(format) == "" {
			errs[field] = "must not be empty"
			return
		}
		if strings.ContainsAny(format, "/\\\x00") {
			errs[field] = "must not contain / or \\"
			return
		}
		parts, err := parse(format)
		if err != nil {
			errs[field] = err.Error()
			return
		}
		used[field] = map[string]bool{}
		for _, p := range parts {
			if !p.token {
				continue
			}
			if !tokens[p.name] && !(tokens["season:0"] && paddedToken.MatchString(p.name)) {
				errs[field] = fmt.Sprintf("unknown token {%s}", p.raw)
				return
			}
			name, _, _ := strings.Cut(p.name, ":")
			used[field][name] = true
		}
	}
	check("movieFolder", c.MovieFolder, movieTokenSet)
	check("movieFile", c.MovieFile, movieTokenSet)
	check("seriesFolder", c.SeriesFolder, seriesTokenSet)
	check("seasonFolder", c.SeasonFolder, seriesTokenSet)
	check("standardEpisode", c.StandardEpisode, seriesTokenSet)
	check("dailyEpisode", c.DailyEpisode, seriesTokenSet)
	check("animeEpisode", c.AnimeEpisode, seriesTokenSet)
	return errs, used
}

// Load reads the stored config; missing or empty fields take Default values.
func Load(get func(string) (string, error)) (Config, error) {
	raw, err := get(SettingsKey)
	if err != nil {
		return Config{}, fmt.Errorf("read naming config: %w", err)
	}
	var c Config
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return Config{}, fmt.Errorf("decode naming config: %w", err)
		}
	}
	d := Default()
	for _, f := range []struct{ v, def *string }{
		{&c.MovieFolder, &d.MovieFolder}, {&c.MovieFile, &d.MovieFile}, {&c.SeriesFolder, &d.SeriesFolder},
		{&c.SeasonFolder, &d.SeasonFolder}, {&c.StandardEpisode, &d.StandardEpisode},
		{&c.DailyEpisode, &d.DailyEpisode}, {&c.AnimeEpisode, &d.AnimeEpisode},
	} {
		if strings.TrimSpace(*f.v) == "" {
			*f.v = *f.def
		}
	}
	// Only syntax is enforced here, so a stored config that lacks the
	// uniqueness tokens keeps the library importing; Save enforces them.
	if errs, _ := c.validateSyntax(); len(errs) > 0 {
		return Config{}, fmt.Errorf("stored naming config: %w", errs)
	}
	return c, nil
}

// Save validates c before storing it.
func Save(set func(string, string) error, c Config) error {
	if errs := c.Validate(); errs != nil {
		return errs
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return fmt.Errorf("encode naming config: %w", err)
	}
	if err := set(SettingsKey, string(raw)); err != nil {
		return fmt.Errorf("save naming config: %w", err)
	}
	return nil
}

// Release is what the grabbed release says about the file.
type Release struct {
	QualityFull  string
	QualityTitle string
	VideoCodec   string
	AudioCodec   string
	Group        string
	Edition      string
}

type Movie struct {
	Title   string
	Year    int
	TmdbID  int
	ImdbID  string
	Release Release
}

type Episode struct {
	SeriesTitle  string
	SeriesYear   int
	SeriesType   string // standard, daily or anime; empty means standard
	TmdbID       int
	TvdbID       int
	ImdbID       string
	Season       int
	Episodes     []int // more than one for a multi-episode file
	Absolute     []int
	EpisodeTitle string
	AirDate      string // YYYY-MM-DD
	Release      Release
}

// MoviePath returns "Folder/File.ext" relative to the movie root.
func (c Config) MoviePath(m Movie, ext string) string {
	title := sanitize(m.Title)
	v := map[string]string{
		"movie title":      safeName(title),
		"movie cleantitle": safeName(cleanTitle(title)),
		"movie titlethe":   safeName(titleThe(title)),
		"release year":     number(m.Year),
		"tmdbid":           number(m.TmdbID),
		"imdbid":           sanitize(m.ImdbID),
	}
	addIDs(v)
	m.Release.add(v)
	lookup := func(name string) string { return v[name] }
	return filepath.Join(segment(c.MovieFolder, lookup), segment(c.MovieFile, lookup)+strings.ToLower(ext))
}

// EpisodePath returns "Series/Season/File.ext" relative to the series root.
func (c Config) EpisodePath(e Episode, ext string) string {
	title := sanitize(e.SeriesTitle)
	titleYear := safeName(title)
	if year := fmt.Sprintf("(%d)", e.SeriesYear); e.SeriesYear > 0 && !strings.HasSuffix(titleYear, year) {
		titleYear += " " + year
	}
	v := map[string]string{
		"series title":       safeName(title),
		"series cleantitle":  safeName(cleanTitle(title)),
		"series titleyear":   titleYear,
		"series titlethe":    safeName(titleThe(title)),
		"tmdbid":             number(e.TmdbID),
		"tvdbid":             number(e.TvdbID),
		"imdbid":             sanitize(e.ImdbID),
		"episode title":      sanitize(e.EpisodeTitle),
		"episode cleantitle": sanitize(cleanTitle(e.EpisodeTitle)),
		"air-date":           sanitize(e.AirDate),
		"air date":           strings.ReplaceAll(sanitize(e.AirDate), "-", " "),
	}
	addIDs(v)
	e.Release.add(v)
	lookup := func(name string) string {
		if !paddedToken.MatchString(name) {
			return v[name]
		}
		kind, zeros, _ := strings.Cut(name, ":")
		width := len(zeros)
		switch kind {
		case "season":
			return fmt.Sprintf("%0*d", width, e.Season)
		case "episode":
			return joinNumbers(e.Episodes, width, "-E")
		}
		return joinNumbers(e.Absolute, width, "-")
	}
	format := c.StandardEpisode
	switch {
	case e.SeriesType == SeriesDaily && e.AirDate != "":
		format = c.DailyEpisode
	case e.SeriesType == SeriesAnime:
		format = c.AnimeEpisode
	}
	return filepath.Join(segment(c.SeriesFolder, lookup), segment(c.SeasonFolder, lookup), segment(format, lookup)+strings.ToLower(ext))
}

func (r Release) add(v map[string]string) {
	v["quality full"] = sanitize(r.QualityFull)
	v["quality title"] = sanitize(r.QualityTitle)
	v["mediainfo videocodec"] = sanitize(r.VideoCodec)
	v["mediainfo simple"] = sanitize(r.VideoCodec + " " + r.AudioCodec)
	v["release group"] = sanitize(r.Group)
	v["edition tags"] = sanitize(r.Edition)
}

// addIDs fills the Plex-style id tokens, which render with literal braces.
func addIDs(v map[string]string) {
	for _, kind := range []string{"tmdb", "tvdb", "imdb"} {
		if id := v[kind+"id"]; id != "" {
			v[kind+"-{"+kind+"id}"] = "{" + kind + "-" + id + "}"
		}
	}
}

// number renders an id or year, empty when unknown.
func number(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// joinNumbers renders multi-episode files scene style: 01-E02, 001-002.
func joinNumbers(ns []int, width int, sep string) string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = fmt.Sprintf("%0*d", width, n)
	}
	return strings.Join(out, sep)
}

type part struct {
	token          bool
	text           string // literal text, or the raw token body
	raw            string
	name           string // lower-cased token name
	prefix, suffix string
}

func parse(format string) ([]part, error) {
	var parts []part
	for len(format) > 0 {
		open := strings.IndexAny(format, "{}")
		if open < 0 {
			parts = append(parts, part{text: format})
			break
		}
		if format[open] == '}' {
			return nil, fmt.Errorf("unbalanced braces")
		}
		if open > 0 {
			parts = append(parts, part{text: format[:open]})
		}
		depth, end := 0, -1
		for i := open; i < len(format) && end < 0; i++ {
			switch format[i] {
			case '{':
				depth++
			case '}':
				if depth--; depth == 0 {
					end = i
				}
			}
		}
		if end < 0 {
			return nil, fmt.Errorf("unbalanced braces")
		}
		body := format[open+1 : end]
		name := strings.TrimLeftFunc(body, notAlnum)
		prefix := body[:len(body)-len(name)]
		name = strings.TrimRightFunc(name, func(r rune) bool { return notAlnum(r) && r != '}' })
		suffix := body[len(prefix)+len(name):]
		parts = append(parts, part{token: true, raw: body, name: strings.ToLower(name), prefix: prefix, suffix: suffix})
		format = format[end+1:]
	}
	return parts, nil
}

func notAlnum(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }

var (
	emptyBrackets = regexp.MustCompile(`\(\s*\)|\[\s*\]|\{\s*\}|\[[A-Za-z]+-\]|\{[A-Za-z]+-\}`)
	spaces        = regexp.MustCompile(`\s{2,}`)
	repeatedDash  = regexp.MustCompile(`-(\s+-)+`)
)

// segment renders one path segment. Cleanup runs on the format skeleton, with
// values swapped for NUL-delimited placeholders, so values (titles included)
// pass through untouched and existing names stay byte-identical.
func segment(format string, lookup func(string) string) string {
	parts, err := parse(format)
	if err != nil {
		parts = []part{{text: format}}
	}
	var skeleton strings.Builder
	var values []string
	for _, p := range parts {
		if !p.token {
			skeleton.WriteString(p.text)
			continue
		}
		if value := lookup(p.name); value != "" {
			fmt.Fprintf(&skeleton, "%s\x00%d\x00%s", p.prefix, len(values), p.suffix)
			values = append(values, value)
		}
	}
	s := skeleton.String()
	for prev := ""; prev != s; {
		prev = s
		s = emptyBrackets.ReplaceAllString(s, "")
		s = spaces.ReplaceAllString(s, " ")
		s = repeatedDash.ReplaceAllString(s, "-")
		s = strings.Trim(s, " -")
	}
	for i, value := range values {
		s = strings.Replace(s, "\x00"+strconv.Itoa(i)+"\x00", value, 1)
	}
	// A leading dot would hide the folder or file ("...And Justice for All").
	return safeName(strings.TrimLeft(s, ". "))
}

// sanitize keeps names a single path segment. It deliberately leaves ':' and
// other characters alone so pre-existing library paths do not change.
func sanitize(name string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == 0 {
			return '_'
		}
		return r
	}, name))
}

func safeName(name string) string {
	name = sanitize(name)
	if name == "" || name == "." || name == ".." {
		return "untitled"
	}
	return name
}

var cleanTitleDrop = strings.NewReplacer(":", "", "?", "", "!", "", ",", "", "\"", "", "*", "", "<", "", ">", "", "|", "",
	"'", "", "(", "", ")", "", "[", "", "]", "", "{", "", "}", "", "&", "and")

// cleanTitle approximates Radarr/Sonarr CleanTitle: punctuation that file
// systems or players dislike is dropped and '&' becomes "and".
func cleanTitle(title string) string {
	return strings.Join(strings.Fields(cleanTitleDrop.Replace(title)), " ")
}

func titleThe(title string) string {
	for _, article := range []string{"The ", "A ", "An "} {
		if len(title) > len(article) && strings.EqualFold(title[:len(article)], article) {
			return title[len(article):] + ", " + strings.TrimSpace(title[:len(article)])
		}
	}
	return title
}

// Examples renders c for fixed sample titles, keyed movie, episode,
// multiEpisode, daily and anime.
func (c Config) Examples() map[string]string {
	release := Release{QualityFull: "Bluray-1080p Proper", QualityTitle: "Bluray-1080p", VideoCodec: "x264", AudioCodec: "DTS", Group: "SPARKS"}
	episode := Episode{SeriesTitle: "The Office", SeriesYear: 2005, TmdbID: 2316, TvdbID: 73244, ImdbID: "tt0386676",
		Season: 2, Episodes: []int{3}, EpisodeTitle: "Office Olympics", AirDate: "2005-10-04", Release: release}
	multi := episode
	multi.Episodes, multi.EpisodeTitle = []int{3, 4}, "Office Olympics + The Fire"
	daily := Episode{SeriesTitle: "The Daily Show", SeriesYear: 1996, SeriesType: SeriesDaily, TmdbID: 2224, TvdbID: 71256,
		Season: 2024, Episodes: []int{30}, EpisodeTitle: "Guest Night", AirDate: "2024-03-05", Release: release}
	anime := Episode{SeriesTitle: "One Piece", SeriesYear: 1999, SeriesType: SeriesAnime, TmdbID: 37854, TvdbID: 81797,
		Season: 1, Episodes: []int{5}, Absolute: []int{5}, EpisodeTitle: "A Terrifying Mysterious Power!", Release: release}
	return map[string]string{
		"movie":        c.MoviePath(Movie{Title: "The Matrix", Year: 1999, TmdbID: 603, ImdbID: "tt0133093", Release: release}, ".mkv"),
		"episode":      c.EpisodePath(episode, ".mkv"),
		"multiEpisode": c.EpisodePath(multi, ".mkv"),
		"daily":        c.EpisodePath(daily, ".mkv"),
		"anime":        c.EpisodePath(anime, ".mkv"),
	}
}

// Store loads and saves the Config through a settings key/value pair.
type Store struct {
	Get func(string) (string, error)
	Set func(string, string) error
}

func (s Store) Load() (Config, error) { return Load(s.Get) }
func (s Store) Save(c Config) error   { return Save(s.Set, c) }
