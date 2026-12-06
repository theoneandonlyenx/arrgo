package parser

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// EpisodeDescriptor is the minimal per-episode metadata MapFiles needs to
// resolve a filename to concrete episodes. Implemented by the shows domain's
// Episode, kept here as an interface so the parser stays a leaf package.
type EpisodeDescriptor interface {
	SeasonNumber() int
	EpisodeNumber() int
	AbsoluteNumber() (int, bool)
	AirDate() string
	IsSpecial() bool
	// YearEpisode is the episode's number within its air year and that year's
	// episode count, for S2026E48-style names; zeros when unknown.
	YearEpisode() (index, yearCount int)
}

// FileMapping records which episodes a single torrent file claims.
type FileMapping struct {
	File       string
	Episodes   []EpisodeRef
	Season     int // populated for season-only pack claims; no episode claims are made
	SeasonPack bool
	Confidence float64
	Warnings   []string
}

// MapFiles resolves a torrent's file list against a show's episode metadata,
// returning per-file episode coverage. It never silently claims ambiguous
// coverage:
//
//   - Explicit SxxEyy, multi-episode/range, date, or uniquely resolved absolute
//     evidence may claim episodes.
//   - A season-only token classifies the torrent as a pack but maps no physical
//     file by itself: a single filename never expands to every episode.
//   - Samples, extras, archives, and unsupported media map to no episodes.
//   - Every claim resolves uniquely against the supplied metadata; unknown
//     references are removed from Episodes, not merely assigned lower confidence.
//   - Conflicting forms, unresolved aliases, and partial metadata matches
//     produce warnings and no availability claim.
//   - Output is deterministic: canonical episode sets sort by season and episode
//     and contain no duplicates.
func MapFiles(files []string, eps []EpisodeDescriptor) []FileMapping {
	byKey := make(map[epKey][]EpisodeDescriptor)
	var byAbs map[int][]EpisodeDescriptor
	var byDate map[string][]EpisodeDescriptor
	byYear := make(map[string][]EpisodeDescriptor)
	for _, e := range eps {
		if d := e.AirDate(); len(d) > 4 {
			byYear[d[:4]] = append(byYear[d[:4]], e)
		}
		byKey[key(e.SeasonNumber(), e.EpisodeNumber())] = append(byKey[key(e.SeasonNumber(), e.EpisodeNumber())], e)
		if n, ok := e.AbsoluteNumber(); ok {
			if byAbs == nil {
				byAbs = make(map[int][]EpisodeDescriptor)
			}
			byAbs[n] = append(byAbs[n], e)
		}
		if d := e.AirDate(); d != "" {
			if byDate == nil {
				byDate = make(map[string][]EpisodeDescriptor)
			}
			byDate[d] = append(byDate[d], e)
		}
	}

	out := make([]FileMapping, 0, len(files))
	for _, f := range files {
		fm := mapOne(f, byKey, byAbs, byDate, byYear)
		fm.Episodes = canonicalEpisodes(fm.Episodes)
		out = append(out, fm)
	}
	return out
}

type epKey struct{ s, e int }

func key(s, e int) epKey { return epKey{s, e} }

var airDateRe = regexp.MustCompile(`(19|20)\d{2}[._-]\d{1,2}[._-]\d{1,2}`)

