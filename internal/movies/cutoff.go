package movies

import (
	"errors"
	"fmt"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

// CutoffUnmetMovie is a monitored, fulfilled movie whose current version is
// below its quality profile cutoff.
type CutoffUnmetMovie struct {
	MovieID        int
	IntentID       int64
	Title          string
	Year           int
	ProfileName    string
	CurrentQuality string
	CutoffQuality  string
}

// WantsUpgrade reports whether the movie owning intentID is cutoff unmet.
func (s *Service) WantsUpgrade(intentID int64) (bool, error) {
	list, err := s.cutoffUnmet(intentID)
	return len(list) > 0, err
}

// CutoffUnmet lists every cutoff unmet movie, sorted by title.
func (s *Service) CutoffUnmet() ([]CutoffUnmetMovie, error) {
	return s.cutoffUnmet(0)
}

// cutoffUnmet filters to one intent when intentID is non-zero.
func (s *Service) cutoffUnmet(intentID int64) ([]CutoffUnmetMovie, error) {
	if s.qualitySvc == nil {
		return nil, errors.New("cutoff unmet movies: quality profiles unavailable")
	}
	profiles, err := s.qualitySvc.List()
	if err != nil {
		return nil, fmt.Errorf("cutoff unmet movies: list profiles: %w", err)
	}
	byID := make(map[int]*quality.QualityProfile, len(profiles))
	for i := range profiles {
		byID[profiles[i].ID] = &profiles[i]
	}
	rows, err := s.repo.db.Query(`SELECT m.id, fi.id, m.title, COALESCE(m.year, 0), COALESCE(m.quality_profile_id, 0), v.quality_id, v.parsed_evidence
		FROM movies m
		JOIN fulfillment_intents fi ON fi.id = m.fulfillment_intent_id
		JOIN movie_quality_versions v ON v.movie_id = m.id AND v.is_current = 1
		WHERE m.monitored = 1 AND fi.state = ? AND (? = 0 OR fi.id = ?)
		ORDER BY m.title COLLATE NOCASE, m.id`, string(fulfillment.IntentFulfilled), intentID, intentID)
	if err != nil {
		return nil, fmt.Errorf("cutoff unmet movies: %w", err)
	}
	defer rows.Close()
	var out []CutoffUnmetMovie
	for rows.Next() {
		var m CutoffUnmetMovie
		var profileID, qualityID int
		var evidence string
		if err := rows.Scan(&m.MovieID, &m.IntentID, &m.Title, &m.Year, &profileID, &qualityID, &evidence); err != nil {
			return nil, fmt.Errorf("cutoff unmet movies: scan: %w", err)
		}
		profile := byID[profileID]
		if !quality.CutoffUnmet(profile, &quality.InstalledVersion{QualityID: qualityID, ParsedEvidence: []byte(evidence)}) {
			continue
		}
		m.ProfileName = profile.Name
		m.CurrentQuality = qualityName(qualityID)
		m.CutoffQuality = qualityName(profile.Cutoff)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cutoff unmet movies: %w", err)
	}
	return out, nil
}

func qualityName(id int) string {
	if q, ok := quality.GetQualityByID(id); ok {
		return q.Name
	}
	return ""
}
