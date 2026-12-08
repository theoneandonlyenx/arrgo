package migration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

// radarrV5QualityIDMap maps Radarr v5 numeric quality IDs to ArrGo quality IDs (1..15).
// Unsupported pre-retail and raw-disc qualities (22 BR-DISK, 24 WORKPRINT, 25 CAM,
// 26 TELESYNC, 27 TELECINE, 28 DVDSCR, 29 REGIONAL) are intentionally omitted.
var radarrV5QualityIDMap = map[int]int{
	0:  1,  // Unknown -> Unknown
	1:  2,  // SDTV -> SDTV
	2:  4,  // DVD -> DVD
	3:  9,  // WEBDL-1080p -> WEBDL-1080p
	4:  5,  // HDTV-720p -> HDTV-720p
	5:  6,  // WEBDL-720p -> WEBDL-720p
	6:  7,  // Bluray-720p -> Bluray-720p
	7:  10, // Bluray-1080p -> Bluray-1080p
	8:  3,  // WEBDL-480p -> WEBDL-480p
	9:  8,  // HDTV-1080p -> HDTV-1080p
	10: 8,  // Raw-HD -> HDTV-1080p
	12: 3,  // WEBRip-480p -> WEBDL-480p
	14: 6,  // WEBRip-720p -> WEBDL-720p
	15: 9,  // WEBRip-1080p -> WEBDL-1080p
	16: 12, // HDTV-2160p -> HDTV-2160p
	17: 13, // WEBRip-2160p -> WEBDL-2160p
	18: 13, // WEBDL-2160p -> WEBDL-2160p
	19: 14, // Bluray-2160p -> Bluray-2160p
	20: 4,  // Bluray-480p -> DVD
	21: 4,  // Bluray-576p -> DVD
	23: 4,  // DVD-R -> DVD
	30: 11, // Remux-1080p -> Remux-1080p
	31: 15, // Remux-2160p -> Remux-2160p
}

// sonarrV4QualityIDMap maps Sonarr v4 numeric quality IDs to ArrGo quality IDs (1..15).
// Note the divergence from Radarr v5 on IDs 13, 20, 21, and 22.
var sonarrV4QualityIDMap = map[int]int{
	0:  1,  // Unknown -> Unknown
	1:  2,  // SDTV -> SDTV
	2:  4,  // DVD -> DVD
	3:  9,  // WEBDL-1080p -> WEBDL-1080p
	4:  5,  // HDTV-720p -> HDTV-720p
	5:  6,  // WEBDL-720p -> WEBDL-720p
	6:  7,  // Bluray-720p -> Bluray-720p
	7:  10, // Bluray-1080p -> Bluray-1080p
	8:  3,  // WEBDL-480p -> WEBDL-480p
	9:  8,  // HDTV-1080p -> HDTV-1080p
	10: 8,  // Raw-HD -> HDTV-1080p
	12: 3,  // WEBRip-480p -> WEBDL-480p
	13: 4,  // Bluray-480p -> DVD
	14: 6,  // WEBRip-720p -> WEBDL-720p
	15: 9,  // WEBRip-1080p -> WEBDL-1080p
	16: 12, // HDTV-2160p -> HDTV-2160p
	17: 13, // WEBRip-2160p -> WEBDL-2160p
	18: 13, // WEBDL-2160p -> WEBDL-2160p
	19: 14, // Bluray-2160p -> Bluray-2160p
	20: 11, // Bluray-1080p Remux -> Remux-1080p
	21: 15, // Bluray-2160p Remux -> Remux-2160p
	22: 4,  // Bluray-576p -> DVD
}

// qualityNameMap maps lowercase Radarr v5, Sonarr v4, and ArrGo quality names
// to ArrGo quality IDs (1..15).
var qualityNameMap = map[string]int{
	"unknown":            1,
	"sdtv":               2,
	"webdl-480p":         3,
	"webrip-480p":        3,
	"web 480p":           3,
	"web-480p":           3,
	"dvd":                4,
	"dvd-r":              4,
	"bluray-480p":        4,
	"bluray-576p":        4,
	"hdtv-720p":          5,
	"webdl-720p":         6,
	"webrip-720p":        6,
	"web 720p":           6,
	"web-720p":           6,
	"bluray-720p":        7,
	"hdtv-1080p":         8,
	"raw-hd":             8,
	"webdl-1080p":        9,
	"webrip-1080p":       9,
	"web 1080p":          9,
	"web-1080p":          9,
	"bluray-1080p":       10,
	"remux-1080p":        11,
	"bluray-1080p remux": 11,
	"hdtv-2160p":         12,
	"webdl-2160p":        13,
	"webrip-2160p":       13,
	"web 2160p":          13,
	"web-2160p":          13,
	"bluray-2160p":       14,
	"remux-2160p":        15,
	"bluray-2160p remux": 15,
}

// MapQualityID translates a Radarr v5 or Sonarr v4 numeric quality ID to the
// corresponding ArrGo quality (IDs 1..15).
func MapQualityID(app SourceApp, sourceID int) (quality.Quality, bool) {
	var arrgoID int
	var ok bool
	switch app {
	case SourceRadarr:
		arrgoID, ok = radarrV5QualityIDMap[sourceID]
	case SourceSonarr:
		arrgoID, ok = sonarrV4QualityIDMap[sourceID]
	default:
		return quality.GetQualityByID(sourceID)
	}
	if !ok {
		return quality.Quality{}, false
	}
	return quality.GetQualityByID(arrgoID)
}

