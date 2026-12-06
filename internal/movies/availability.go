package movies

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/settings"
)

// Minimum availability values use Radarr's JSON vocabulary, which Seerr sends.
const (
	AvailabilityAnnounced = "announced"
	AvailabilityInCinemas = "inCinemas"
	AvailabilityReleased  = "released"
)

const (
	MaxAvailabilityDelayDays = 365
	// Radarr assumes a home release this long after cinemas when TMDb lists none.
	assumedHomeReleaseAfterCinemas = 90 * 24 * time.Hour
	// availabilityRecheck bounds how long a not-yet-searchable movie waits
	// before its TMDb dates are refreshed and its availability re-evaluated.
	availabilityRecheck = 24 * time.Hour
)

// NormalizeMinimumAvailability maps Radarr's values (including its legacy
// tba and preDB) onto the three ArrGo supports; anything unknown is released.
func NormalizeMinimumAvailability(value string) string {
	switch value {
	case AvailabilityAnnounced, "tba":
		return AvailabilityAnnounced
	case AvailabilityInCinemas:
		return AvailabilityInCinemas
	default:
		return AvailabilityReleased
	}
}

// SearchableFrom returns when automatic searching may start for movie. A zero
// time with known=true means it may search now; known=false means TMDb has not
// given enough dates to tell yet.
func SearchableFrom(movie *Movie, delay time.Duration) (time.Time, bool) {
	inCinemas := movie.InCinemasAt
	if inCinemas.IsZero() {
		inCinemas = movie.ReleaseAt
	}
	switch NormalizeMinimumAvailability(movie.MinimumAvailability) {
	case AvailabilityAnnounced:
		return time.Time{}, true
	case AvailabilityInCinemas:
		if !inCinemas.IsZero() {
			return inCinemas.Add(delay), true
		}
	default:
		home := movie.DigitalReleaseAt
		if home.IsZero() || !movie.PhysicalReleaseAt.IsZero() && movie.PhysicalReleaseAt.Before(home) {
			home = movie.PhysicalReleaseAt
		}
		if !home.IsZero() {
			return home.Add(delay), true
		}
		if !inCinemas.IsZero() {
			return inCinemas.Add(assumedHomeReleaseAfterCinemas + delay), true
		}
	}
	return time.Time{}, movie.IsAvailable
}

// ErrInvalidAvailability marks a minimum availability or delay outside the accepted values.
var ErrInvalidAvailability = errors.New("invalid availability setting")

// availabilityDelayDays treats a missing or out-of-range stored value as no delay.
func availabilityDelayDays(db *sql.DB) (int, error) {
	value, err := settings.NewService(db).Get(settings.KeyMovieAvailabilityDelayDays)
	if err != nil {
		return 0, err
	}
	days, err := strconv.Atoi(value)
	if err != nil || days < 0 || days > MaxAvailabilityDelayDays {
		return 0, nil
	}
	return days, nil
}

func (s *Service) AvailabilityDelayDays() (int, error) {
	return availabilityDelayDays(s.repo.db.DB)
}

// SetAvailabilityDelayDays stores the global delay and moves pending lifecycle
// work, so a shorter delay takes effect without waiting for the old date.
func (s *Service) SetAvailabilityDelayDays(days int) error {
	if days < 0 || days > MaxAvailabilityDelayDays {
		return fmt.Errorf("%w: delay must be 0 to %d days", ErrInvalidAvailability, MaxAvailabilityDelayDays)
	}
	if err := settings.NewService(s.repo.db.DB).Set(settings.KeyMovieAvailabilityDelayDays, strconv.Itoa(days)); err != nil {
		return err
	}
	if s.lifecycle == nil {
		return nil
	}
	return s.lifecycle.rescheduleAllPending()
}

// SetMinimumAvailability returns nil, nil for an unknown movie.
func (s *Service) SetMinimumAvailability(id int, value string) (*Movie, error) {
	if NormalizeMinimumAvailability(value) != value {
		return nil, fmt.Errorf("%w: minimum availability %q", ErrInvalidAvailability, value)
	}
	movie, err := s.repo.Get(id)
	if err != nil || movie == nil {
		return nil, err
	}
	movie.MinimumAvailability = value
	if err := s.repo.Update(movie); err != nil {
		return nil, err
	}
	if s.lifecycle != nil {
		if err := s.lifecycle.reschedulePending(movie); err != nil {
			return nil, fmt.Errorf("reschedule movie %d: %w", id, err)
		}
	}
	return s.Get(id)
}
