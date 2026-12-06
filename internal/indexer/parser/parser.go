// Package parser extracts metadata from torrent release names.
package parser

import (
	"strings"
	"unicode"
)

// MediaKind classifies the release without making quality or selection decisions.
type MediaKind string

const (
	MediaKindMovie      MediaKind = "movie"
	MediaKindEpisode    MediaKind = "episode"
	MediaKindSeasonPack MediaKind = "season_pack"
	MediaKindUnknown    MediaKind = "unknown"
)

type EpisodeRef struct {
	Season  int
	Episode int
}

// Evidence records where in the raw title a parsing signal was found.
type Evidence struct {
	Kind  string
	Value string
	Start int
	End   int
}

type ParsedRelease struct {
	Title              string       // Clean title
	Year               int          // Release year (0 if not found)
	Resolution         string       // 480p, 720p, 1080p, 2160p/4K
	Source             string       // Remux, BluRay, WEB-DL, WEBRip, HDTV, DVD, HDRip or a pre-retail source
	Codec              string       // x264, x265/HEVC, AV1, XviD
	Audio              string       // DTS, AAC, AC3, FLAC, TrueHD, Atmos
	Group              string       // Release group
	Season             int          // TV season (0 if not a TV show or not found)
	Episode            int          // TV episode (0 if not a TV show or not found)
	EpisodeEnd         int          // Final episode for a multi-episode release (0 if not a range)
	AbsoluteEpisode    int          // anime absolute episode number (0 if none)
	AirDate            string       // daily-show release date "2004-01-15" ("" if none)
	IsSpecial          bool         // S00 special
	MediaKind          MediaKind    // movie, episode, season_pack, or unknown
	IsProper           bool         // PROPER release
	IsRepack           bool         // REPACK release
	Is3D               bool         // 3D release
	IsHDR              bool         // HDR content
	IsDV               bool         // Dolby Vision
	Language           string       // Primary language if detected
	Languages          []string     // All detected languages (for DUAL/MULTI)
	IsDubbed           bool         // Explicit dub indicator found (e.g., "DUBBED", "German.DUBBED")
	IsMultiLang        bool         // DUAL/MULTI indicator found
	HasSubsOnly        bool         // SUBBED/VOSTFR (foreign audio with subtitles)
	Edition            string       // Extended, Director's Cut, etc.
	RawTitle           string       // Original unparsed title
	Warnings           []string     // Missing or ambiguous parsing evidence
	Confidence         float64      // 0..1 confidence in the episode mapping
	Evidence           []Evidence   // structured parsing signals
	EpisodeSet         []EpisodeRef // fully expanded episode list (multi-ep forms)
	Years              []int        // every year token outside resolutions and air dates
	TitleCandidates    []TitleYear  // plausible (title, year) readings, preferred first
	AltTitles          []string     // titles after AKA or " / " in the title region
	SeasonEnd          int          // final season of a multi-season pack (0 if none)
	CompleteSeries     bool         // complete-series pack with no single season
	AbsoluteEpisodeEnd int          // final absolute episode of an anime batch (0 if none)
	Revision           int          // 1, 2 for PROPER/REPACK/RERIP/v2, 3 for REAL PROPER/v3
	Is10Bit            bool         // 10-bit video
	PreRetail          bool         // CAM, TS, TC, screener, R5 or workprint source
	IsRawDisc          bool         // BDMV, ISO or VIDEO_TS disc image
	IsSample           bool         // sample clip
	IsTrailer          bool         // trailer or teaser
	HardcodedSubs      bool         // hardcoded subtitles
	IsUpscaled         bool         // AI upscale or frame interpolation
	SubtitleLanguages  []string     // languages named after a subtitle marker
}

// TitleYear is one (title, year) reading of a release name.
type TitleYear struct {
	Title string
	Year  int
}

