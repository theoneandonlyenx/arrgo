package shows

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

// EpisodeOperations composes durable fulfillment facts for one episode intent without contacting external systems.
type EpisodeOperations struct {
	Show             *OperationShow        `json:"show"`
	Episode          *OperationEpisode     `json:"episode"`
	State            string                `json:"state"`
	Reason           string                `json:"reason"`
	Version          int                   `json:"version,omitempty"`
	NextAction       string                `json:"nextAction,omitempty"`
	NextActionAt     string                `json:"nextActionAt,omitempty"`
	AutomationPaused bool                  `json:"automationPaused"`
	Attempt          *OperationAttempt     `json:"attempt,omitempty"`
	Candidates       []OperationCandidate  `json:"candidates"`
	Timeline         []OperationEvent      `json:"timeline"`
	Quality          OperationQuality      `json:"quality"`
	Degradation      *OperationDegradation `json:"degradation,omitempty"`
	Actions          []OperationAction     `json:"actions"`
	intentID         int64
	attemptID        int64
	candidateIDs     map[int]int64
}

// OperationShow is the show identity carried by an episode operation. It
// deliberately omits fulfillment and downloader identifiers.
type OperationShow struct {
	ID        int    `json:"id"`
	TmdbID    int    `json:"tmdbId"`
	Title     string `json:"title"`
	Year      int    `json:"year"`
	Poster    string `json:"posterPath,omitempty"`
	Status    string `json:"status,omitempty"`
	Monitored bool   `json:"monitored"`
}

type OperationEpisode struct {
	Season         int    `json:"season"`
	Episode        int    `json:"episode"`
	Title          string `json:"title,omitempty"`
	AirDate        string `json:"airDate,omitempty"`
	Monitored      bool   `json:"monitored"`
	Status         string `json:"status"`
	CurrentQuality string `json:"currentQuality,omitempty"`
}

type ShowOperations struct {
	Show        *OperationShow        `json:"show"`
	Episodes    []EpisodeOperationRow `json:"episodes"`
	Timeline    []OperationEvent      `json:"timeline"`
	Degradation *OperationDegradation `json:"degradation,omitempty"`
	Actions     []OperationAction     `json:"actions"`
}

type EpisodeOperationRow struct {
	OperationEpisode
	State      string `json:"state"`
	Reason     string `json:"reason"`
	HasAttempt bool   `json:"hasAttempt"`
	LastError  string `json:"lastError,omitempty"`
}

type OperationAttempt struct {
	Number        int     `json:"number"`
	State         string  `json:"state"`
	Reason        string  `json:"reason"`
	Progress      float64 `json:"progress"`
	HealthState   string  `json:"healthState,omitempty"`
	HealthReason  string  `json:"healthReason,omitempty"`
	Release       string  `json:"release,omitempty"`
	DownloadState string  `json:"downloadState,omitempty"`
	Speed         int64   `json:"speed,omitempty"`
	UploadSpeed   int64   `json:"uploadSpeed,omitempty"`
	ETA           int64   `json:"eta,omitempty"`
	SizeBytes     int64   `json:"sizeBytes,omitempty"`
	AmountLeft    int64   `json:"amountLeft,omitempty"`
	Seeds         int     `json:"seeds,omitempty"`
	Peers         int     `json:"peers,omitempty"`
	SwarmSeeds    int     `json:"swarmSeeds,omitempty"`
	SwarmPeers    int     `json:"swarmPeers,omitempty"`
	Ratio         float64 `json:"ratio,omitempty"`
	ObservedAt    string  `json:"observedAt,omitempty"`
}

type OperationCandidate struct {
	Rank       int                       `json:"rank"`
	Title      string                    `json:"title"`
	Score      float64                   `json:"score"`
	Accepted   bool                      `json:"accepted"`
	Reason     string                    `json:"reason,omitempty"`
	Selectable bool                      `json:"selectable"`
	Components []OperationScoreComponent `json:"components,omitempty"`
}

type OperationScoreComponent struct {
	Name   string  `json:"name"`
	Score  float64 `json:"score"`
	Detail string  `json:"detail"`
}

type OperationEvent struct {
	State      string `json:"state"`
	Reason     string `json:"reason"`
	OccurredAt string `json:"occurredAt"`
}

type OperationQuality struct {
	Profile     string `json:"profile,omitempty"`
	Explanation string `json:"explanation,omitempty"`
}

type OperationDegradation struct {
	System string `json:"system"`
	Reason string `json:"reason"`
}

