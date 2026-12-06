package radarr

import (
	"encoding/json"
	"net/http"
)

type QualityProfile struct {
	ID             int                 `json:"id"`
	Name           string              `json:"name"`
	UpgradeAllowed bool                `json:"upgradeAllowed"`
	Cutoff         int                 `json:"cutoff"`
	Items          []RadarrProfileItem `json:"items"`
	FormatItems    []RadarrFormatItem  `json:"formatItems"`

	MinFormatScore    int `json:"minFormatScore"`
	CutoffFormatScore int `json:"cutoffFormatScore"`
}

type RadarrProfileItem struct {
	Quality RadarrQualityInfo   `json:"quality"`
	Items   []RadarrProfileItem `json:"items"` // no nested groups
	Allowed bool                `json:"allowed"`
}

type RadarrQualityInfo struct {
	ID   int    `json:"id"`
	Name string `json:"name,omitempty"`
}

type RadarrFormatItem struct {
	Format int    `json:"format"`
	Name   string `json:"name"`
	Score  int    `json:"score"`
}

func (h *Handler) handleQualityProfiles(w http.ResponseWriter, r *http.Request) {
	if h.qualityService == nil {
		http.Error(w, "quality profiles unavailable", http.StatusServiceUnavailable)
		return
	}

	profiles, err := h.qualityService.List()
	if err != nil {
		http.Error(w, "Failed to list quality profiles", http.StatusInternalServerError)
		return
	}

	radarrProfiles := make([]QualityProfile, len(profiles))
	for i, p := range profiles {
		items := make([]RadarrProfileItem, len(p.Items))
		for j, item := range p.Items {
			name := ""
			if item.Quality != nil {
				name = item.Quality.Name
			}
			items[j] = RadarrProfileItem{
				Quality: RadarrQualityInfo{
					ID:   item.QualityID,
					Name: name,
				},
				Items:   []RadarrProfileItem{},
				Allowed: item.Allowed,
			}
		}

		formatItems := make([]RadarrFormatItem, len(p.FormatItems))
		for j, f := range p.FormatItems {
			formatItems[j] = RadarrFormatItem{Format: f.Format, Name: f.Name, Score: f.Score}
		}
		radarrProfiles[i] = QualityProfile{
			FormatItems:       formatItems,
			MinFormatScore:    p.MinFormatScore,
			CutoffFormatScore: p.CutoffFormatScore,
			ID:                p.ID,
			Name:              p.Name,
			UpgradeAllowed:    p.UpgradeAllowed,
			Cutoff:            p.Cutoff,
			Items:             items,
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(radarrProfiles)
}
