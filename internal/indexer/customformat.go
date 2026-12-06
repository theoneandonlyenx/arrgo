package indexer

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dlclark/regexp2"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

// Custom format implementations, named as Radarr and Sonarr name them so TRaSH JSON and the
// /api/v3/customformat payloads round-trip without translation tables for the names.
const (
	SpecReleaseTitle    = "ReleaseTitleSpecification"
	SpecSource          = "SourceSpecification"
	SpecResolution      = "ResolutionSpecification"
	SpecLanguage        = "LanguageSpecification"
	SpecEdition         = "EditionSpecification"
	SpecReleaseGroup    = "ReleaseGroupSpecification"
	SpecIndexerFlag     = "IndexerFlagSpecification"
	SpecSize            = "SizeSpecification"
	SpecQualityModifier = "QualityModifierSpecification"
	SpecReleaseType     = "ReleaseTypeSpecification"
)

// CustomFormat is a named set of conditions. It stores canonical values (see FormatSpecification),
// never Radarr- or Sonarr-specific enum numbers; the API and TRaSH layers translate at the boundary.
type CustomFormat struct {
	ID                              int                   `json:"id"`
	Name                            string                `json:"name"`
	IncludeCustomFormatWhenRenaming bool                  `json:"includeCustomFormatWhenRenaming"`
	Specifications                  []FormatSpecification `json:"specifications"`
}

// FormatSpecification is one condition. Value holds the canonical value for every implementation
// except size:
//   - ReleaseTitle, Edition, ReleaseGroup: a .NET-style regular expression, matched case-insensitively.
//   - Source: cam, telesync, telecine, workprint, dvd, tv, tvraw, webdl, webrip, bluray, blurayraw.
//   - Resolution: 360, 480, 540, 576, 720, 1080 or 2160.
//   - Language: a language name as the parser reports it ("English", "French"), or "Any" or "Original".
//   - IndexerFlag: freeleech, halfleech, doubleupload, internal, scene, freeleech75, freeleech25, nuked,
//     golden, approved.
//   - QualityModifier: regional, screener, rawhd, brdisk, remux.
//   - ReleaseType: single_episode, multi_episode, season_pack.
//
// Size uses MinGB and MaxGB (exclusive min, inclusive max, as Radarr does).
type FormatSpecification struct {
	Name           string  `json:"name"`
	Implementation string  `json:"implementation"`
	Negate         bool    `json:"negate"`
	Required       bool    `json:"required"`
	Value          string  `json:"value,omitempty"`
	ExceptLanguage bool    `json:"exceptLanguage,omitempty"`
	MinGB          float64 `json:"min,omitempty"`
	MaxGB          float64 `json:"max,omitempty"`
}

// CompiledFormat is a validated custom format with its regular expressions compiled.
type CompiledFormat struct {
	Format CustomFormat
	specs  []compiledSpec
}

type compiledSpec struct {
	FormatSpecification
	regex *regexp2.Regexp
}

// formatMatchTimeout bounds one regex match: patterns are user input and .NET-style backtracking can
// otherwise run for minutes on a crafted title.
const formatMatchTimeout = 20 * time.Millisecond

var formatSpecValues = map[string][]string{
	SpecSource:          {"cam", "telesync", "telecine", "workprint", "dvd", "tv", "tvraw", "webdl", "webrip", "bluray", "blurayraw"},
	SpecResolution:      {"360", "480", "540", "576", "720", "1080", "2160"},
	SpecIndexerFlag:     {"freeleech", "halfleech", "doubleupload", "internal", "scene", "freeleech75", "freeleech25", "nuked", "golden", "approved"},
	SpecQualityModifier: {"regional", "screener", "rawhd", "brdisk", "remux"},
	SpecReleaseType:     {"single_episode", "multi_episode", "season_pack"},
}

// ScoredFormat is a compiled format with the score a quality profile gives it.
type ScoredFormat struct {
	Format *CompiledFormat
	Score  int
}

// FormatInput is the release evidence a custom format is matched against.
type FormatInput struct {
	Title            string
	Parsed           *parser.ParsedRelease
	SizeBytes        int64
	IndexerFlags     []string
	OriginalLanguage string
}

// CompileFormat validates a custom format and compiles its expressions.
func CompileFormat(format CustomFormat) (*CompiledFormat, error) {
	if strings.TrimSpace(format.Name) == "" {
		return nil, fmt.Errorf("custom format name is required")
	}
	compiled := &CompiledFormat{Format: format}
	for index, spec := range format.Specifications {
		label := spec.Name
		if label == "" {
			label = fmt.Sprintf("#%d", index+1)
		}
		item := compiledSpec{FormatSpecification: spec}
		switch spec.Implementation {
		case SpecReleaseTitle, SpecEdition, SpecReleaseGroup:
			if spec.Value == "" {
				return nil, fmt.Errorf("specification %s: regular expression is required", label)
			}
			regex, err := regexp2.Compile(spec.Value, regexp2.IgnoreCase)
			if err != nil {
				return nil, fmt.Errorf("specification %s: invalid regular expression: %w", label, err)
			}
			regex.MatchTimeout = formatMatchTimeout
			item.regex = regex
		case SpecLanguage:
			if strings.TrimSpace(spec.Value) == "" {
				return nil, fmt.Errorf("specification %s: language is required", label)
			}
		case SpecSize:
			if spec.MinGB < 0 || spec.MaxGB < 0 || spec.MaxGB > 0 && spec.MaxGB < spec.MinGB {
				return nil, fmt.Errorf("specification %s: size needs 0 <= min <= max", label)
			}
		default:
			values, ok := formatSpecValues[spec.Implementation]
			if !ok {
				return nil, fmt.Errorf("specification %s: unknown implementation %q", label, spec.Implementation)
			}
			if !slices.Contains(values, spec.Value) {
				return nil, fmt.Errorf("specification %s: unknown value %q", label, spec.Value)
			}
		}
		compiled.specs = append(compiled.specs, item)
	}
	return compiled, nil
}