type OperationAction struct {
	Name           string `json:"name"`
	Label          string `json:"label"`
	Enabled        bool   `json:"enabled"`
	DisabledReason string `json:"disabledReason,omitempty"`
}

// OperationCommand is a server-only command assembled from a current projection.
type OperationCommand struct {
	Action      fulfillment.InterventionAction
	IntentID    int64
	AttemptID   int64
	CandidateID int64
}

const operationTimeFormat = "2006-01-02T15:04:05Z07:00"

// episodeExternalKey is the fulfillment intent key for one episode,
// tmdb:<showTmdbID>:s<season>e<episode>.
func episodeExternalKey(tmdbID, season, episode int) string {
	return fmt.Sprintf("tmdb:%d:s%de%d", tmdbID, season, episode)
}

func operationRepo(s *Service) *fulfillment.Repository {
	return fulfillment.NewRepository(s.repo.db.DB)
}

// operationEpisodeIntent looks up an episode's fulfillment intent by external
// key, treating a missing intent as nil rather than ErrNotFound.
func operationEpisodeIntent(repo *fulfillment.Repository, showTmdbID, season, episode int) (*fulfillment.Intent, error) {
	intent, err := repo.GetIntentByExternalKey(fulfillment.MediaTypeEpisode, episodeExternalKey(showTmdbID, season, episode))
	if errors.Is(err, fulfillment.ErrNotFound) {
		return nil, nil
	}
	return intent, err
}

// EpisodeOperations composes the per-episode projection for the given episode
// of a show. A show or episode that does not exist returns nil. An episode
// with no durable fulfillment intent projects a not_requested baseline.
func (s *Service) EpisodeOperations(showID, season, episode int, controlsAvailable bool, downloaderHealth *fulfillment.DownloaderHealth) (*EpisodeOperations, error) {
	show, err := s.repo.Get(showID)
	if err != nil {
		return nil, err
	}
	if show == nil {
		return nil, nil
	}
	ep, err := s.repo.Episode(showID, season, episode)
	if err != nil {
		return nil, err
	}
	if ep == nil {
		return nil, nil
	}

	result := &EpisodeOperations{
		Show: &OperationShow{
			ID:        show.ID,
			TmdbID:    show.TmdbID,
			Title:     show.Title,
			Year:      show.Year,
			Poster:    show.PosterPath,
			Status:    show.Status,
			Monitored: show.Monitored,
		},
		Episode: &OperationEpisode{
			Season:    season,
			Episode:   episode,
			Title:     ep.Title,
			AirDate:   ep.AirDate,
			Monitored: ep.Monitored,
			Status:    "not_requested",
		},
		State:        "not_requested",
		Reason:       "No durable fulfillment request exists for this episode.",
		Candidates:   []OperationCandidate{},
		Timeline:     []OperationEvent{},
		Actions:      []OperationAction{},
		Quality:      OperationQuality{Profile: s.operationProfileName(show.QualityProfileID)},
		candidateIDs: map[int]int64{},
	}

	repo := operationRepo(s)
	intent, err := operationEpisodeIntent(repo, show.TmdbID, season, episode)
	if err != nil {
		return nil, err
	}
	if intent == nil {
		return result, nil
	}

	result.intentID = intent.ID
	result.State, result.Reason, result.Version = string(intent.State), intent.Reason, intent.PolicyVersion
	result.Episode.Status = string(intent.State)

	paused, err := repo.IsAutomationPaused(intent.ID)
	if err != nil {
		return nil, err
	}
	result.AutomationPaused = paused

	if retry, retryErr := repo.GetRetryState(intent.ID); retryErr == nil {
		result.NextAction = retry.NextAction
		result.NextActionAt = retry.NextActionAt.Format(operationTimeFormat)
	} else if !errors.Is(retryErr, fulfillment.ErrNotFound) {
		return nil, retryErr
	}

	var attempt *fulfillment.DownloadAttempt
	attempts, err := repo.ListAttemptsByIntent(intent.ID)
	if err != nil {
		return nil, err
	}
	if len(attempts) > 0 {
		attempt = attempts[len(attempts)-1]
		result.attemptID = attempt.ID
	}

	entries, err := repo.ListReservoirByIntent(intent.ID)
	if err != nil {
		return nil, err
	}
	candidateTitles := operationReservoirEntryTitles(entries)
	for _, entry := range entries {
		result.Candidates = append(result.Candidates, OperationCandidate{
			Rank:       entry.Rank,
			Title:      entry.Title,
			Score:      entry.Score,
			Accepted:   entry.Accepted,
			Reason:     entry.RejectReason,
			Components: operationDecodeScoreComponents(entry.PolicyEvidence),
		})
		result.candidateIDs[entry.Rank] = entry.ID
	}

	if attempt != nil {
		result.Attempt, _, err = operationBuildAttempt(repo, attempt, candidateTitles)
		if err != nil {
			return nil, err
		}
	}

	if version, vErr := s.repo.CurrentEpisodeQualityVersion(intent.ID); vErr == nil && version != nil {
		if name := s.operationQualityName(version.QualityID); name != "" {
			result.Episode.CurrentQuality = name
			if result.Quality.Profile != "" {
				result.Episode.CurrentQuality += " (" + result.Quality.Profile + ")"
			}
		}
	}

	timeline, err := s.episodeTimelineEvents(repo, intent)
	if err != nil {
		return nil, err
	}
	result.Timeline = timeline

	if downloaderHealth != nil && downloaderHealth.State != "healthy" {
		result.Degradation = &OperationDegradation{System: downloaderHealth.Name, Reason: downloaderHealth.Reason}
	}

	result.Actions = operationProjectActions(intent, paused, result.Attempt, result.Candidates, controlsAvailable, result.Degradation != nil)
	for i := range result.Candidates {
		result.Candidates[i].Selectable = result.Candidates[i].Accepted && operationActionEnabled(result.Actions, "choose_candidate")
	}
	return result, nil
}

