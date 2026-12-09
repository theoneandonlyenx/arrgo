package shows

import (
	"errors"
	"sort"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

type DownloadRow struct {
	MediaType        string            `json:"mediaType"`
	Show             *OperationShow    `json:"show"`
	Episode          *OperationEpisode `json:"episode"`
	IntentID         int64             `json:"intentId"`
	State            string            `json:"state"`
	Reason           string            `json:"reason"`
	Version          int               `json:"version"`
	Active           bool              `json:"active"`
	Attempt          *OperationAttempt `json:"attempt,omitempty"`
	Actions          []OperationAction `json:"actions"`
	NextAction       string            `json:"nextAction,omitempty"`
	NextActionAt     string            `json:"nextActionAt,omitempty"`
	AutomationPaused bool              `json:"automationPaused"`
	FinishedAt       string            `json:"finishedAt,omitempty"`
	AttemptID        int64             `json:"attemptId,omitempty"`
	LastActivity     time.Time         `json:"-"`
	FinishedTime     time.Time         `json:"-"`
}

func (s *Service) Downloads(scope string, controlsAvailable bool, downloaderHealth *fulfillment.DownloaderHealth) ([]DownloadRow, error) {
	if scope == "" {
		scope = "active"
	}
	repo := operationRepo(s)
	attempts, err := repo.ListAttemptsWithDownloaderHash()
	if err != nil {
		return nil, err
	}
	latest := map[int64]*fulfillment.DownloadAttempt{}
	for _, attempt := range attempts {
		if attempt == nil {
			continue
		}
		intent, err := repo.GetIntent(attempt.IntentID)
		if err != nil || intent.MediaType != fulfillment.MediaTypeEpisode {
			continue
		}
		if existing := latest[attempt.IntentID]; existing == nil || existing.ID < attempt.ID {
			latest[attempt.IntentID] = attempt
		}
	}
	// An episode that has not reached the downloader still belongs here while it is
	// searching, grabbing or needs the user. Wanted episodes are left out: a show's
	// whole backlog would flood the page.
	intents, err := repo.ListIntents()
	if err != nil {
		return nil, err
	}
	for _, intent := range intents {
		if _, ok := latest[intent.ID]; ok || intent.MediaType != fulfillment.MediaTypeEpisode {
			continue
		}
		switch intent.State {
		case fulfillment.IntentSearching, fulfillment.IntentAttempting, fulfillment.IntentNeedsAttention:
			latest[intent.ID] = nil
		}
	}
	rows := make([]DownloadRow, 0, len(latest))
	for intentID, attempt := range latest {
		row, ok, err := s.downloadRow(repo, intentID, attempt, downloaderHealth, controlsAvailable)
		if err != nil {
			return nil, err
		}
		if ok {
			rows = append(rows, *row)
		}
	}
	switch scope {
	case "active":
		rows = filterDownloadRows(rows, true)
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].LastActivity.Equal(rows[j].LastActivity) {
				return rows[i].AttemptID > rows[j].AttemptID
			}
			return rows[i].LastActivity.After(rows[j].LastActivity)
		})
	case "recent":
		rows = recentDownloadRows(rows, time.Now().Add(-7*24*time.Hour))
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].FinishedTime.Equal(rows[j].FinishedTime) {
				return rows[i].AttemptID > rows[j].AttemptID
			}
			return rows[i].FinishedTime.After(rows[j].FinishedTime)
		})
	case "all":
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].Active != rows[j].Active {
				return rows[i].Active
			}
			if rows[i].Active {
				if rows[i].LastActivity.Equal(rows[j].LastActivity) {
					return rows[i].AttemptID > rows[j].AttemptID
				}
				return rows[i].LastActivity.After(rows[j].LastActivity)
			}
			if rows[i].FinishedTime.Equal(rows[j].FinishedTime) {
				return rows[i].AttemptID > rows[j].AttemptID
			}
			return rows[i].FinishedTime.After(rows[j].FinishedTime)
		})
	default:
		return nil, errors.New("invalid downloads scope")
	}
	return rows, nil
}

