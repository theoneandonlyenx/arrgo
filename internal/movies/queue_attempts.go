package movies

import (
	"errors"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// QueueAttempt is one live (non-terminal) download attempt of a movie, as the
// Radarr-compatible queue reports it.
type QueueAttempt struct {
	Attempt *fulfillment.DownloadAttempt
	Movie   *Movie
	Release string
	Indexer string
}

// QueueAttempts lists the durable live attempts that hold a downloader hash,
// oldest first. Movies whose file is already imported are omitted.
func (s *Service) QueueAttempts() ([]QueueAttempt, error) {
	if s.lifecycle == nil || s.lifecycle.fulfillmentRepo == nil {
		return nil, nil
	}
	repo := s.lifecycle.fulfillmentRepo
	attempts, err := repo.ListAttemptsWithDownloaderHash()
	if err != nil {
		return nil, err
	}
	var out []QueueAttempt
	for _, attempt := range attempts {
		if fulfillment.IsTerminal(attempt.State.State()) {
			continue
		}
		movie, err := s.repo.GetByFulfillmentIntentID(attempt.IntentID)
		if err != nil || movie == nil {
			continue
		}
		if full, err := s.Get(movie.ID); err == nil && full != nil && full.HasFile {
			continue
		}
		release, indexer, err := repo.AttemptRelease(attempt)
		if err != nil {
			return nil, err
		}
		out = append(out, QueueAttempt{Attempt: attempt, Movie: movie, Release: release, Indexer: indexer})
	}
	return out, nil
}

// AttemptMovie resolves any attempt (live or finished) to its movie; it returns
// nil, nil when the attempt does not exist or does not belong to a movie.
func (s *Service) AttemptMovie(attemptID int64) (*fulfillment.DownloadAttempt, *Movie, error) {
	if s.lifecycle == nil || s.lifecycle.fulfillmentRepo == nil {
		return nil, nil, nil
	}
	attempt, err := s.lifecycle.fulfillmentRepo.GetAttempt(attemptID)
	if errors.Is(err, fulfillment.ErrNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	movie, err := s.repo.GetByFulfillmentIntentID(attempt.IntentID)
	if err != nil || movie == nil {
		return nil, nil, err
	}
	return attempt, movie, nil
}