// MapQualityName translates a Radarr v5, Sonarr v4, or ArrGo quality name to
// the corresponding ArrGo quality (IDs 1..15).
func MapQualityName(name string) (quality.Quality, bool) {
	norm := strings.ToLower(strings.TrimSpace(name))
	if norm == "" {
		return quality.Quality{}, false
	}
	arrgoID, ok := qualityNameMap[norm]
	if !ok {
		return quality.Quality{}, false
	}
	return quality.GetQualityByID(arrgoID)
}

// ResolveQuality resolves a quality reference to an ArrGo quality. When name is
// non-empty it is matched first so unsupported named qualities (such as BR-DISK
// or CAM) never fall through to an unrelated numeric ID. When name is empty
// (as in Radarr/Sonarr SQLite rows), the app-specific numeric table is used.
func ResolveQuality(app SourceApp, sourceID int, name string) (quality.Quality, bool) {
	if strings.TrimSpace(name) != "" {
		return MapQualityName(name)
	}
	return MapQualityID(app, sourceID)
}

// SourceQualityRef unmarshals either a live API quality object
// ({"id": 30, "name": "Remux-1080p"}) or a SQLite bare numeric ID (30).
type SourceQualityRef struct {
	ID   int    `json:"id"`
	Name string `json:"name,omitempty"`
}

func (q *SourceQualityRef) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] != '{' {
		return json.Unmarshal(trimmed, &q.ID)
	}
	type plain SourceQualityRef
	return json.Unmarshal(trimmed, (*plain)(q))
}

// SourceProfileItem represents one quality or quality group inside a Radarr v5
// or Sonarr v4 quality profile (from either the live API or SQLite Items JSON).
type SourceProfileItem struct {
	ID      int                 `json:"id,omitempty"`
	Name    string              `json:"name,omitempty"`
	Quality *SourceQualityRef   `json:"quality,omitempty"`
	Items   []SourceProfileItem `json:"items,omitempty"`
	Allowed bool                `json:"allowed"`
}

// FlattenQualityProfile converts a Radarr v5 or Sonarr v4 quality profile item
// tree into ArrGo's flat QualityProfileItem slice, resolves group cutoffs to
// the highest-ranked mapped quality inside that group, and maps numeric cutoffs
// through app's quality ID table.
func FlattenQualityProfile(app SourceApp, items []SourceProfileItem, sourceCutoff int) ([]quality.QualityProfileItem, int, []string) {
	out := make([]quality.QualityProfileItem, 0, len(items))
	indexByID := make(map[int]int)
	groupBest := make(map[int]quality.Quality)
	var warnings []string

	var walk func(nodes []SourceProfileItem, inheritedAllowed *bool) (best quality.Quality, found bool)
	walk = func(nodes []SourceProfileItem, inheritedAllowed *bool) (best quality.Quality, found bool) {
		for _, node := range nodes {
			if node.Quality == nil {
				if len(node.Items) == 0 {
					continue
				}
				allowed := node.Allowed
				if inheritedAllowed != nil {
					allowed = *inheritedAllowed
				}
				if b, ok := walk(node.Items, &allowed); ok {
					if node.ID != 0 {
						groupBest[node.ID] = b
					}
					if !found || b.Rank > best.Rank {
						best, found = b, true
					}
				} else if allowed && node.Name != "" {
					warnings = append(warnings, fmt.Sprintf("quality group %q contained no ArrGo-supported qualities and was dropped", node.Name))
				}
				continue
			}

			allowed := node.Allowed
			if inheritedAllowed != nil {
				allowed = *inheritedAllowed
			}
			q, ok := ResolveQuality(app, node.Quality.ID, node.Quality.Name)
			if !ok {
				if allowed {
					label := node.Quality.Name
					if label == "" {
						label = fmt.Sprintf("id=%d", node.Quality.ID)
					}
					warnings = append(warnings, fmt.Sprintf("unsupported quality %q was dropped from profile", label))
				}
				continue
			}

			if idx, exists := indexByID[q.ID]; exists {
				// Multiple source qualities (e.g., WEBDL-1080p and WEBRip-1080p) collapse to
				// one ArrGo quality; keep it allowed if any contributing source quality is allowed.
				out[idx].Allowed = out[idx].Allowed || allowed
			} else {
				indexByID[q.ID] = len(out)
				out = append(out, quality.QualityProfileItem{
					QualityID: q.ID,
					Allowed:   allowed,
				})
			}
			if !found || q.Rank > best.Rank {
				best, found = q, true
			}
		}
		return best, found
	}

	walk(items, nil)

	cutoff := 0
	if sourceCutoff != 0 {
		if b, ok := groupBest[sourceCutoff]; ok {
			cutoff = b.ID
		} else if q, ok := MapQualityID(app, sourceCutoff); ok {
			cutoff = q.ID
		} else {
			cutoff = highestAllowedQualityID(out)
			warnings = append(warnings, fmt.Sprintf("cutoff id=%d could not be mapped; fell back to quality id=%d", sourceCutoff, cutoff))
		}
	}

	return out, cutoff, warnings
}

func highestAllowedQualityID(items []quality.QualityProfileItem) int {
	bestID := 0
	bestRank := -1
	for _, item := range items {
		if !item.Allowed {
			continue
		}
		if q, ok := quality.GetQualityByID(item.QualityID); ok && q.Rank > bestRank {
			bestID = q.ID
			bestRank = q.Rank
		}
	}
	return bestID
}
