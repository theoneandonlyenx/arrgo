package shows

import (
	"fmt"
	"time"
)

// SceneMapping records that a release labelled season SceneSeason numbers its
// episodes EpisodeOffset lower than the show's own episode numbering. Anime
// split across broadcast cours is the usual case: TMDb keeps one continuous
// season while scene groups restart at S02E01.
type SceneMapping struct {
	ID            int64
	ShowID        int
	SceneSeason   int
	EpisodeOffset int
	CreatedAt     time.Time
}

func (r *Repository) ListSceneMappings(showID int) ([]SceneMapping, error) {
	rows, err := r.db.Query(`SELECT id, show_id, scene_season, episode_offset FROM show_scene_mappings WHERE show_id=? ORDER BY scene_season`, showID)
	if err != nil {
		return nil, fmt.Errorf("list scene mappings: %w", err)
	}
	defer rows.Close()
	var out []SceneMapping
	for rows.Next() {
		var m SceneMapping
		if err := rows.Scan(&m.ID, &m.ShowID, &m.SceneSeason, &m.EpisodeOffset); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SetSceneMapping records a mapping and invalidates the affected reservoir so
// the next re-rank re-evaluates candidates under the new numbering.
func (s *Service) SetSceneMapping(showID, sceneSeason, episodeOffset int, now time.Time) error {
	if err := s.repo.SetSceneMapping(showID, sceneSeason, episodeOffset, now); err != nil {
		return err
	}
	return s.invalidateSceneReservoir(showID)
}

func (s *Service) DeleteSceneMapping(showID, sceneSeason int) error {
	if err := s.repo.DeleteSceneMapping(showID, sceneSeason); err != nil {
		return err
	}
	return s.invalidateSceneReservoir(showID)
}

func (s *Service) invalidateSceneReservoir(showID int) error {
	if s.lifecycle == nil || s.lifecycle.fulfillmentRepo == nil {
		return nil
	}
	show, err := s.repo.Get(showID)
	if err != nil || show == nil {
		return err
	}
	_, err = s.lifecycle.fulfillmentRepo.MarkReservoirStaleForShow(show.TmdbID)
	return err
}

func (r *Repository) SetSceneMapping(showID, sceneSeason, episodeOffset int, now time.Time) error {
	if sceneSeason < 1 {
		return fmt.Errorf("scene season must be positive")
	}
	if episodeOffset < 0 {
		return fmt.Errorf("episode offset must not be negative")
	}
	_, err := r.db.Exec(`INSERT INTO show_scene_mappings (show_id, scene_season, episode_offset, created_at) VALUES (?,?,?,?)
		ON CONFLICT (show_id, scene_season) DO UPDATE SET episode_offset=excluded.episode_offset`,
		showID, sceneSeason, episodeOffset, now.UTC().Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("set scene mapping: %w", err)
	}
	return nil
}

func (r *Repository) DeleteSceneMapping(showID, sceneSeason int) error {
	if _, err := r.db.Exec(`DELETE FROM show_scene_mappings WHERE show_id=? AND scene_season=?`, showID, sceneSeason); err != nil {
		return fmt.Errorf("delete scene mapping: %w", err)
	}
	return nil
}