func Parse(title string) *ParsedRelease {
	segments := splitPath(title)
	last := segments[len(segments)-1]
	result := &ParsedRelease{RawTitle: last, MediaKind: MediaKindUnknown}
	quality := result.analyze(last)
	media := quality
	for _, dir := range segments[:len(segments)-1] {
		media += " | " + (&ParsedRelease{}).analyze(dir)
	}
	readMedia(result, media)
	readFlags(result, quality)
	readLanguages(result, quality)
	result.computeConfidence()
	if result.Title == "" {
		result.Warnings = append(result.Warnings, "missing_title")
	}
	if result.MediaKind == MediaKindUnknown {
		result.Warnings = append(result.Warnings, "unknown_media_kind")
	}
	if result.Resolution == "" && result.Source == "" && result.Codec == "" {
		result.Warnings = append(result.Warnings, "unknown_quality")
	}
	return result
}

// analyze reads group, numbering and title readings from one path segment and
// returns its quality region.
func (p *ParsedRelease) analyze(raw string) string {
	group, body := splitGroup(preClean(raw))
	p.Group = group
	dates := airDates(body)
	years := yearTokens(body, dates)
	for _, y := range years {
		p.Years = append(p.Years, y.year)
	}
	if len(years) > 1 {
		p.Warnings = append(p.Warnings, "ambiguous_year")
	}
	qualityStart := qualityStart(body)
	boundary := qualityStart
	marker := p.readNumbering(body, qualityStart, years, dates)
	if marker != nil {
		boundary = min(boundary, marker[0])
	}
	preferred := preferredYear(years, boundary, marker)
	regionStart := boundary
	if preferred != nil {
		regionStart = min(regionStart, preferred.start)
	}
	if p.MediaKind == MediaKindUnknown && len(years) == 0 {
		if start := p.readTrailingAbsolute(body, qualityStart); start >= 0 {
			regionStart = start
		}
	}
	p.TitleCandidates, p.AltTitles = titleCandidates(body, years, preferred, boundary, regionStart)
	if len(p.TitleCandidates) > 0 {
		p.Title = p.TitleCandidates[0].Title
		p.Year = p.TitleCandidates[0].Year
	}
	if p.MediaKind == MediaKindUnknown && p.Year != 0 {
		p.MediaKind = MediaKindMovie
	}
	quality := body[regionStart:]
	tags := bracketTagRe.FindAllString(body[:regionStart], -1)
	if marker != nil {
		titleEnd := unambiguousQualityStart(body, marker[1])
		if episodeTitle := body[marker[1]:titleEnd]; titleEnd < len(body) && !onlyQualityWords(episodeTitle) {
			quality = body[regionStart:marker[1]] + " | " + body[titleEnd:]
			tags = append(tags, bracketTagRe.FindAllString(episodeTitle, -1)...)
		}
	}
	return quality + " | " + strings.Join(tags, " ")
}

func (p *ParsedRelease) addEvidence(kind, value string) {
	start := strings.Index(p.RawTitle, value)
	if start < 0 {
		start = 0
	}
	p.Evidence = append(p.Evidence, Evidence{Kind: kind, Value: value, Start: start, End: start + len(value)})
}

// expandEpisodeSet fills EpisodeSet from Season..EpisodeEnd (inclusive).
func (p *ParsedRelease) expandEpisodeSet() {
	start, end := p.Episode, p.Episode
	if p.EpisodeEnd > 0 && p.EpisodeEnd >= p.Episode {
		end = p.EpisodeEnd
	}
	p.EpisodeSet = nil
	for e := start; e <= end; e++ {
		p.EpisodeSet = append(p.EpisodeSet, EpisodeRef{Season: p.Season, Episode: e})
	}
}

func (p *ParsedRelease) computeConfidence() {
	c := 0.7 // base: a TV media kind was identified
	if p.Season > 0 && p.Episode > 0 {
		c = 0.9
	}
	if p.AirDate != "" {
		c = 0.95
	}
	if p.Year == 0 && p.Episode > 0 {
		c -= 0.1 // TV without a year is common but slightly weaker
	}
	if p.IsSpecial {
		c -= 0.1
	}
	for _, w := range p.Warnings {
		if w == "ambiguous_episode_range" || w == "ambiguous_episode" || w == "ambiguous_year" {
			c -= 0.3
		}
	}
	if c < 0 {
		c = 0
	}
	p.Confidence = c
}

func normalizePunctuation(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsSpace(r) {
			return r
		}
		return ' '
	}, value)
}
