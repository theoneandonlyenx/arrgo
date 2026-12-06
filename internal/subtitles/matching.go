package subtitles

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

// Matching works in two stages.
//
// Identity decides whether a subtitle belongs to this movie or episode at all.
// It is confirmed by the provider filing the subtitle under the media's TMDb
// id, or, when no id is shared, by the title and year (movies) or series title
// (episodes) agreeing. Only a confirmed identity may download automatically;
// an unconfirmed one needs an operator, and a contradicted one is rejected.
//
// Release similarity then ranks the confirmed subtitles: a subtitle cut for
// the same source, group, edition and encode as the media is the one most
// likely to be in sync. A provider-verified file hash is a perfect match.
const (
	MaxMatchScore = 100
	identityScore = 50
)

var releaseWeights = map[string]int{
	"release_group": 20,
	"source":        15,
	"edition":       6,
	"resolution":    4,
	"video_codec":   3,
	"audio_codec":   2,
}

var releaseOrder = []string{"source", "release_group", "edition", "resolution", "video_codec", "audio_codec"}

var releaseLabels = map[string]string{
	"source":        "release source matches",
	"release_group": "release group matches",
	"edition":       "edition matches",
	"resolution":    "resolution matches",
	"video_codec":   "video codec matches",
	"audio_codec":   "audio codec matches",
}

var hardFilterReasons = []string{
	"language mismatch",
	"track kind mismatch",
	"hearing-impaired preference mismatch",
	"episode mismatch",
	"episode set mismatch",
}

type MatchInput struct {
	Candidate Candidate
	Media     Media
	Wanted    Variant
}

type MatchResult struct {
	Candidate  Candidate `json:"candidate"`
	Score      int       `json:"score"`
	Confidence string    `json:"confidence"`
	Reasons    []string  `json:"reasons"`
	Rejected   bool      `json:"rejected"`
}

type identity int

const (
	identityUnknown identity = iota
	identityContradicted
	identityConfirmed
)

func Match(in MatchInput) MatchResult {
	if NormalizeLanguage(in.Candidate.Language) != NormalizeLanguage(in.Wanted.Language) {
		return rejected(in.Candidate, "language mismatch")
	}
	candidateKind, candidateHearing := canonicalTrack(in.Candidate.Kind, in.Candidate.HearingImpaired)
	wantedKind, wantedHearing := canonicalTrack(in.Wanted.Kind, in.Wanted.HearingImpaired)
	if candidateHearing != wantedHearing {
		return rejected(in.Candidate, "hearing-impaired preference mismatch")
	}
	if candidateKind != wantedKind {
		return rejected(in.Candidate, "track kind mismatch")
	}
	isEpisode := len(in.Media.Episodes) > 0 || in.Media.Season > 0
	if len(in.Media.Episodes) > 0 {
		if len(in.Media.Episodes) != 1 || !episodeInSet(in.Candidate.Season, in.Candidate.Episode, in.Media.Episodes) {
			return rejected(in.Candidate, "episode set mismatch")
		}
	} else if in.Media.Season > 0 && (in.Candidate.Season != in.Media.Season || in.Candidate.Episode != in.Media.Episode) {
		return rejected(in.Candidate, "episode mismatch")
	}

	result := MatchResult{Candidate: in.Candidate}
	id, reasons := matchIdentity(in, isEpisode)
	result.Reasons = reasons
	if id == identityConfirmed && in.Media.MovieHash != "" && strings.EqualFold(in.Media.MovieHash, in.Candidate.MediaHash) {
		result.Score = MaxMatchScore
		result.Reasons = append(result.Reasons, "media hash matches")
	} else {
		points, releaseReasons := matchRelease(MediaRelease(in.Media), parser.Parse(in.Candidate.ReleaseName), in.Candidate.ReleaseGroup)
		result.Score = points
		if id == identityConfirmed {
			result.Score += identityScore
		}
		result.Reasons = append(result.Reasons, releaseReasons...)
	}
	switch id {
	case identityConfirmed:
		result.Confidence = "high"
		result.Reasons = append(result.Reasons, fmt.Sprintf("score %d of %d; identity confirmed, so it can download automatically", result.Score, MaxMatchScore))
	case identityUnknown:
		result.Confidence, result.Rejected = "medium", true
		result.Reasons = append(result.Reasons, fmt.Sprintf("score %d of %d; identity not confirmed, so it needs a manual choice", result.Score, MaxMatchScore))
	default:
		result.Confidence, result.Rejected = "low", true
		result.Reasons = append(result.Reasons, fmt.Sprintf("score %d of %d; made for a different title", result.Score, MaxMatchScore))
	}
	return result
}

