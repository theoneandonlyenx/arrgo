package movies

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

type DownloadRow struct {
	Movie            *OperationMovie   `json:"movie"`
	IntentID         int64             `json:"intentId"`
	State            string            `json:"state"`
	Reason           string            `json:"reason"`
	Version          int               `json:"version"`
	NextAction       string            `json:"nextAction,omitempty"`
	NextActionAt     string            `json:"nextActionAt,omitempty"`
	AutomationPaused bool              `json:"automationPaused"`
	Attempt          *OperationAttempt `json:"attempt,omitempty"`
	Actions          []OperationAction `json:"actions"`
	Active           bool              `json:"active"`
	FinishedAt       string            `json:"finishedAt,omitempty"`

	PredictedRemainingSeconds int64                    `json:"predictedRemainingSeconds,omitempty"`
	SwitchDecisions           []DownloadSwitchDecision `json:"switchDecisions,omitempty"`

	attemptID    int64
	lastActivity time.Time
	finishedTime time.Time
}

func (r DownloadRow) DownloadOrder() (active bool, activity, finished time.Time, attemptID int64) {
	return r.Active, r.lastActivity, r.finishedTime, r.attemptID
}

// Downloads is a read-only projection with one row per movie; orphaned intents never surface.
// scope is "active", "recent" (finished within 7 days) or "all".
func (s *Service) Downloads(scope string, controlsAvailable bool, downloaderHealth *fulfillment.DownloaderHealth) ([]DownloadRow, error) {
	if scope == "" {
		scope = "active"
	}
	repo := fulfillment.NewRepository(s.repo.db.DB)
	attempts, err := repo.ListAttemptsWithDownloaderHash()
	if err != nil {
		return nil, err
	}

	latest := map[int64]*fulfillment.DownloadAttempt{}
	var order []int64
	for _, attempt := range attempts {
		if existing, ok := latest[attempt.IntentID]; ok && existing.ID >= attempt.ID {
			continue
		}
		if _, ok := latest[attempt.IntentID]; !ok {
			order = append(order, attempt.IntentID)
		}
		latest[attempt.IntentID] = attempt
	}

	// A request that has not reached the downloader yet still belongs here: it is
	// searching, waiting for a retry, or needs the user (push links to these pages).
	waiting, err := s.awaitingDownload(repo, latest)
	if err != nil {
		return nil, err
	}
	for _, intentID := range waiting {
		order = append(order, intentID)
		latest[intentID] = nil
	}

	rows := make([]DownloadRow, 0, len(order))
	for _, intentID := range order {
		row, ok, err := s.downloadRow(repo, intentID, latest[intentID], controlsAvailable, downloaderHealth)
		if err != nil {
			return nil, err
		}
		if ok {
			rows = append(rows, *row)
		}
	}

	switch scope {
	case "active":
		rows = filterRows(rows, true)
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].lastActivity.Equal(rows[j].lastActivity) {
				return rows[i].attemptID > rows[j].attemptID
			}
			return rows[i].lastActivity.After(rows[j].lastActivity)
		})
	case "recent":
		rows = recentRows(rows, time.Now().Add(-7*24*time.Hour))
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].finishedTime.After(rows[j].finishedTime) })
	case "all":
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].Active != rows[j].Active {
				return rows[i].Active
			}
			if rows[i].Active {
				if rows[i].lastActivity.Equal(rows[j].lastActivity) {
					return rows[i].attemptID > rows[j].attemptID
				}
				return rows[i].lastActivity.After(rows[j].lastActivity)
			}
			return rows[i].finishedTime.After(rows[j].finishedTime)
		})
	default:
		return nil, fmt.Errorf("invalid downloads scope %q", scope)
	}
	return rows, nil
}

// awaitingDownload lists movie intents with no downloader attempt that ArrGo is
// working on now: searching, grabbing, needing the user, or wanted and already
// released. A wanted movie still waiting for its release date is left out.
func (s *Service) awaitingDownload(repo *fulfillment.Repository, seen map[int64]*fulfillment.DownloadAttempt) ([]int64, error) {
	intents, err := repo.ListIntents()
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, intent := range intents {
		if intent.MediaType != fulfillment.MediaTypeMovie {
			continue
		}
		if _, ok := seen[intent.ID]; ok {
			continue
		}
		switch intent.State {
		case fulfillment.IntentSearching, fulfillment.IntentAttempting, fulfillment.IntentNeedsAttention:
			out = append(out, intent.ID)
		case fulfillment.IntentWanted:
			movie, err := s.repo.GetByFulfillmentIntentID(intent.ID)
			if err != nil {
				return nil, err
			}
			if movie == nil || !movie.Monitored {
				continue
			}
			from, known := SearchableFrom(movie, 0)
			now := time.Now()
			if s.lifecycle != nil {
				if from, known, err = s.lifecycle.searchableFrom(movie); err != nil {
					return nil, err
				}
				now = s.lifecycle.clock.Now()
			}
			if known && !from.After(now) {
				out = append(out, intent.ID)
			}
		}
	}
	return out, nil
}

