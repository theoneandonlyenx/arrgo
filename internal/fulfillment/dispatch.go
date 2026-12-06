package fulfillment

import (
	"context"
	"database/sql"
	"fmt"
)

// DispatchCandidateSelector routes candidate selection to the movie or episode
// policy by the intent's media type.
type DispatchCandidateSelector struct {
	repo    *Repository
	movie   CandidateSelector
	episode CandidateSelector
}

func NewDispatchCandidateSelector(repo *Repository, movie, episode CandidateSelector) *DispatchCandidateSelector {
	return &DispatchCandidateSelector{repo: repo, movie: movie, episode: episode}
}

func (d *DispatchCandidateSelector) SelectCandidate(intentID int64, entry *CandidateReservoirEntry, actor Actor, idempotencyKey string) (*DownloadAttempt, error) {
	intent, err := d.repo.GetIntent(intentID)
	if err != nil {
		return nil, err
	}
	if intent == nil {
		return nil, fmt.Errorf("dispatch selector: intent %d not found", intentID)
	}
	switch intent.MediaType {
	case MediaTypeMovie:
		if d.movie == nil {
			return nil, fmt.Errorf("dispatch selector: no movie controller installed")
		}
		return d.movie.SelectCandidate(intentID, entry, actor, idempotencyKey)
	case MediaTypeEpisode:
		if d.episode == nil {
			return nil, fmt.Errorf("dispatch selector: no episode controller installed")
		}
		return d.episode.SelectCandidate(intentID, entry, actor, idempotencyKey)
	default:
		return nil, fmt.Errorf("dispatch selector: unsupported media type %q", intent.MediaType)
	}
}

// DispatchImportCommitter routes import projections to the movie or shows
// committer by the committing intent's media type.
type DispatchImportCommitter struct {
	repo    *Repository
	movie   ImportCommitter
	episode ImportCommitter
}

func NewDispatchImportCommitter(repo *Repository, movie, episode ImportCommitter) *DispatchImportCommitter {
	return &DispatchImportCommitter{repo: repo, movie: movie, episode: episode}
}

func (c *DispatchImportCommitter) CommitImportedMedia(ctx context.Context, tx *sql.Tx, file *ImportedMediaFile) error {
	if file == nil {
		return fmt.Errorf("dispatch committer requires imported media")
	}
	intent, err := c.repo.GetIntent(file.IntentID)
	if err != nil {
		return err
	}
	switch intent.MediaType {
	case MediaTypeMovie:
		if c.movie == nil {
			return nil
		}
		return c.movie.CommitImportedMedia(ctx, tx, file)
	case MediaTypeEpisode:
		if c.episode == nil {
			return nil
		}
		return c.episode.CommitImportedMedia(ctx, tx, file)
	default:
		return fmt.Errorf("dispatch committer: unsupported media type %q", intent.MediaType)
	}
}

// DispatchImportPreflight routes preflight validation by the attempt's intent
// media type.
type DispatchImportPreflight struct {
	repo    *Repository
	movie   ImportPreflight
	episode ImportPreflight
}

func NewDispatchImportPreflight(repo *Repository, movie, episode ImportPreflight) *DispatchImportPreflight {
	return &DispatchImportPreflight{repo: repo, movie: movie, episode: episode}
}

func (c *DispatchImportPreflight) ValidateImport(ctx context.Context, attemptID int64) error {
	attempt, err := c.repo.GetAttempt(attemptID)
	if err != nil {
		return err
	}
	intent, err := c.repo.GetIntent(attempt.IntentID)
	if err != nil {
		return err
	}
	switch intent.MediaType {
	case MediaTypeMovie:
		if c.movie == nil {
			return nil
		}
		return c.movie.ValidateImport(ctx, attemptID)
	case MediaTypeEpisode:
		if c.episode == nil {
			return nil
		}
		return c.episode.ValidateImport(ctx, attemptID)
	default:
		return fmt.Errorf("dispatch preflight: unsupported media type %q", intent.MediaType)
	}
}
