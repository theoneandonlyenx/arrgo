package indexer

import (
	"slices"
	"strconv"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

var countrySuffixes = []string{"us", "uk", "au", "ca", "nz", "ie", "in", "de", "fr", "jp", "kr"}

// MatchTarget returns the identity and episode rejection reasons of a
// candidate against a target; it is empty when the candidate is that target.
func MatchTarget(candidate NormalizedCandidate, target Target) []string {
	parsed := candidate.Parsed
	if parsed == nil {
		parsed = &parser.ParsedRelease{}
	}
	reasons := []string{}
	if !indexerIDMatches(candidate.Provenance, target) {
		if reason := identityReason(parsed, target); reason != "" {
			reasons = append(reasons, reason)
		}
	}
	switch target.Kind {
	case TargetMovie:
		if parsed.Season > 0 || parsed.Episode > 0 || len(parsed.EpisodeSet) > 0 || parsed.AirDate != "" || parsed.CompleteSeries ||
			parsed.AbsoluteEpisode > 0 && (target.Year == 0 || !slices.Contains(parsed.Years, target.Year)) {
			reasons = append(reasons, "media_kind_mismatch")
		}
	case TargetEpisode:
		if reason := episodeReason(parsed, target); reason != "" {
			reasons = append(reasons, reason)
		}
	}
	return reasons
}

func indexerIDMatches(provenance []Torrent, target Target) bool {
	for _, torrent := range provenance {
		if target.ImdbID != "" && strings.EqualFold(torrent.ImdbID, target.ImdbID) ||
			target.TmdbID > 0 && torrent.TmdbID == target.TmdbID ||
			target.TvdbID > 0 && torrent.TvdbID == target.TvdbID {
			return true
		}
	}
	return false
}

func identityReason(parsed *parser.ParsedRelease, target Target) string {
	strict := targetTitleKeys(target, parser.CleanTitleStrict)
	if len(strict) == 0 {
		return ""
	}
	loose := targetTitleKeys(target, parser.CleanTitle)
	readings := slices.Clone(parsed.TitleCandidates)
	if len(readings) == 0 && parsed.Title != "" {
		readings = []parser.TitleYear{{Title: parsed.Title, Year: parsed.Year}}
	}
	for _, alt := range parsed.AltTitles {
		readings = append(readings, parser.TitleYear{Title: alt, Year: parsed.Year})
	}
	reason := "identity_mismatch"
	for _, reading := range readings {
		if !slices.Contains(strict, parser.CleanTitleStrict(reading.Title)) && (reading.Year == 0 && target.Kind != TargetEpisode || !slices.Contains(loose, parser.CleanTitle(reading.Title))) {
			continue
		}
		if reading.Year == 0 || target.Year == 0 || abs(reading.Year-target.Year) <= 1 {
			return ""
		}
		reason = "year_mismatch"
	}
	return reason
}

func targetTitleKeys(target Target, clean func(string) string) []string {
	keys := []string{}
	for _, title := range target.Titles {
		key := clean(title)
		if key == "" {
			continue
		}
		keys = append(keys, key)
		if target.Kind != TargetEpisode {
			continue
		}
		for _, suffix := range countrySuffixes {
			country := strings.ToUpper(suffix)
			if suffix == "uk" {
				country = "GB"
			}
			if len(target.OriginCountries) == 0 || slices.Contains(target.OriginCountries, country) {
				keys = append(keys, key+suffix)
			}
		}
		if target.Year > 0 {
			keys = append(keys, key+strconv.Itoa(target.Year))
		}
	}
	return keys
}

func episodeReason(parsed *parser.ParsedRelease, target Target) string {
	matched := false
	switch {
	case parsed.CompleteSeries || parsed.SeasonEnd > parsed.Season:
		return "multi_season_pack"
	case parsed.AbsoluteEpisodeEnd > 0 && parsed.Season == 0:
		matched = target.AbsoluteEpisode >= parsed.AbsoluteEpisode && target.AbsoluteEpisode <= parsed.AbsoluteEpisodeEnd
	case parsed.MediaKind == parser.MediaKindSeasonPack:
		if len(target.SceneEpisodeOffsets) == 0 {
			matched = parsed.Season == target.Season
		} else {
			matched = seasonPackCoversEpisode(parsed.Season, target.Season, target.Episode, target.SceneEpisodeOffsets)
		}
	case len(parsed.EpisodeSet) > 0:
		for _, ref := range parsed.EpisodeSet {
			if sceneRefMatches(ref, target.Season, target.Episode, target.SceneEpisodeOffsets) || yearSeasonMatches(ref, target) {
				matched = true
				break
			}
		}
	case parsed.Episode > 0:
		ref := parser.EpisodeRef{Season: parsed.Season, Episode: parsed.Episode}
		matched = sceneRefMatches(ref, target.Season, target.Episode, target.SceneEpisodeOffsets) || yearSeasonMatches(ref, target)
	case parsed.AirDate != "":
		matched = target.AirDate != "" && parsed.AirDate == target.AirDate
	case parsed.AbsoluteEpisode > 0:
		matched = parsed.AbsoluteEpisode == target.AbsoluteEpisode ||
			target.AbsoluteEpisode == 0 && target.Season == 1 && parsed.AbsoluteEpisode == target.Episode
	case parsed.Season == 0:
		return "media_kind_mismatch"
	}
	if matched {
		return ""
	}
	return "episode_mismatch"
}

// seasonPackCoversEpisode bounds a scene season pack to the show episodes that
// scene season spans. The pack's own file list is unknown before download, so
// the range runs from where its scene season starts up to where the next one
// does. Without the upper bound a season 1 pack claims every later episode and
// is re-selected for episodes it cannot contain.
func seasonPackCoversEpisode(packSeason, season, episode int, sceneOffsets map[int]int) bool {
	packOffset, mapped := sceneOffsets[packSeason]
	if !mapped {
		if packSeason != season {
			return false
		}
		packOffset = 0
	}
	if episode <= packOffset {
		return false
	}
	next := 0
	for _, offset := range sceneOffsets {
		if offset > packOffset && (next == 0 || offset < next) {
			next = offset
		}
	}
	return next == 0 || episode <= next
}

func sceneRefMatches(ref parser.EpisodeRef, season, episode int, sceneOffsets map[int]int) bool {
	if ref.Season == season && ref.Episode == episode {
		return true
	}
	offset, ok := sceneOffsets[ref.Season]
	return ok && ref.Episode+offset == episode
}

// yearSeasonMatches accepts releases that use the air year as the season. A
// number within that year's episode count is the episode's place in the year
// (S2026E48); a larger one is its running number (S2026E829 for TMDb 1x829).
func yearSeasonMatches(ref parser.EpisodeRef, target Target) bool {
	if ref.Season < 1900 || !strings.HasPrefix(target.AirDate, strconv.Itoa(ref.Season)+"-") {
		return false
	}
	if ref.Episode <= target.YearEpisodeCount {
		return ref.Episode == target.YearEpisode
	}
	return ref.Episode == target.Episode || target.AbsoluteEpisode > 0 && ref.Episode == target.AbsoluteEpisode
}