func (s *Service) downloadRow(repo *fulfillment.Repository, intentID int64, attempt *fulfillment.DownloadAttempt, controlsAvailable bool, downloaderHealth *fulfillment.DownloaderHealth) (*DownloadRow, bool, error) {
	movie, err := s.repo.GetByFulfillmentIntentID(intentID)
	if err != nil {
		return nil, false, err
	}
	if movie == nil {
		return nil, false, nil
	}
	intent, err := repo.GetIntent(intentID)
	if err != nil {
		if errors.Is(err, fulfillment.ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	row := &DownloadRow{
		Movie:    &OperationMovie{ID: movie.ID, Title: movie.Title, Year: movie.Year, PosterPath: movie.PosterPath, Overview: movie.Overview, Status: movie.Status, Monitored: movie.Monitored, HasFile: movie.HasFile, Available: movie.IsAvailable},
		IntentID: intent.ID,
		State:    string(intent.State),
		Reason:   intent.Reason,
		Version:  intent.PolicyVersion,
		Active:   intentInFlight(intent.State) || attempt != nil && attemptActive(attempt.State),
		Actions:  []OperationAction{},
	}
	if attempt != nil {
		row.attemptID = attempt.ID
	}
	paused, err := repo.IsAutomationPaused(intent.ID)
	if err != nil {
		return nil, false, err
	}
	row.AutomationPaused = paused
	if retry, retryErr := repo.GetRetryState(intent.ID); retryErr == nil {
		row.NextAction, row.NextActionAt = retry.NextAction, retry.NextActionAt.Format(timeFormat)
	} else if !errors.Is(retryErr, fulfillment.ErrNotFound) {
		return nil, false, retryErr
	}

	entries, err := repo.ListReservoirByIntent(intent.ID)
	if err != nil {
		return nil, false, err
	}
	candidates := make([]OperationCandidate, 0, len(entries))
	for _, entry := range entries {
		candidates = append(candidates, OperationCandidate{Accepted: entry.Accepted})
	}
	if err := decorateCandidateAvailability(repo, intent.ID, entries, attempt, row); err != nil {
		return nil, false, err
	}
	row.lastActivity = intent.UpdatedAt
	if attempt != nil {
		row.Attempt, row.lastActivity, err = buildOperationAttempt(repo, attempt, reservoirEntryTitles(entries))
		if err != nil {
			return nil, false, err
		}
	}
	degraded := downloaderHealth != nil && downloaderHealth.State != "healthy"
	row.Actions = projectActions(intent, paused, row.Attempt, candidates, controlsAvailable, degraded)

	if !row.Active && attempt != nil {
		row.finishedTime = terminalTime(repo, attempt, row.lastActivity)
		if !row.finishedTime.IsZero() {
			row.FinishedAt = row.finishedTime.Format(timeFormat)
		}
	}
	return row, true, nil
}

func decorateCandidateAvailability(repo *fulfillment.Repository, intentID int64, entries []*fulfillment.CandidateReservoirEntry, attempt *fulfillment.DownloadAttempt, row *DownloadRow) error {
	rankings, err := repo.ListCandidateDownloadRankings(intentID)
	if err != nil {
		return err
	}
	titles := make(map[string]string, len(entries))
	byHash := make(map[string]*fulfillment.CandidateDownloadRanking, len(rankings))
	for _, entry := range entries {
		if entry == nil {
			continue
		}
		hash := canonicalHashKey(entry.InfoHash)
		titles[hash] = entry.Title
	}
	for _, ranking := range rankings {
		if ranking == nil {
			continue
		}
		byHash[canonicalHashKey(ranking.CanonicalHash)] = ranking
	}
	if attempt != nil {
		if ranking := byHash[canonicalHashKey(attempt.InfoHash)]; ranking != nil && ranking.PredictedRemainingSeconds > 0 {
			row.PredictedRemainingSeconds = ranking.PredictedRemainingSeconds
		}
	}
	decisions, err := repo.ListCandidateSwitchDecisions(intentID)
	if err != nil {
		return err
	}
	row.SwitchDecisions = make([]DownloadSwitchDecision, 0, len(decisions))
	for _, d := range decisions {
		if d == nil {
			continue
		}
		row.SwitchDecisions = append(row.SwitchDecisions, DownloadSwitchDecision{
			Kind:            string(d.DecisionKind),
			FromRelease:     titles[canonicalHashKey(d.FromHash)],
			ToRelease:       titles[canonicalHashKey(d.ToHash)],
			FromScore:       d.FromScore,
			ToScore:         d.ToScore,
			Margin:          d.Margin,
			Reason:          d.Reason,
			ActivationState: d.ActivationState,
			OccurredAt:      d.CreatedAt.Format(timeFormat),
		})
	}
	return nil
}

func intentInFlight(state fulfillment.IntentState) bool {
	switch state {
	case fulfillment.IntentWanted, fulfillment.IntentSearching, fulfillment.IntentAttempting, fulfillment.IntentNeedsAttention:
		return true
	}
	return false
}

func attemptActive(state fulfillment.AttemptState) bool {
	switch state {
	case fulfillment.AttemptPending, fulfillment.AttemptQueued, fulfillment.AttemptActive, fulfillment.AttemptAwaitingVerification, fulfillment.AttemptVerifying:
		return true
	}
	return false
}

func terminalTime(repo *fulfillment.Repository, attempt *fulfillment.DownloadAttempt, fallback time.Time) time.Time {
	transitions, err := repo.ListTransitionsByEntity(fulfillment.EntityAttempt, attempt.ID)
	if err != nil || len(transitions) == 0 {
		return fallback
	}
	return transitions[len(transitions)-1].CreatedAt
}

func filterRows(rows []DownloadRow, active bool) []DownloadRow {
	out := rows[:0]
	for _, row := range rows {
		if row.Active == active {
			out = append(out, row)
		}
	}
	return out
}

func recentRows(rows []DownloadRow, cutoff time.Time) []DownloadRow {
	out := rows[:0]
	for _, row := range rows {
		if !row.Active && !row.finishedTime.IsZero() && row.finishedTime.After(cutoff) {
			out = append(out, row)
		}
	}
	return out
}
