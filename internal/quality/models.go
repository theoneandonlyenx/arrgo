package quality

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

type Quality struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Source     string `json:"source"`
	Resolution string `json:"resolution"`
	Rank       int    `json:"rank"` // Default global rank
}

var Qualities = []Quality{
	{ID: 1, Name: "Unknown", Source: "Unknown", Resolution: "Unknown", Rank: 0},
	{ID: 2, Name: "SDTV", Source: "TV", Resolution: "480p", Rank: 1},
	{ID: 3, Name: "WEBDL-480p", Source: "WEB-DL", Resolution: "480p", Rank: 2},
	{ID: 4, Name: "DVD", Source: "DVD", Resolution: "480p", Rank: 3},
	{ID: 5, Name: "HDTV-720p", Source: "TV", Resolution: "720p", Rank: 4},
	{ID: 6, Name: "WEBDL-720p", Source: "WEB-DL", Resolution: "720p", Rank: 5},
	{ID: 7, Name: "Bluray-720p", Source: "Bluray", Resolution: "720p", Rank: 6},
	{ID: 8, Name: "HDTV-1080p", Source: "TV", Resolution: "1080p", Rank: 7},
	{ID: 9, Name: "WEBDL-1080p", Source: "WEB-DL", Resolution: "1080p", Rank: 8},
	{ID: 10, Name: "Bluray-1080p", Source: "Bluray", Resolution: "1080p", Rank: 9},
	{ID: 11, Name: "Remux-1080p", Source: "Remux", Resolution: "1080p", Rank: 10},
	{ID: 12, Name: "HDTV-2160p", Source: "TV", Resolution: "2160p", Rank: 11},
	{ID: 13, Name: "WEBDL-2160p", Source: "WEB-DL", Resolution: "2160p", Rank: 12},
	{ID: 14, Name: "Bluray-2160p", Source: "Bluray", Resolution: "2160p", Rank: 13},
	{ID: 15, Name: "Remux-2160p", Source: "Remux", Resolution: "2160p", Rank: 14},
}

func GetQualityByID(id int) (Quality, bool) {
	for _, q := range Qualities {
		if q.ID == id {
			return q, true
		}
	}
	return Qualities[0], false
}

func GetQualityByAttributes(parsed *parser.ParsedRelease) Quality {
	q, _ := GetQualityByID(indexer.QualityIDFor(parsed))
	return q
}

type QualityProfileItem struct {
	QualityID int      `json:"qualityId"`
	Allowed   bool     `json:"allowed"`
	Quality   *Quality `json:"quality,omitempty"` // Enriched data, not stored in DB
}

type ProfileItems []QualityProfileItem

func (p ProfileItems) Value() (driver.Value, error) {
	return json.Marshal(p)
}

func (p *ProfileItems) Scan(value interface{}) error {
	var data []byte
	switch v := value.(type) {
	case []byte:
		data = v
	case string:
		data = []byte(v)
	default:
		return fmt.Errorf("unsupported type for ProfileItems: %T", value)
	}
	return json.Unmarshal(data, &p)
}

type QualityProfile struct {
	ID             int            `json:"id"`
	Name           string         `json:"name"`
	UpgradeAllowed bool           `json:"upgradeAllowed"`
	Cutoff         int            `json:"cutoff"` // Quality ID
	Items          ProfileItems   `json:"items"`
	Policy         indexer.Policy `json:"policy"`
	PolicyVersion  int            `json:"policyVersion"`
	// FormatItems lists every custom format with this profile's score for it; only nonzero scores are stored.
	FormatItems       []FormatItem                `json:"formatItems"`
	MinFormatScore    int                         `json:"minFormatScore"`
	CutoffFormatScore int                         `json:"cutoffFormatScore"`
	Formats           []indexer.ScoredFormat      `json:"-"`
	QualitySizes      map[int]indexer.QualitySize `json:"-"`
}

type FormatItem struct {
	Format int    `json:"format"`
	Name   string `json:"name"`
	Score  int    `json:"score"`
}

// QualityDefinition holds a quality's size limits in MB per minute of runtime; MaxSize 0 means no limit.
type QualityDefinition struct {
	Quality       Quality `json:"quality"`
	MinSize       float64 `json:"minSize"`
	PreferredSize float64 `json:"preferredSize"`
	MaxSize       float64 `json:"maxSize"`
}

// EvaluationPolicy projects the profile's allowed items into the candidate policy; the items stay the
// authoritative quality constraint.
func (p QualityProfile) EvaluationPolicy() indexer.Policy {
	policy := p.Policy
	policy.Version = p.PolicyVersion
	policy.EnforceQualityIDs = true
	policy.Formats = p.Formats
	policy.MinFormatScore = p.MinFormatScore
	policy.QualitySizes = p.QualitySizes
	policy.AllowedQualityIDs = make([]int, 0, len(p.Items))
	for _, item := range p.Items {
		if item.Allowed {
			policy.AllowedQualityIDs = append(policy.AllowedQualityIDs, item.QualityID)
		}
	}
	return policy
}

// FormatScore scores a release against the profile's compiled formats, for upgrade checks.
func (p QualityProfile) FormatScore(input indexer.FormatInput) int {
	if len(p.Formats) == 0 {
		return 0
	}
	_, score := indexer.MatchFormats(p.Formats, input)
	return score
}