// Matches applies Radarr's rule: specifications are grouped by implementation; every group needs all
// of its required specifications and at least one specification to match. Negate inverts one result.
func (f *CompiledFormat) Matches(input FormatInput) bool {
	if len(f.specs) == 0 {
		return false
	}
	if input.Parsed == nil {
		input.Parsed = &parser.ParsedRelease{}
	}
	type group struct{ matched, requiredFailed bool }
	groups := map[string]*group{}
	for _, spec := range f.specs {
		g := groups[spec.Implementation]
		if g == nil {
			g = &group{}
			groups[spec.Implementation] = g
		}
		ok, failed := spec.evaluate(input)
		if failed {
			// A timed-out regex is unknown, not false: Negate must not turn it into a match.
			g.requiredFailed = g.requiredFailed || spec.Required
			continue
		}
		ok = ok != spec.Negate
		g.matched = g.matched || ok
		g.requiredFailed = g.requiredFailed || spec.Required && !ok
	}
	for _, g := range groups {
		if !g.matched || g.requiredFailed {
			return false
		}
	}
	return true
}

// evaluate reports whether the spec matches and whether it could not be evaluated (regex error or timeout).
func (s compiledSpec) evaluate(input FormatInput) (matched, failed bool) {
	switch s.Implementation {
	case SpecReleaseTitle:
		return s.match(input.Title)
	case SpecEdition:
		return s.match(input.Parsed.Edition)
	case SpecReleaseGroup:
		return s.match(input.Parsed.Group)
	}
	return s.matches(input), false
}

func (s compiledSpec) matches(input FormatInput) bool {
	parsed := input.Parsed
	switch s.Implementation {
	case SpecSource:
		source := formatSource(parsed.Source)
		if s.Value == "blurayraw" {
			return source == "bluray" && parsed.IsRawDisc
		}
		return source == s.Value
	case SpecResolution:
		return strings.TrimSuffix(strings.ToLower(parsed.Resolution), "p") == s.Value
	case SpecLanguage:
		return languageMatches(s.FormatSpecification, input)
	case SpecIndexerFlag:
		return containsFold(input.IndexerFlags, s.Value)
	case SpecSize:
		const gigabyte = float64(1 << 30)
		size := float64(input.SizeBytes)
		return input.SizeBytes > 0 && size > s.MinGB*gigabyte && (s.MaxGB == 0 || size <= s.MaxGB*gigabyte)
	case SpecQualityModifier:
		switch s.Value {
		case "remux":
			return strings.EqualFold(parsed.Source, "Remux")
		case "brdisk":
			return parsed.IsRawDisc
		case "screener":
			return parsed.Source == "SCR"
		case "regional":
			return parsed.Source == "R5"
		}
		return false
	case SpecReleaseType:
		switch {
		case parsed.MediaKind == parser.MediaKindSeasonPack:
			return s.Value == "season_pack"
		case coversSeveralEpisodes(parsed):
			return s.Value == "multi_episode"
		case parsed.MediaKind == parser.MediaKindEpisode:
			return s.Value == "single_episode"
		}
	}
	return false
}

// match treats an empty input as no match and a timeout as failed, so a pathological pattern costs one
// release a format, not the whole search.
func (s compiledSpec) match(value string) (matched, failed bool) {
	if value == "" {
		return false, false
	}
	ok, err := s.regex.MatchString(value)
	return err == nil && ok, err != nil
}

func formatSource(source string) string {
	switch strings.ToUpper(source) {
	case "REMUX", "BLURAY":
		return "bluray"
	case "WEB-DL", "HDRIP":
		return "webdl"
	case "WEBRIP":
		return "webrip"
	case "HDTV":
		return "tv"
	case "DVD":
		return "dvd"
	case "CAM":
		return "cam"
	case "TS":
		return "telesync"
	case "TC":
		return "telecine"
	case "WORKPRINT":
		return "workprint"
	}
	return ""
}

func languageMatches(spec FormatSpecification, input FormatInput) bool {
	languages := input.Parsed.Languages
	if len(languages) == 0 && input.Parsed.Language != "" {
		languages = []string{input.Parsed.Language}
	}
	if len(languages) == 0 && input.OriginalLanguage != "" {
		// Untagged releases are in the original language, as Radarr and Sonarr assume; without this a
		// "not English" format would hit every untagged English release.
		languages = []string{input.OriginalLanguage}
	}
	if strings.EqualFold(spec.Value, "Any") {
		return len(languages) > 0
	}
	wanted := spec.Value
	if strings.EqualFold(wanted, "Original") {
		if input.OriginalLanguage == "" {
			return false
		}
		wanted = input.OriginalLanguage
	}
	if spec.ExceptLanguage {
		return slices.ContainsFunc(languages, func(language string) bool { return !strings.EqualFold(language, wanted) })
	}
	return containsFold(languages, wanted)
}

// MatchFormats returns the names of the matching formats, in input order, and the summed score.
func MatchFormats(formats []ScoredFormat, input FormatInput) ([]string, int) {
	names, score := []string{}, 0
	for _, format := range formats {
		if format.Format != nil && format.Format.Matches(input) {
			names = append(names, format.Format.Format.Name)
			score += format.Score
		}
	}
	return names, score
}

// DefaultQualitySizes returns the built-in size table, keyed by quality ID.
func DefaultQualitySizes() map[int]QualitySize {
	return maps.Clone(defaultQualitySizes)
}