func mapOne(file string, byKey map[epKey][]EpisodeDescriptor, byAbs map[int][]EpisodeDescriptor, byDate map[string][]EpisodeDescriptor, byYear map[string][]EpisodeDescriptor) FileMapping {
	fm := FileMapping{File: file, Confidence: 0.7}
	p := Parse(file)

	// Extras/samples are never counted as episodes, even when the filename
	// carries a valid episode marker.
	lower := strings.ToLower(file)
	switch {
	case strings.Contains(lower, "sample"):
		fm.Warnings = append(fm.Warnings, "sample_file")
		fm.Confidence = 0.1
		return fm
	case strings.Contains(lower, "extra") || strings.Contains(lower, "featurette") || strings.Contains(lower, "interview") || strings.Contains(lower, "deleted") || strings.Contains(lower, "behind.the.scenes"):
		fm.Warnings = append(fm.Warnings, "extra_file")
		fm.Confidence = 0.1
		return fm
	case strings.Contains(lower, ".rar") || strings.Contains(lower, ".zip") || strings.Contains(lower, ".7z"):
		fm.Warnings = append(fm.Warnings, "archive_file")
		fm.Confidence = 0.1
		return fm
	}

	// A season-only token is a pack claim for the season, never a per-episode
	// expansion. The physical file must be resolved file-by-file during
	// verification before any episode becomes available.
	if p.MediaKind == MediaKindSeasonPack || (p.Season > 0 && p.Episode <= 0 && p.AbsoluteEpisode <= 0 && p.AirDate == "") {
		fm.SeasonPack = true
		fm.Season = p.Season
		fm.Warnings = append(fm.Warnings, "season_pack_unverified")
		fm.Confidence = 0.3
		return fm
	}

	// Conflicting forms (e.g. episode number plus a date or absolute number that
	// disagrees) yield no claim: an ambiguous filename must never fabricate
	// availability. The parser may collapse one form, so the raw filename is
	// also checked for a full YYYY.MM.DD date token.
	forms := 0
	if p.Episode > 0 {
		forms++
	}
	if p.AirDate != "" || airDateRe.MatchString(lower) {
		forms++
	}
	if p.AbsoluteEpisode > 0 {
		forms++
	}
	if forms > 1 {
		fm.Warnings = append(fm.Warnings, "conflicting_episode_forms")
		fm.Confidence = 0.1
		return fm
	}

	if p.Episode > 0 {
		if len(p.EpisodeSet) == 0 {
			p.EpisodeSet = []EpisodeRef{{Season: p.Season, Episode: p.Episode}}
		}
		resolved := 0
		seen := make(map[epKey]bool)
		for _, ref := range p.EpisodeSet {
			if yearRef, ok := yearSeasonEpisode(ref, byYear); ok {
				ref = yearRef
			}
			if _, ok := byKey[key(ref.Season, ref.Episode)]; ok {
				if !seen[key(ref.Season, ref.Episode)] {
					seen[key(ref.Season, ref.Episode)] = true
					fm.Episodes = append(fm.Episodes, ref)
				}
				resolved++
			} else {
				fm.Warnings = append(fm.Warnings, "episode_not_in_metadata")
			}
		}
		if resolved == 0 {
			fm.Confidence = 0.3
		} else if resolved < len(p.EpisodeSet) {
			fm.Confidence = 0.6
		}
		return fm
	}

	if p.AirDate != "" {
		match, ok := byDate[p.AirDate]
		if !ok {
			fm.Warnings = append(fm.Warnings, "air_date_not_in_metadata")
			fm.Confidence = 0.3
			return fm
		}
		if len(match) > 1 {
			fm.Warnings = append(fm.Warnings, "ambiguous_air_date")
			fm.Confidence = 0.1
			return fm
		}
		fm.Episodes = []EpisodeRef{{Season: match[0].SeasonNumber(), Episode: match[0].EpisodeNumber()}}
		return fm
	}

	if p.AbsoluteEpisode > 0 {
		match, ok := byAbs[p.AbsoluteEpisode]
		if !ok {
			fm.Warnings = append(fm.Warnings, "absolute_episode_not_in_metadata")
			fm.Confidence = 0.3
			return fm
		}
		if len(match) > 1 {
			fm.Warnings = append(fm.Warnings, "ambiguous_absolute_episode")
			fm.Confidence = 0.1
			return fm
		}
		fm.Episodes = []EpisodeRef{{Season: match[0].SeasonNumber(), Episode: match[0].EpisodeNumber()}}
		return fm
	}

	fm.Warnings = append(fm.Warnings, "unmatched_file")
	fm.Confidence = 0.1
	return fm
}

// yearSeasonEpisode resolves names that use the air year as the season to the
// one episode of that year they mean. A number within the year's episode count
// is the episode's place in that year (S2026E48); a larger one is its running
// absolute or episode number (S2026E829).
func yearSeasonEpisode(ref EpisodeRef, byYear map[string][]EpisodeDescriptor) (EpisodeRef, bool) {
	if ref.Season < 1900 {
		return ref, false
	}
	var found []EpisodeDescriptor
	for _, e := range byYear[strconv.Itoa(ref.Season)] {
		index, count := e.YearEpisode()
		absolute, _ := e.AbsoluteNumber()
		if ref.Episode <= count && index == ref.Episode || ref.Episode > count && (absolute == ref.Episode || e.EpisodeNumber() == ref.Episode) {
			found = append(found, e)
		}
	}
	if len(found) != 1 {
		return ref, false
	}
	return EpisodeRef{Season: found[0].SeasonNumber(), Episode: found[0].EpisodeNumber()}, true
}

// canonicalEpisodes sorts and deduplicates an episode set deterministically by
// season and episode.
func canonicalEpisodes(eps []EpisodeRef) []EpisodeRef {
	if len(eps) < 2 {
		return eps
	}
	sort.Slice(eps, func(i, j int) bool {
		if eps[i].Season != eps[j].Season {
			return eps[i].Season < eps[j].Season
		}
		return eps[i].Episode < eps[j].Episode
	})
	out := eps[:1]
	for _, e := range eps[1:] {
		last := out[len(out)-1]
		if e.Season == last.Season && e.Episode == last.Episode {
			continue
		}
		out = append(out, e)
	}
	return out
}
