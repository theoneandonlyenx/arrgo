package quality

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

// InstalledVersion is the quality evidence of the file currently in the library.
type InstalledVersion struct {
	QualityID      int
	ParsedEvidence []byte
}

// UpgradeDecision is the stable explanation returned to API/UI callers before
// an initial selection or upgrade attempt can be created.
type UpgradeDecision struct {
	Wanted  bool     `json:"wanted"`
	Reason  string   `json:"reason"`
	Details []string `json:"details"`
}

// EvaluateUpgrade applies hard profile acceptance before cutoff and comparison.
// Initial fulfillment can use any accepted quality. Upgrades require a strictly
// better known quality and may not regress a mandatory profile attribute.
func EvaluateUpgrade(profile *QualityProfile, current *InstalledVersion, candidateQualityID int, candidate parser.ParsedRelease, evidence indexer.FormatInput) UpgradeDecision {
	if profile == nil {
		return UpgradeDecision{Reason: "profile_missing", Details: []string{"quality profile no longer exists"}}
	}
	if !allowedQuality(profile, candidateQualityID) {
		return UpgradeDecision{Reason: "quality_not_allowed", Details: []string{fmt.Sprintf("quality %d is not allowed by profile", candidateQualityID)}}
	}
	if current == nil {
		return UpgradeDecision{Wanted: true, Reason: "initial_selection", Details: []string{"accepted candidate; cutoff is not required for initial fulfillment"}}
	}
	if !profile.UpgradeAllowed {
		return UpgradeDecision{Reason: "upgrades_disabled", Details: []string{"profile does not permit upgrades"}}
	}
	currentQuality, ok := GetQualityByID(current.QualityID)
	if !ok || currentQuality.ID == 1 {
		return UpgradeDecision{Reason: "current_quality_unknown", Details: []string{"cannot safely prove an upgrade over unknown current quality"}}
	}
	candidateQuality, ok := GetQualityByID(candidateQualityID)
	if !ok || candidateQuality.ID == 1 || candidateQuality.Rank < currentQuality.Rank {
		return UpgradeDecision{Reason: "not_an_upgrade", Details: []string{"candidate quality is not strictly better than current quality"}}
	}
	var currentParsed parser.ParsedRelease
	if len(current.ParsedEvidence) == 0 || json.Unmarshal(current.ParsedEvidence, &currentParsed) != nil {
		return UpgradeDecision{Reason: "current_quality_unknown", Details: []string{"current media evidence is unavailable"}}
	}
	if regression := mandatoryRegression(profile, currentParsed, candidate); regression != "" {
		return UpgradeDecision{Reason: "mandatory_attribute_regression", Details: []string{regression}}
	}
	// Custom format scores keep upgrading a release of the same quality until the cutoff score.
	// The installed file's size and indexer flags are not recorded, so only the candidate carries them.
	currentScore := profile.FormatScore(indexer.FormatInput{Title: currentParsed.RawTitle, Parsed: &currentParsed, OriginalLanguage: evidence.OriginalLanguage})
	evidence.Title, evidence.Parsed = candidate.RawTitle, &candidate
	candidateScore := profile.FormatScore(evidence)
	formatUpgrade := candidateScore > currentScore && currentScore < profile.CutoffFormatScore
	if candidateQuality.Rank == currentQuality.Rank {
		if formatUpgrade {
			return UpgradeDecision{Wanted: true, Reason: "format_upgrade", Details: []string{fmt.Sprintf("custom format score %d beats %d, below cutoff score %d", candidateScore, currentScore, profile.CutoffFormatScore)}}
		}
		return UpgradeDecision{Reason: "not_an_upgrade", Details: []string{"candidate quality is not strictly better than current quality"}}
	}
	if !CutoffUnmet(profile, current) {
		return UpgradeDecision{Reason: "cutoff_met", Details: []string{"current quality meets profile cutoff"}}
	}
	return UpgradeDecision{Wanted: true, Reason: "quality_upgrade", Details: []string{"candidate is a strict non-regressing improvement"}}
}

// CutoffUnmet reports whether the profile still wants a better version than
// current. It is the single cutoff seam: a custom format score cutoff joins here
// so upgrade decisions, upgrade searches and the cutoff unmet list stay in step.
// A missing cutoff quality means there is no cutoff.
func CutoffUnmet(profile *QualityProfile, current *InstalledVersion) bool {
	if profile == nil || current == nil || !profile.UpgradeAllowed {
		return false
	}
	currentQuality, ok := GetQualityByID(current.QualityID)
	if !ok || currentQuality.ID == 1 {
		return false // an unknown current quality can never be safely upgraded
	}
	if cutoff, ok := GetQualityByID(profile.Cutoff); !ok || currentQuality.Rank < cutoff.Rank {
		return true
	}
	// Quality meets the cutoff; a custom format score below its own cutoff still wants better.
	var parsed parser.ParsedRelease
	if profile.CutoffFormatScore <= 0 || len(current.ParsedEvidence) == 0 || json.Unmarshal(current.ParsedEvidence, &parsed) != nil {
		return false
	}
	return profile.FormatScore(indexer.FormatInput{Title: parsed.RawTitle, Parsed: &parsed}) < profile.CutoffFormatScore
}

func allowedQuality(profile *QualityProfile, id int) bool {
	for _, item := range profile.Items {
		if item.QualityID == id {
			return item.Allowed
		}
	}
	return false
}

func mandatoryRegression(profile *QualityProfile, current, candidate parser.ParsedRelease) string {
	p := profile.Policy
	if p.RequireHDR && current.IsHDR && !candidate.IsHDR {
		return "HDR would regress"
	}
	if p.RequireDV && current.IsDV && !candidate.IsDV {
		return "Dolby Vision would regress"
	}
	if len(p.RequiredLanguages) > 0 && hasRequiredLanguage(current, p.RequiredLanguages) && !hasRequiredLanguage(candidate, p.RequiredLanguages) {
		return "required audio language would regress"
	}
	if len(p.AllowedCodecs) > 0 && current.Codec != "" && candidate.Codec == "" {
		return "required codec evidence would regress"
	}
	return ""
}

func hasRequiredLanguage(release parser.ParsedRelease, required []string) bool {
	values := append([]string{release.Language}, release.Languages...)
	for _, wanted := range required {
		for _, value := range values {
			if strings.EqualFold(wanted, value) {
				return true
			}
		}
	}
	return false
}
