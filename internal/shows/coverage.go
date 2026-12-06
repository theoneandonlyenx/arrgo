package shows

import "github.com/theoneandonlyenx/arrgo/internal/indexer/parser"

// DefaultMinConfidence is the mapping confidence below which a candidate is a
// untrusted prior: it never replaces the reservoir's choice.
const DefaultMinConfidence = 0.5

// hardExclusionWarnings are mapping warnings that make a candidate ineligible
// for coverage: the mapping is ambiguous or explicitly not a media episode.
var hardExclusionWarnings = map[string]bool{
	"sample_file":                true,
	"extra_file":                 true,
	"archive_file":               true,
	"conflicting_episode_forms":  true,
	"ambiguous_air_date":         true,
	"ambiguous_absolute_episode": true,
	"season_pack_unverified":     true,
}

// trustedMapping reports whether a release's episode mapping is trusted. An
// unset confidence counts as trusted.
func trustedMapping(parsed parser.ParsedRelease) bool {
	if parsed.Confidence != 0 && parsed.Confidence < DefaultMinConfidence {
		return false
	}
	for _, warning := range parsed.Warnings {
		if hardExclusionWarnings[warning] {
			return false
		}
	}
	return true
}
