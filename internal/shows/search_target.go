package shows

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

// SearchTarget is a fulfillment.TargetResolver that fills an episode target
// from the library's persisted show identity, inventory and scene mappings.
func (s *Service) SearchTarget(ctx context.Context, intent *fulfillment.Intent, target *indexer.Target) error {
	if intent.MediaType != fulfillment.MediaTypeEpisode || target.TmdbID <= 0 {
		return nil
	}
	show, err := s.repo.GetByTmdbID(target.TmdbID)
	if err != nil || show == nil {
		return err
	}
	if show.IdentitySyncedAt.IsZero() && s.tmdb != nil && !fulfillment.StoredIdentityOnly(ctx) {
		if _, tried := s.identityTried.LoadOrStore(show.TmdbID, true); !tried {
			if err := s.SyncIdentity(ctx, show.TmdbID); err != nil {
				s.warnIdentity(fmt.Sprintf("Identity sync for TMDb %d failed; searching with stored metadata: %v", show.TmdbID, err))
			} else if show, err = s.repo.GetByTmdbID(target.TmdbID); err != nil || show == nil {
				return err
			}
		}
	}
	if titles := indexer.TargetTitles(show.Title, show.OriginalTitle, show.AlternateTitles); len(titles) > 0 {
		target.Titles = titles
	}
	if show.Year > 0 {
		target.Year = show.Year
	}
	target.OriginalLanguage = indexer.LanguageName(show.OriginalLanguage)
	target.OriginCountries = show.OriginCountries
	target.ImdbID = show.ImdbID
	target.TvdbID = show.TvdbID
	target.TmdbID = show.TmdbID

	mappings, err := s.repo.ListSceneMappings(show.ID)
	if err != nil {
		return err
	}
	if len(mappings) > 0 {
		target.SceneEpisodeOffsets = make(map[int]int, len(mappings))
		for _, m := range mappings {
			target.SceneEpisodeOffsets[m.SceneSeason] = m.EpisodeOffset
		}
	}

	seasons, err := s.repo.Seasons(show.ID)
	if err != nil {
		return err
	}
	episodes, err := s.repo.Episodes(show.ID)
	if err != nil {
		return err
	}
	available, err := s.repo.availableEpisodes(show.TmdbID, target.Season)
	if err != nil {
		return err
	}
	inSeason := func(ep Episode) bool {
		return ep.SeasonNumber == target.Season && (target.Season == 0 || !ep.IsSpecial)
	}
	target.RuntimeMinutes = show.EpisodeRuntimeMinutes
	for _, ep := range episodes {
		if !inSeason(ep) {
			continue
		}
		target.SeasonEpisodeCount++
		if ep.EpisodeNumber != target.Episode {
			continue
		}
		if ep.AbsoluteNumber != nil {
			target.AbsoluteEpisode = *ep.AbsoluteNumber
		}
		target.AirDate = ep.AirDate
		if ep.RuntimeMinutes > 0 {
			target.RuntimeMinutes = ep.RuntimeMinutes
		}
	}
	if len(target.AirDate) > 4 {
		index, count := yearNumbering(episodes)
		target.YearEpisode = index[parser.EpisodeRef{Season: target.Season, Episode: target.Episode}]
		target.YearEpisodeCount = count[target.AirDate[:4]]
	}
	now := time.Now()
	if s.lifecycle != nil && s.lifecycle.clock != nil {
		now = s.lifecycle.clock.Now()
	}
	target.SeasonWantedCount = 1
	for _, ep := range ComputeWanted(show, seasons, episodes, now).Wanted {
		if inSeason(ep) && ep.EpisodeNumber != target.Episode && !available[ep.EpisodeNumber] {
			target.SeasonWantedCount++
		}
	}
	return nil
}

func (r *Repository) availableEpisodes(tmdbID, season int) (map[int]bool, error) {
	rows, err := r.db.Query(`SELECT fi.external_key FROM fulfillment_intents fi
		WHERE fi.media_type = ? AND fi.external_key LIKE 'tmdb:' || ? || ':s' || ? || 'e%'
		AND (fi.state = ? OR EXISTS (SELECT 1 FROM episode_quality_versions eqv WHERE eqv.intent_id = fi.id AND eqv.is_current = 1))`,
		string(fulfillment.MediaTypeEpisode), tmdbID, season, string(fulfillment.IntentFulfilled))
	if err != nil {
		return nil, fmt.Errorf("list available episodes: %w", err)
	}
	defer rows.Close()
	available := map[int]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		if _, s, e, ok := ParseEpisodeKey(key); ok && s == season {
			available[e] = true
		}
	}
	return available, rows.Err()
}

func (s *Service) warnIdentity(message string) {
	if s.loggerSvc != nil {
		s.loggerSvc.Warn("Shows", message)
		return
	}
	log.Printf("Warning: %s", message)
}