// matchIdentity decides whether the candidate was made for this media. A
// shared TMDb id is authoritative either way; titles and years are compared
// only when one side has no id.
func matchIdentity(in MatchInput, isEpisode bool) (identity, []string) {
	media, candidate := in.Media, in.Candidate
	if media.TMDbID > 0 && candidate.TMDbID > 0 {
		if media.TMDbID == candidate.TMDbID {
			return identityConfirmed, []string{fmt.Sprintf("TMDb id matches (%d)", candidate.TMDbID)}
		}
		return identityContradicted, []string{fmt.Sprintf("different TMDb id (%d)", candidate.TMDbID)}
	}
	release := MediaRelease(media)
	mediaTitle := firstNonEmpty(media.Title, release.Title)
	candidateRelease := parser.Parse(candidate.ReleaseName)
	candidateTitle := firstNonEmpty(candidate.Title, candidateRelease.Title)
	if mediaTitle == "" || candidateTitle == "" {
		return identityUnknown, []string{"title unknown"}
	}
	if normalizeTitle(mediaTitle) != normalizeTitle(candidateTitle) {
		return identityContradicted, []string{fmt.Sprintf("different title (%s)", candidateTitle)}
	}
	if isEpisode {
		// Season and episode were already required to match; a provider's
		// episode year is the air year, not the show's, so it is not compared.
		return identityConfirmed, []string{fmt.Sprintf("series matches (%s)", candidateTitle)}
	}
	reasons := []string{fmt.Sprintf("title matches (%s)", candidateTitle)}
	mediaYear := firstNonZero(media.Year, release.Year)
	candidateYear := firstNonZero(candidate.Year, candidateRelease.Year)
	switch {
	case mediaYear == 0 || candidateYear == 0:
		return identityUnknown, append(reasons, "year unknown")
	case mediaYear == candidateYear:
		return identityConfirmed, append(reasons, fmt.Sprintf("year matches (%d)", candidateYear))
	case abs(mediaYear-candidateYear) == 1:
		// Festival premiere and general release often straddle a new year.
		return identityConfirmed, append(reasons, fmt.Sprintf("year within one (%d)", candidateYear))
	}
	return identityContradicted, append(reasons, fmt.Sprintf("different year (%d)", candidateYear))
}

// matchRelease scores how closely the subtitle's release resembles the
// media's. A release group only counts alongside its source: groups publish
// several sources whose timing differs.
func matchRelease(media, candidate *parser.ParsedRelease, candidateGroup string) (int, []string) {
	values := map[string][2]string{
		"source":        {media.Source, candidate.Source},
		"release_group": {media.Group, firstNonEmpty(candidateGroup, candidate.Group)},
		"resolution":    {media.Resolution, candidate.Resolution},
		"video_codec":   {media.Codec, candidate.Codec},
		"audio_codec":   {media.Audio, candidate.Audio},
	}
	matched := map[string]string{}
	for property, pair := range values {
		if pair[0] != "" && pair[1] != "" && normalizeTag(pair[0]) == normalizeTag(pair[1]) {
			matched[property] = pair[1]
		}
	}
	if _, ok := matched["source"]; !ok {
		delete(matched, "release_group")
	}
	var reasons []string
	// An edition is only comparable when both sides are known releases: a
	// release without an edition tag is the theatrical cut.
	if releaseKnown(media) && releaseKnown(candidate) {
		if normalizeTag(media.Edition) == normalizeTag(candidate.Edition) {
			matched["edition"] = firstNonEmpty(candidate.Edition, "theatrical")
		} else {
			reasons = append(reasons, fmt.Sprintf("different edition (%s)", firstNonEmpty(candidate.Edition, "theatrical")))
		}
	}
	score := 0
	ordered := make([]string, 0, len(matched))
	for _, property := range releaseOrder {
		value, ok := matched[property]
		if !ok {
			continue
		}
		score += releaseWeights[property]
		ordered = append(ordered, fmt.Sprintf("%s (%s)", releaseLabels[property], value))
	}
	return score, append(ordered, reasons...)
}