func (s *Service) downloadRow(repo *fulfillment.Repository, intentID int64, attempt *fulfillment.DownloadAttempt, health *fulfillment.DownloaderHealth, controlsAvailable bool) (*DownloadRow, bool, error) {
	intent, err := repo.GetIntent(intentID)
	if err != nil {
		if errors.Is(err, fulfillment.ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	showID, season, episode, ok := ParseEpisodeKey(intent.ExternalKey)
	if !ok {
		return nil, false, nil
	}
	show, err := s.repo.GetByTmdbID(showID)
	if err != nil || show == nil {
		return nil, false, err
	}
	ep, err := s.repo.Episode(show.ID, season, episode)
	if err != nil || ep == nil {
		return nil, false, err
	}
	row := &DownloadRow{MediaType: "episode", Show: &OperationShow{ID: show.ID, TmdbID: show.TmdbID, Title: show.Title, Year: show.Year, Poster: show.PosterPath, Status: show.Status, Monitored: show.Monitored}, Episode: &OperationEpisode{Season: season, Episode: episode, Title: ep.Title, AirDate: ep.AirDate, Monitored: ep.Monitored}, IntentID: intent.ID, State: string(intent.State), Reason: intent.Reason, Version: intent.PolicyVersion, Active: episodeIntentInFlight(intent.State) || attempt != nil && episodeAttemptActive(attempt.State)}
	if attempt != nil {
		row.AttemptID = attempt.ID
	}
	paused, err := repo.IsAutomationPaused(intent.ID)
	if err != nil {
		return nil, false, err
	}
	row.AutomationPaused = paused
	if retry, retryErr := repo.GetRetryState(intent.ID); retryErr == nil {
		row.NextAction, row.NextActionAt = retry.NextAction, retry.NextActionAt.Format(operationTimeFormat)
	} else if !errors.Is(retryErr, fulfillment.ErrNotFound) {
		return nil, false, retryErr
	}
	entries, err := repo.ListReservoirByIntent(intent.ID)
	if err != nil {
		return nil, false, err
	}
	titles := make(map[int64]string, len(entries))
	for _, entry := range entries {
		titles[entry.ID] = entry.Title
		if entry.SourceCandidateID != 0 {
			titles[entry.SourceCandidateID] = entry.Title
		}
	}
	row.LastActivity = intent.UpdatedAt
	if attempt != nil {
		row.Attempt, row.LastActivity, err = buildOperationAttempt(repo, attempt, titles)
		if err != nil {
			return nil, false, err
		}
	}
	if health != nil && health.State != "healthy" && row.Attempt != nil {
		row.Attempt.HealthState, row.Attempt.HealthReason = health.State, health.Reason
	}
	candidates := make([]OperationCandidate, 0, len(entries))
	for _, entry := range entries {
		candidates = append(candidates, OperationCandidate{Accepted: entry.Accepted})
	}
	degraded := health != nil && health.State != "healthy"
	row.Actions = operationProjectActions(intent, paused, row.Attempt, candidates, controlsAvailable, degraded)
	if !row.Active && attempt != nil {
		row.FinishedTime = terminalDownloadTime(repo, attempt, row.LastActivity)
		if !row.FinishedTime.IsZero() {
			row.FinishedAt = row.FinishedTime.Format(operationTimeFormat)
		}
	}
	return row, true, nil
}

func episodeIntentInFlight(state fulfillment.IntentState) bool {
	switch state {
	case fulfillment.IntentWanted, fulfillment.IntentSearching, fulfillment.IntentAttempting, fulfillment.IntentNeedsAttention:
		return true
	}
	return false
}

func episodeAttemptActive(state fulfillment.AttemptState) bool {
	switch state {
	case fulfillment.AttemptPending, fulfillment.AttemptQueued, fulfillment.AttemptActive, fulfillment.AttemptAwaitingVerification, fulfillment.AttemptVerifying:
		return true
	}
	return false
}

func buildOperationAttempt(repo *fulfillment.Repository, attempt *fulfillment.DownloadAttempt, titles map[int64]string) (*OperationAttempt, time.Time, error) {
	projection := &OperationAttempt{Number: attempt.AttemptNumber, State: string(attempt.State), Reason: attempt.Reason, Progress: attempt.Progress, Release: titles[attempt.CandidateID]}
	if health, err := repo.GetAttemptHealth(attempt.ID); err == nil {
		projection.HealthState, projection.HealthReason = health.State, health.Reason
	} else if !errors.Is(err, fulfillment.ErrNotFound) {
		return nil, time.Time{}, err
	}
	observation, err := repo.GetAttemptObservation(attempt.ID)
	if errors.Is(err, fulfillment.ErrNotFound) {
		return projection, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	torrent := observation.Torrent
	if projection.Release == "" {
		projection.Release = torrent.Name
	}
	projection.DownloadState = string(torrent.State)
	projection.Speed, projection.UploadSpeed, projection.ETA = torrent.Speed, torrent.UploadSpeed, torrent.ETA
	projection.SizeBytes, projection.AmountLeft = torrent.Size, torrent.AmountLeft
	projection.Seeds, projection.Peers = torrent.ConnectedSeeds, torrent.ConnectedPeers
	projection.SwarmSeeds, projection.SwarmPeers, projection.Ratio = torrent.SwarmSeeds, torrent.SwarmPeers, torrent.Ratio
	projection.ObservedAt = observation.ObservedAt.Format(operationTimeFormat)
	return projection, observation.ObservedAt, nil
}

func filterDownloadRows(rows []DownloadRow, active bool) []DownloadRow {
	out := rows[:0]
	for _, row := range rows {
		if row.Active == active {
			out = append(out, row)
		}
	}
	return out
}

func recentDownloadRows(rows []DownloadRow, since time.Time) []DownloadRow {
	out := rows[:0]
	for _, row := range rows {
		if !row.Active && row.FinishedTime.After(since) {
			out = append(out, row)
		}
	}
	return out
}

func terminalDownloadTime(repo *fulfillment.Repository, attempt *fulfillment.DownloadAttempt, fallback time.Time) time.Time {
	transitions, err := repo.ListTransitionsByEntity(fulfillment.EntityAttempt, attempt.ID)
	if err != nil || len(transitions) == 0 {
		return fallback
	}
	return transitions[len(transitions)-1].CreatedAt
}
