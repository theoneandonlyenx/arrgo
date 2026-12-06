package shows

import (
	"errors"
	"fmt"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

// CutoffUnmetEpisode is a monitored, fulfilled episode of a monitored show
// whose current version is below the show's quality profile cutoff.
type CutoffUnmetEpisode struct {
	IntentID       int64
	ShowID         int
	ShowTitle      string
	Season         int
	Episode        int
	EpisodeTitle   string
	ProfileName    string
	CurrentQuality string
	CutoffQuality  string
}

// WantsUpgrade reports whether the episode owning intentID is cutoff unmet.
func (s *Service) WantsUpgrade(intentID int64) (bool, error) {
	list, err := s.cutoffUnmet(intentID)
	return len(list) > 0, err
}

// CutoffUnmet lists every cutoff unmet episode by show title, season and episode.
func (s *Service) CutoffUnmet() ([]CutoffUnmetEpisode, error) {
	return s.cutoffUnmet(0)
}

// cutoffUnmet filters to one intent when intentID is non-zero. Episode intents
// are keyed "tmdb:<show tmdb id>:s<season>e<episode>"; rebuilding that key per
// episode lets SQLite resolve each intent through its unique external key index.
func (s *Service) cutoffUnmet(intentID int64) ([]CutoffUnmetEpisode, error) {
	if s.qualitySvc == nil {
		return nil, errors.New("cutoff unmet episodes: quality profiles unavailable")
	}
	profiles, err := s.qualitySvc.List()
	if err != nil {
		return nil, fmt.Errorf("cutoff unmet episodes: list profiles: %w", err)
	}
	byID := make(map[int]*quality.QualityProfile, len(profiles))
	for i := range profiles {
		byID[profiles[i].ID] = &profiles[i]
	}
	rows, err := s.repo.db.Query(`SELECT fi.id, sh.id, sh.title, e.season_number, e.episode_number, COALESCE(e.title, ''), sh.quality_profile_id, v.quality_id, v.parsed_evidence
		FROM episodes e
		JOIN shows sh ON sh.id = e.show_id
		JOIN fulfillment_intents fi ON fi.media_type = ? AND fi.external_key = 'tmdb:' || sh.tmdb_id || ':s' || e.season_number || 'e' || e.episode_number
		JOIN episode_quality_versions v ON v.intent_id = fi.id AND v.is_current = 1
		WHERE e.monitored = 1 AND sh.monitored = 1 AND fi.state = ? AND (? = 0 OR fi.id = ?)
		ORDER BY sh.title COLLATE NOCASE, sh.id, e.season_number, e.episode_number`,
		string(fulfillment.MediaTypeEpisode), string(fulfillment.IntentFulfilled), intentID, intentID)
	if err != nil {
		return nil, fmt.Errorf("cutoff unmet episodes: %w", err)
	}
	defer rows.Close()
	var out []CutoffUnmetEpisode
	for rows.Next() {
		var e CutoffUnmetEpisode
		var profileID, qualityID int
		var evidence string
		if err := rows.Scan(&e.IntentID, &e.ShowID, &e.ShowTitle, &e.Season, &e.Episode, &e.EpisodeTitle, &profileID, &qualityID, &evidence); err != nil {
			return nil, fmt.Errorf("cutoff unmet episodes: scan: %w", err)
		}
		profile := byID[profileID]
		if !quality.CutoffUnmet(profile, &quality.InstalledVersion{QualityID: qualityID, ParsedEvidence: []byte(evidence)}) {
			continue
		}
		e.ProfileName = profile.Name
		e.CurrentQuality = qualityName(qualityID)
		e.CutoffQuality = qualityName(profile.Cutoff)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cutoff unmet episodes: %w", err)
	}
	return out, nil
}

func qualityName(id int) string {
	if q, ok := quality.GetQualityByID(id); ok {
		return q.Name
	}
	return ""
}
