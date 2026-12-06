package shows

import (
	"context"
	"fmt"
)

// CatalogSeasons lists a TMDb show's seasons, all unmonitored, for a show ArrGo does not hold yet.
func (s *Service) CatalogSeasons(ctx context.Context, tmdbID int) ([]Season, error) {
	if s.tmdb == nil {
		return nil, ErrSearchUnavailable
	}
	details, err := s.tmdb.GetTVShowDetailsContext(ctx, tmdbID)
	if err != nil {
		return nil, err
	}
	out := make([]Season, 0, len(details.Seasons))
	for _, summary := range details.Seasons {
		if summary.SeasonNumber >= 0 {
			out = append(out, Season{SeasonNumber: summary.SeasonNumber, AiredEpisodeCount: summary.EpisodeCount})
		}
	}
	return out, nil
}

// SetEpisodesMonitored applies Sonarr's PUT /episode/monitor to the episodes it finds; unknown IDs
// are ignored. The wanted set is then rebuilt from the episode flags themselves, so an explicit
// episode choice sticks until the next show-level monitoring change re-applies the show's mode.
func (s *Service) SetEpisodesMonitored(episodeIDs []int, monitored bool) error {
	if s.lifecycle == nil {
		return ErrSearchUnavailable
	}
	wanted := make(map[int]bool, len(episodeIDs))
	for _, id := range episodeIDs {
		wanted[id] = true
	}
	list, err := s.repo.List()
	if err != nil {
		return err
	}
	for i := range list {
		episodes, err := s.repo.Episodes(list[i].ID)
		if err != nil {
			return err
		}
		touched := false
		for j := range episodes {
			if !wanted[episodes[j].ID] {
				continue
			}
			if episodes[j].Monitored != monitored {
				if err := s.repo.SetEpisodeMonitored(episodes[j].ID, monitored); err != nil {
					return err
				}
				episodes[j].Monitored = monitored
			}
			touched = true
		}
		if touched {
			// Picking episodes by hand makes the picks the plan; otherwise the next
			// refresh would reapply the old mode and drop them.
			if list[i].MonitoringMode != MonitoringModePicked {
				list[i].MonitoringMode = MonitoringModePicked
				if err := s.repo.Update(&list[i]); err != nil {
					return err
				}
			}
			if err := s.lifecycle.reconcileFromFlags(&list[i], episodes); err != nil {
				return fmt.Errorf("reconciling show %d: %w", list[i].ID, err)
			}
			if err := s.lifecycle.RescheduleShow(list[i].ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *Lifecycle) reconcileFromFlags(show *Show, episodes []Episode) error {
	wanted := map[string]Episode{}
	if show.Monitored {
		for _, ep := range episodes {
			if !ep.Monitored {
				continue
			}
			if _, err := l.ensureEpisodeIntent(show, ep); err != nil {
				return err
			}
			wanted[fmt.Sprintf("%d:%d", ep.SeasonNumber, ep.EpisodeNumber)] = ep
		}
	}
	return l.cancelUnwantedIntents(show, wanted)
}

// ShowIDsForEpisodes returns the shows that own the given episode IDs.
func (s *Service) ShowIDsForEpisodes(episodeIDs []int) ([]int, error) {
	want := make(map[int]bool, len(episodeIDs))
	for _, id := range episodeIDs {
		want[id] = true
	}
	list, err := s.repo.List()
	if err != nil {
		return nil, err
	}
	var ids []int
	for _, show := range list {
		episodes, err := s.repo.Episodes(show.ID)
		if err != nil {
			return nil, err
		}
		for _, ep := range episodes {
			if want[ep.ID] {
				ids = append(ids, show.ID)
				break
			}
		}
	}
	return ids, nil
}
