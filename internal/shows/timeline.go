package shows

import (
	"errors"
	"fmt"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// ShowTimeline holds every episode with a durable fulfillment intent; episodes with no activity are omitted.
type ShowTimeline struct {
	ShowID   int               `json:"showId"`
	Episodes []EpisodeTimeline `json:"episodes"`
}

type EpisodeTimeline struct {
	Season      int                               `json:"season"`
	Episode     int                               `json:"episode"`
	IntentID    int64                             `json:"intentId,omitempty"`
	Searches    []*fulfillment.SearchQueryAttempt `json:"searches"`
	Attempts    []*fulfillment.DownloadAttempt    `json:"attempts"`
	Imports     []*fulfillment.ImportedMediaFile  `json:"imports"`
	Transitions []OperationEvent                  `json:"transitions"`
	Versions    []*EpisodeQualityVersion          `json:"versions"`
	RetryNext   string                            `json:"retryNext,omitempty"`
}

// Timeline returns nil for a missing show.
func (s *Service) Timeline(showID int) (*ShowTimeline, error) {
	show, err := s.repo.Get(showID)
	if err != nil {
		return nil, err
	}
	if show == nil {
		return nil, nil
	}
	episodes, err := s.repo.Episodes(showID)
	if err != nil {
		return nil, err
	}

	repo := operationRepo(s)
	allImports, err := repo.ListImportedMediaFiles()
	if err != nil {
		return nil, err
	}
	importsByIntent := make(map[int64][]*fulfillment.ImportedMediaFile, len(allImports))
	for _, file := range allImports {
		importsByIntent[file.IntentID] = append(importsByIntent[file.IntentID], file)
	}

	result := &ShowTimeline{ShowID: showID, Episodes: []EpisodeTimeline{}}
	for i := range episodes {
		ep := episodes[i]
		intent, err := operationEpisodeIntent(repo, show.TmdbID, ep.SeasonNumber, ep.EpisodeNumber)
		if err != nil {
			return nil, err
		}
		if intent == nil {
			continue
		}

		searches, err := repo.ListQueryAttemptsByIntent(intent.ID)
		if err != nil {
			return nil, err
		}
		attempts, err := repo.ListAttemptsByIntent(intent.ID)
		if err != nil {
			return nil, err
		}
		transitions, err := repo.ListTransitionsByEntity(fulfillment.EntityIntent, intent.ID)
		if err != nil {
			return nil, err
		}
		for _, attempt := range attempts {
			history, err := repo.ListTransitionsByEntity(fulfillment.EntityAttempt, attempt.ID)
			if err != nil {
				return nil, err
			}
			transitions = append(transitions, history...)
		}
		versions, err := s.repo.ListEpisodeQualityVersions(intent.ID)
		if err != nil {
			return nil, err
		}

		row := EpisodeTimeline{
			Season:   ep.SeasonNumber,
			Episode:  ep.EpisodeNumber,
			IntentID: intent.ID,
			Searches: searches,
			Attempts: attempts,
			Imports:  importsByIntent[intent.ID],
			Versions: versions,
		}
		for _, tr := range transitions {
			row.Transitions = append(row.Transitions, OperationEvent{State: string(tr.ToState), Reason: tr.Reason, OccurredAt: tr.CreatedAt.Format(operationTimeFormat)})
		}
		if retry, retryErr := repo.GetRetryState(intent.ID); retryErr == nil {
			row.RetryNext = fmt.Sprintf("%s at %s", retry.NextAction, retry.NextActionAt.Format(operationTimeFormat))
		} else if !errors.Is(retryErr, fulfillment.ErrNotFound) {
			return nil, retryErr
		}
		result.Episodes = append(result.Episodes, row)
	}
	return result, nil
}