// ShowOperations returns nil for a missing show.
func (s *Service) ShowOperations(showID int, controlsAvailable bool, downloaderHealth *fulfillment.DownloaderHealth) (*ShowOperations, error) {
	show, err := s.repo.Get(showID)
	if err != nil {
		return nil, err
	}
	if show == nil {
		return nil, nil
	}

	result := &ShowOperations{
		Show: &OperationShow{
			ID:        show.ID,
			TmdbID:    show.TmdbID,
			Title:     show.Title,
			Year:      show.Year,
			Poster:    show.PosterPath,
			Status:    show.Status,
			Monitored: show.Monitored,
		},
		Episodes: []EpisodeOperationRow{},
		Timeline: []OperationEvent{},
	}

	episodes, err := s.repo.Episodes(showID)
	if err != nil {
		return nil, err
	}
	repo := operationRepo(s)
	for i := range episodes {
		ep := episodes[i]
		intent, err := operationEpisodeIntent(repo, show.TmdbID, ep.SeasonNumber, ep.EpisodeNumber)
		if err != nil {
			return nil, err
		}
		if intent == nil {
			continue
		}
		row := EpisodeOperationRow{
			OperationEpisode: OperationEpisode{
				Season:    ep.SeasonNumber,
				Episode:   ep.EpisodeNumber,
				Title:     ep.Title,
				AirDate:   ep.AirDate,
				Monitored: ep.Monitored,
				Status:    string(intent.State),
			},
			State:  string(intent.State),
			Reason: intent.Reason,
		}
		attempts, err := repo.ListAttemptsByIntent(intent.ID)
		if err != nil {
			return nil, err
		}
		row.HasAttempt = len(attempts) > 0
		if retry, retryErr := repo.GetRetryState(intent.ID); retryErr == nil {
			row.LastError = retry.LastError
		} else if !errors.Is(retryErr, fulfillment.ErrNotFound) {
			return nil, retryErr
		}
		if version, vErr := s.repo.CurrentEpisodeQualityVersion(intent.ID); vErr == nil && version != nil {
			if name := s.operationQualityName(version.QualityID); name != "" {
				row.CurrentQuality = name
				if profile := s.operationProfileName(show.QualityProfileID); profile != "" {
					row.CurrentQuality += " (" + profile + ")"
				}
			}
		}
		result.Episodes = append(result.Episodes, row)
	}

	for i := range episodes {
		ep := episodes[i]
		intent, err := operationEpisodeIntent(repo, show.TmdbID, ep.SeasonNumber, ep.EpisodeNumber)
		if err != nil {
			return nil, err
		}
		if intent == nil {
			continue
		}
		events, err := s.episodeTimelineEvents(repo, intent)
		if err != nil {
			return nil, err
		}
		result.Timeline = append(result.Timeline, events...)
	}

	if downloaderHealth != nil && downloaderHealth.State != "healthy" {
		result.Degradation = &OperationDegradation{System: downloaderHealth.Name, Reason: downloaderHealth.Reason}
	}

	cancelReason := "This show is not monitored."
	if show.Monitored {
		if !controlsAvailable {
			cancelReason = "Fulfillment control is unavailable."
		} else if result.Degradation != nil {
			cancelReason = "Downloader health is degraded; reconnect before changing this show."
		}
	}
	result.Actions = []OperationAction{{
		Name:           "cancel_show",
		Label:          "Cancel show",
		Enabled:        show.Monitored && controlsAvailable && result.Degradation == nil,
		DisabledReason: cancelReason,
	}}
	return result, nil
}

