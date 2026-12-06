package movies

import (
	"errors"
	"fmt"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// ErrMovieNotFound is returned by UpdateCompat for an unknown or tombstoned movie.
var ErrMovieNotFound = errors.New("movie not found")

// UpdateCompat applies a Radarr PUT /movie: a monitored flag and quality profile. Re-monitoring
// lifts a removal's fence, pause and cancelled intent through the same intake path a fresh request
// uses, so a removed movie downloads again; unmonitoring only pauses automation.
func (s *Service) UpdateCompat(id int, monitored *bool, qualityProfileID int) (*Movie, error) {
	movie, err := s.repo.Get(id)
	if err != nil {
		return nil, fmt.Errorf("loading movie %d: %w", id, err)
	}
	if movie == nil {
		return nil, ErrMovieNotFound
	}
	if qualityProfileID != 0 {
		movie.QualityProfileID = qualityProfileID
	}
	if monitored != nil {
		movie.Monitored = *monitored
	}
	if err := s.repo.Update(movie); err != nil {
		return nil, fmt.Errorf("updating movie %d: %w", id, err)
	}
	if monitored != nil && s.lifecycle != nil && movie.FulfillmentIntentID != 0 {
		l := s.lifecycle
		if *monitored {
			if err := l.engine.SetIntentMonitored(movie.FulfillmentIntentID, true, fulfillment.ActorSystem); err != nil {
				return nil, fmt.Errorf("monitoring intent: %w", err)
			}
			if _, err := l.Upsert(movie); err != nil {
				return nil, fmt.Errorf("reviving movie %d: %w", id, err)
			}
		} else {
			if err := l.engine.SetIntentMonitored(movie.FulfillmentIntentID, false, fulfillment.ActorSystem); err != nil {
				return nil, fmt.Errorf("unmonitoring intent: %w", err)
			}
			if err := l.fulfillmentRepo.PauseAutomation(movie.FulfillmentIntentID, fulfillment.ActorSystem, "unmonitored_by_user", l.clock.Now()); err != nil {
				return nil, fmt.Errorf("pausing automation: %w", err)
			}
		}
	}
	return s.Get(id)
}
