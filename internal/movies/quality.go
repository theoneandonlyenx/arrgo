package movies

import (
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

// MovieQualityVersion is immutable evidence for an imported movie version.
// Exactly one version is current; earlier versions remain recorded so a failed
// upgrade never discards the last known-good file.
type MovieQualityVersion struct {
	ID              int64
	MovieID         int
	AttemptID       int64
	ImportedMediaID int64
	QualityID       int
	ParsedEvidence  []byte
	ProfileID       int
	ProfileVersion  int
	Current         bool
	CreatedAt       time.Time
}

// UpgradeDecision is the stable explanation returned to API/UI callers before
// an initial selection or upgrade attempt can be created.
type UpgradeDecision = quality.UpgradeDecision

// EvaluateUpgrade applies the profile's upgrade rules to a candidate against the current version, if any.
func EvaluateUpgrade(profile *quality.QualityProfile, current *MovieQualityVersion, candidateQualityID int, candidate parser.ParsedRelease, evidence indexer.FormatInput) UpgradeDecision {
	var installed *quality.InstalledVersion
	if current != nil {
		installed = &quality.InstalledVersion{QualityID: current.QualityID, ParsedEvidence: current.ParsedEvidence}
	}
	return quality.EvaluateUpgrade(profile, installed, candidateQualityID, candidate, evidence)
}