// episodeTimelineEvents composes the activity events for one episode intent:
// the intent transitions plus every attempt transition and import of the
// intent, newest first.
func (s *Service) episodeTimelineEvents(repo *fulfillment.Repository, intent *fulfillment.Intent) ([]OperationEvent, error) {
	transitions, err := repo.ListTransitionsByEntity(fulfillment.EntityIntent, intent.ID)
	if err != nil {
		return nil, err
	}
	attempts, err := repo.ListAttemptsByIntent(intent.ID)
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
	imports, err := repo.ListImportedMediaFiles()
	if err != nil {
		return nil, err
	}
	events := make([]OperationEvent, 0, len(transitions)+len(imports))
	for _, tr := range transitions {
		events = append(events, OperationEvent{State: string(tr.ToState), Reason: tr.Reason, OccurredAt: tr.CreatedAt.Format(operationTimeFormat)})
	}
	for _, file := range imports {
		if file.IntentID != intent.ID {
			continue
		}
		events = append(events, OperationEvent{State: "imported", Reason: "Imported " + file.Path, OccurredAt: file.ImportedAt.Format(operationTimeFormat)})
	}
	return events, nil
}

func (s *Service) operationProfileName(profileID int) string {
	if s.qualitySvc == nil {
		return ""
	}
	profile, err := s.qualitySvc.Get(profileID)
	if err != nil || profile == nil {
		return ""
	}
	return profile.Name
}

func (s *Service) operationQualityName(qualityID int) string {
	if s.qualitySvc == nil {
		return ""
	}
	for _, definition := range s.qualitySvc.GetDefinitions() {
		if definition.ID == qualityID {
			return definition.Name
		}
	}
	return ""
}

// Command validates a UI action against the projection created for the current
// state and returns the server-only command to execute.
func (o *EpisodeOperations) Command(name string, candidateRank int) (OperationCommand, error) {
	if !operationActionEnabled(o.Actions, name) {
		return OperationCommand{}, fmt.Errorf("action %q is not allowed for this episode", name)
	}
	command := OperationCommand{IntentID: o.intentID, AttemptID: o.attemptID}
	switch name {
	case "retry":
		command.Action = fulfillment.InterventionRetry
	case "pause_automation":
		command.Action = fulfillment.InterventionPauseAutomation
	case "resume_automation":
		command.Action = fulfillment.InterventionResumeAutomation
	case "replace":
		command.Action = fulfillment.InterventionReplace
	case "verify_again":
		command.Action = fulfillment.InterventionVerifyAgain
	case "import_again":
		command.Action = fulfillment.InterventionImportAgain
	case "cancel_intent":
		command.Action = fulfillment.InterventionCancelIntent
	case "choose_candidate":
		command.Action = fulfillment.InterventionChooseCandidate
		if !operationCandidateSelectable(o.Candidates, candidateRank) {
			return OperationCommand{}, fmt.Errorf("candidate rank is not selectable")
		}
		command.CandidateID = o.candidateIDs[candidateRank]
		if command.CandidateID == 0 {
			return OperationCommand{}, fmt.Errorf("candidate rank is not selectable")
		}
	default:
		return OperationCommand{}, fmt.Errorf("unknown episode action %q", name)
	}
	return command, nil
}

func operationDecodeScoreComponents(evidence []byte) []OperationScoreComponent {
	if len(evidence) == 0 {
		return nil
	}
	var evaluation indexer.PolicyEvaluation
	if err := json.Unmarshal(evidence, &evaluation); err != nil {
		return nil
	}
	components := make([]OperationScoreComponent, 0, len(evaluation.Components))
	for _, component := range evaluation.Components {
		components = append(components, OperationScoreComponent{Name: component.Name, Score: component.Score, Detail: component.Detail})
	}
	return components
}

func operationReservoirEntryTitles(entries []*fulfillment.CandidateReservoirEntry) map[int64]string {
	titles := make(map[int64]string, len(entries))
	for _, entry := range entries {
		titles[entry.ID] = entry.Title
		if entry.SourceCandidateID != 0 {
			titles[entry.SourceCandidateID] = entry.Title
		}
	}
	return titles
}

