package shows

import (
	"errors"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// QueueAttempt is one live (non-terminal) download attempt of a single episode,
// as the Sonarr-compatible queue reports it. A season pack is one attempt per
// episode intent.
type QueueAttempt struct {
	Attempt *fulfillment.DownloadAttempt
	Show    *Show
	Episode *Episode
	Release string
	Indexer string
	Intent  *fulfillment.Intent
}

func (s *Service) queueAttempt(repo *fulfillment.Repository, attempt *fulfillment.DownloadAttempt) (*QueueAttempt, error) {
	intent, err := repo.GetIntent(attempt.IntentID)
	if err != nil {
		if errors.Is(err, fulfillment.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	tmdbID, season, number, ok := ParseEpisodeKey(intent.ExternalKey)
	if !ok || intent.MediaType != fulfillment.MediaTypeEpisode {
		return nil, nil
	}
	show, err := s.repo.GetByTmdbID(tmdbID)
	if err != nil || show == nil {
		return nil, err
	}
	episode, err := s.repo.Episode(show.ID, season, number)
	if err != nil || episode == nil {
		return nil, err
	}
	release, indexer, err := repo.AttemptRelease(attempt)
	if err != nil {
		return nil, err
	}
	return &QueueAttempt{Attempt: attempt, Show: show, Episode: episode, Release: release, Indexer: indexer, Intent: intent}, nil
}

// QueueAttempts lists the live episode attempts that hold a downloader hash,
// oldest first. Episodes whose intent is already fulfilled are omitted.
func (s *Service) QueueAttempts() ([]QueueAttempt, error) {
	repo := operationRepo(s)
	attempts, err := repo.ListAttemptsWithDownloaderHash()
	if err != nil {
		return nil, err
	}
	var out []QueueAttempt
	for _, attempt := range attempts {
		if fulfillment.IsTerminal(attempt.State.State()) {
			continue
		}
		item, err := s.queueAttempt(repo, attempt)
		if err != nil {
			return nil, err
		}
		if item == nil || item.Intent.State == fulfillment.IntentFulfilled {
			continue
		}
		out = append(out, *item)
	}
	return out, nil
}

// AttemptEpisode resolves any attempt (live or finished) to its episode; it
// returns nil when the attempt does not exist or is not an episode attempt.
func (s *Service) AttemptEpisode(attemptID int64) (*QueueAttempt, error) {
	repo := operationRepo(s)
	attempt, err := repo.GetAttempt(attemptID)
	if errors.Is(err, fulfillment.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.queueAttempt(repo, attempt)
}