func releaseKnown(release *parser.ParsedRelease) bool {
	return release.Source != "" || release.Group != "" || release.Resolution != "" || release.Codec != ""
}

// MediaRelease is the release metadata of the media: the downloaded release
// name first, then the file name on disk for anything the release name lacks.
func MediaRelease(media Media) *parser.ParsedRelease {
	release := parser.Parse(media.ReleaseName)
	if media.ReleaseName == "" {
		release = &parser.ParsedRelease{}
	}
	path := ParseMediaPath(media.Path)
	release.Title = firstNonEmpty(release.Title, path.Title)
	release.Year = firstNonZero(release.Year, path.Year)
	release.Source = firstNonEmpty(release.Source, path.Source)
	release.Group = firstNonEmpty(release.Group, path.Group)
	release.Resolution = firstNonEmpty(release.Resolution, path.Resolution)
	release.Codec = firstNonEmpty(release.Codec, path.Codec)
	release.Audio = firstNonEmpty(release.Audio, path.Audio)
	release.Edition = firstNonEmpty(release.Edition, path.Edition)
	return release
}

// RankResults orders verdicts best first: downloadable before refused, then
// by score, then by how many people downloaded and rated the subtitle.
func RankResults(results []MatchResult) {
	slices.SortStableFunc(results, func(a, b MatchResult) int {
		if a.Rejected != b.Rejected {
			if a.Rejected {
				return 1
			}
			return -1
		}
		return cmp.Or(
			cmp.Compare(b.Score, a.Score),
			cmp.Compare(b.Candidate.DownloadCount, a.Candidate.DownloadCount),
			cmp.Compare(b.Candidate.Rating, a.Candidate.Rating),
		)
	})
}

func normalizeTag(value string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		}
		return -1
	}, value)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func firstNonZero(values ...int) int {
	for _, value := range values {
		if value != 0 {
			return value
		}
	}
	return 0
}

func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

// HardFiltered reports whether a verdict was refused by a filter a manual
// override cannot waive.
func HardFiltered(result MatchResult) bool {
	for _, reason := range result.Reasons {
		if slices.Contains(hardFilterReasons, reason) {
			return true
		}
	}
	return false
}

func ParseMediaPath(path string) *parser.ParsedRelease {
	name := filepath.Base(path)
	if ext := filepath.Ext(name); ext != "" && len(ext) <= 5 && !strings.Contains(ext, "-") {
		name = strings.TrimSuffix(name, ext)
	}
	if strings.TrimSpace(name) == "" || path == "" {
		return &parser.ParsedRelease{}
	}
	return parser.Parse(name)
}

func rejected(candidate Candidate, reason string) MatchResult {
	return MatchResult{Candidate: candidate, Confidence: "low", Rejected: true, Reasons: []string{reason}}
}

func episodeInSet(season, episode int, episodes []EpisodeRef) bool {
	for _, ref := range episodes {
		if ref.Season == season && ref.Episode == episode {
			return true
		}
	}
	return false
}

// normalizeTitle keeps letters and digits of every script, so two titles
// written in a non-Latin script are not both reduced to "" and equal.
func normalizeTitle(title string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, title)
}

func betterVerdict(a, b MatchResult) bool {
	if a.Rejected != b.Rejected {
		return !a.Rejected
	}
	return a.Score > b.Score
}