func operationBuildAttempt(repo *fulfillment.Repository, attempt *fulfillment.DownloadAttempt, candidateTitles map[int64]string) (*OperationAttempt, time.Time, error) {
	projection := &OperationAttempt{
		Number:   attempt.AttemptNumber,
		State:    string(attempt.State),
		Reason:   attempt.Reason,
		Progress: attempt.Progress,
	}
	if health, healthErr := repo.GetAttemptHealth(attempt.ID); healthErr == nil {
		projection.HealthState, projection.HealthReason = health.State, health.Reason
	} else if !errors.Is(healthErr, fulfillment.ErrNotFound) {
		return nil, time.Time{}, healthErr
	}
	projection.Release = candidateTitles[attempt.CandidateID]
	observation, obsErr := repo.GetAttemptObservation(attempt.ID)
	if obsErr == nil {
		telemetry := observation.Torrent
		if projection.Release == "" && telemetry.Name != "" {
			projection.Release = telemetry.Name
		}
		projection.DownloadState = string(telemetry.State)
		projection.Speed = telemetry.Speed
		projection.UploadSpeed = telemetry.UploadSpeed
		projection.ETA = telemetry.ETA
		projection.SizeBytes = telemetry.Size
		projection.AmountLeft = telemetry.AmountLeft
		projection.Seeds = telemetry.ConnectedSeeds
		projection.Peers = telemetry.ConnectedPeers
		projection.SwarmSeeds = telemetry.SwarmSeeds
		projection.SwarmPeers = telemetry.SwarmPeers
		projection.Ratio = telemetry.Ratio
		projection.ObservedAt = observation.ObservedAt.Format(operationTimeFormat)
		return projection, observation.ObservedAt, nil
	} else if !errors.Is(obsErr, fulfillment.ErrNotFound) {
		return nil, time.Time{}, obsErr
	}
	return projection, time.Time{}, nil
}

func operationProjectActions(intent *fulfillment.Intent, paused bool, attempt *OperationAttempt, candidates []OperationCandidate, controlsAvailable, degraded bool) []OperationAction {
	actions := []OperationAction{}
	add := func(name, label string, enabled bool, reason string) {
		if !controlsAvailable {
			enabled, reason = false, "Fulfillment control is unavailable."
		} else if degraded && enabled {
			enabled, reason = false, "Downloader health is degraded; reconnect before changing this episode."
		}
		actions = append(actions, OperationAction{Name: name, Label: label, Enabled: enabled, DisabledReason: reason})
	}
	if intent.State == fulfillment.IntentWanted || intent.State == fulfillment.IntentNeedsAttention || intent.State == fulfillment.IntentAttempting {
		// Admin override: retry stays available while an attempt is live; the intervention supersedes it.
		add("retry", "Retry now", true, "")
	}
	if intent.State == fulfillment.IntentCancelled {
		add("retry", "Resume fulfillment", true, "")
	}
	if paused {
		add("resume_automation", "Resume automation", true, "")
	} else if intent.State != fulfillment.IntentFulfilled && intent.State != fulfillment.IntentCancelled {
		add("pause_automation", "Pause automation", true, "")
	}
	accepted := false
	for _, candidate := range candidates {
		accepted = accepted || candidate.Accepted
	}
	if (intent.State == fulfillment.IntentWanted || intent.State == fulfillment.IntentAttempting) && accepted {
		// Admin override: choosing a candidate stays available while an attempt is live; it supersedes the attempt.
		add("choose_candidate", "Choose candidate", true, "")
	}
	if attempt != nil {
		switch attempt.State {
		case string(fulfillment.AttemptFailed):
			add("replace", "Replace attempt", true, "")
		case string(fulfillment.AttemptAwaitingVerification), string(fulfillment.AttemptVerifying):
			add("verify_again", "Verify again", true, "")
		case string(fulfillment.AttemptVerified):
			add("import_again", "Import again", true, "")
		}
	}
	if intent.State != fulfillment.IntentFulfilled && intent.State != fulfillment.IntentCancelled {
		add("cancel_intent", "Cancel fulfillment", true, "")
	}
	return actions
}

func operationActionEnabled(actions []OperationAction, name string) bool {
	for _, action := range actions {
		if action.Name == name {
			return action.Enabled
		}
	}
	return false
}

func operationCandidateSelectable(candidates []OperationCandidate, rank int) bool {
	for _, candidate := range candidates {
		if candidate.Rank == rank {
			return candidate.Selectable
		}
	}
	return false
}
