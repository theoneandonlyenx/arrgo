package shows

import (
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

// UpgradeDecision is the stable explanation returned to API/UI callers before
// an initial selection or upgrade attempt can be created.
type UpgradeDecision = quality.UpgradeDecision

// EvaluateUpgrade applies the profile's upgrade rules to a candidate against the current version, if any.
func EvaluateUpgrade(profile *quality.QualityProfile, current *EpisodeQualityVersion, candidateQualityID int, candidate parser.ParsedRelease, evidence indexer.FormatInput) UpgradeDecision {
	var installed *quality.InstalledVersion
	if current != nil {
		installed = &quality.InstalledVersion{QualityID: current.QualityID, ParsedEvidence: current.ParsedEvidence}
	}
	return quality.EvaluateUpgrade(profile, installed, candidateQualityID, candidate, evidence)
}
