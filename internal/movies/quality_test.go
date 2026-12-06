package movies

import (
	"encoding/json"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

func TestMovieQualityGoldenDecisions(t *testing.T) {
	profile := &quality.QualityProfile{UpgradeAllowed: true, Cutoff: 10, Items: quality.ProfileItems{{QualityID: 9, Allowed: true}, {QualityID: 10, Allowed: true}, {QualityID: 13, Allowed: true}}, Policy: indexer.Policy{RequireHDR: true}}
	currentEvidence, _ := json.Marshal(parser.ParsedRelease{Resolution: "1080p", Source: "WEB-DL", IsHDR: true})
	current := &MovieQualityVersion{QualityID: 9, ParsedEvidence: currentEvidence}
	cases := []struct {
		name      string
		current   *MovieQualityVersion
		quality   int
		candidate parser.ParsedRelease
		wanted    bool
		reason    string
	}{
		{"initial below cutoff", nil, 9, parser.ParsedRelease{IsHDR: true}, true, "initial_selection"},
		{"cutoff current", &MovieQualityVersion{QualityID: 10, ParsedEvidence: currentEvidence}, 13, parser.ParsedRelease{IsHDR: true}, false, "cutoff_met"},
		{"mandatory regression", current, 13, parser.ParsedRelease{}, false, "mandatory_attribute_regression"},
		{"safe upgrade", current, 13, parser.ParsedRelease{IsHDR: true}, true, "quality_upgrade"},
		{"not allowed", current, 8, parser.ParsedRelease{IsHDR: true}, false, "quality_not_allowed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateUpgrade(profile, tc.current, tc.quality, tc.candidate, indexer.FormatInput{})
			if got.Wanted != tc.wanted || got.Reason != tc.reason {
				t.Fatalf("decision = %#v", got)
			}
		})
	}
}

func TestMovieQualityGoldenProfileRevisionAndUnknownCurrent(t *testing.T) {
	profile := &quality.QualityProfile{UpgradeAllowed: true, Items: quality.ProfileItems{{QualityID: 9, Allowed: true}, {QualityID: 13, Allowed: true}}}
	if got := EvaluateUpgrade(profile, &MovieQualityVersion{QualityID: 1}, 13, parser.ParsedRelease{}, indexer.FormatInput{}); got.Reason != "current_quality_unknown" {
		t.Fatalf("unknown current decision = %#v", got)
	}
	profile.UpgradeAllowed = false
	evidence, _ := json.Marshal(parser.ParsedRelease{Resolution: "1080p", Source: "WEB-DL"})
	if got := EvaluateUpgrade(profile, &MovieQualityVersion{QualityID: 9, ParsedEvidence: evidence}, 13, parser.ParsedRelease{}, indexer.FormatInput{}); got.Reason != "upgrades_disabled" {
		t.Fatalf("disabled upgrade decision = %#v", got)
	}
}
