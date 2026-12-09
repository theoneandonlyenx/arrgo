package movies

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

type Operations struct {
	Movie            *OperationMovie         `json:"movie"`
	State            string                  `json:"state"`
	Reason           string                  `json:"reason"`
	Version          int                     `json:"version,omitempty"`
	NextAction       string                  `json:"nextAction,omitempty"`
	NextActionAt     string                  `json:"nextActionAt,omitempty"`
	AutomationPaused bool                    `json:"automationPaused"`
	Attempt          *OperationAttempt       `json:"attempt,omitempty"`
	Candidates       []OperationCandidate    `json:"candidates"`
	Timeline         []OperationEvent        `json:"timeline"`
	Quality          OperationQuality        `json:"quality"`
	Degradation      *OperationDegradation   `json:"degradation,omitempty"`
	External         []OperationExternalLink `json:"external"`
	Actions          []OperationAction       `json:"actions"`
	intentID         int64
	attemptID        int64
	candidateIDs     map[int]int64
}

type OperationExternalLink struct {
	URL        string                            `json:"url,omitempty"`
	Requester  string                            `json:"requester,omitempty"`
	Status     string                            `json:"status,omitempty"`
	LastSyncAt string                            `json:"lastSyncAt,omitempty"`
	Divergence []*fulfillment.ExternalDivergence `json:"divergence,omitempty"`
}

type OperationAttempt struct {
	Number       int     `json:"number"`
	State        string  `json:"state"`
	Reason       string  `json:"reason"`
	Progress     float64 `json:"progress"`
	HealthState  string  `json:"healthState,omitempty"`
	HealthReason string  `json:"healthReason,omitempty"`
	// Release names the actual selected release (reservoir candidate title,
	// falling back to the observed torrent name for manual intake).
	Release string `json:"release,omitempty"`
	// Live downloader telemetry from the latest reconcile observation.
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

// OperationMovie deliberately omits fulfillment and downloader identifiers.
type OperationMovie struct {
	ID         int    `json:"id"`
	Title      string `json:"title"`
	Year       int    `json:"year"`
	PosterPath string `json:"posterPath,omitempty"`
	Overview   string `json:"overview,omitempty"`
	Status     string `json:"status,omitempty"`
	ReleaseAt  string `json:"releaseAt,omitempty"`
	Monitored  bool   `json:"monitored"`
	HasFile    bool   `json:"hasFile"`
	Available  bool   `json:"available"`
}

type OperationCandidate struct {
	Rank       int                       `json:"rank"`
	Title      string                    `json:"title"`
	Score      float64                   `json:"score"`
	Accepted   bool                      `json:"accepted"`
	Reason     string                    `json:"reason,omitempty"`
	Selectable bool                      `json:"selectable"`
	Components []OperationScoreComponent `json:"components,omitempty"`
	// Advertised by the indexer, so untrusted; shown to help a person choose.
	SizeBytes int64 `json:"sizeBytes,omitempty"`
	Seeds     int   `json:"seeds,omitempty"`

	// Adaptive download-ranking evidence; absent for candidates the ranking layer has not scored yet.
	SearchScore               float64                   `json:"searchScore,omitempty"`
	DownloadScore             float64                   `json:"downloadScore,omitempty"`
	DownloadDisposition       string                    `json:"downloadDisposition,omitempty"`
	CooldownUntil             string                    `json:"cooldownUntil,omitempty"`
	PredictedRemainingSeconds int64                     `json:"predictedRemainingSeconds,omitempty"`
	DownloadComponents        []OperationScoreComponent `json:"downloadComponents,omitempty"`
}

// DownloadSwitchDecision is one durable candidate switch decision, projected operator-safe:
// magnets and raw internal reason codes are never exposed.
type DownloadSwitchDecision struct {
	Kind            string  `json:"kind"`
	FromRelease     string  `json:"fromRelease,omitempty"`
	ToRelease       string  `json:"toRelease,omitempty"`
	FromScore       float64 `json:"fromScore"`
	ToScore         float64 `json:"toScore"`
	Margin          float64 `json:"margin,omitempty"`
	Reason          string  `json:"reason,omitempty"`
	ActivationState string  `json:"activationState"`
	OccurredAt      string  `json:"occurredAt"`
}

// OperationScoreComponent explains a candidate's ranking without exposing raw rejection or provenance internals.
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

// Operations composes durable facts for one movie without contacting external systems.
func (s *Service) Operations(id int, controlsAvailable bool, downloaderHealth *fulfillment.DownloaderHealth) (*Operations, error) {
	movie, err := s.Get(id)
	if err != nil || movie == nil {
		return nil, err
	}
	result := &Operations{
		Movie: &OperationMovie{ID: movie.ID, Title: movie.Title, Year: movie.Year, PosterPath: movie.PosterPath, Overview: movie.Overview, Status: movie.Status, ReleaseAt: formatOptionalTime(movie.ReleaseAt), Monitored: movie.Monitored, HasFile: movie.HasFile, Available: movie.IsAvailable}, State: movie.IntentState, Reason: movie.IntentReason,
		Candidates: []OperationCandidate{}, Timeline: []OperationEvent{},
		Quality:      OperationQuality{Profile: movie.QualityProfileName, Explanation: movie.QualityExplanation},
		External:     []OperationExternalLink{},
		candidateIDs: map[int]int64{},
	}
	if movie.FulfillmentIntentID == 0 {
		result.State = "not_requested"
		result.Reason = "No durable fulfillment request exists for this movie."
		return result, nil
	}

	repo := fulfillment.NewRepository(s.repo.db.DB)
	intent, err := repo.GetIntent(movie.FulfillmentIntentID)
	if err != nil {
		return nil, err
	}
	result.intentID = intent.ID
	result.State, result.Reason, result.Version = string(intent.State), intent.Reason, intent.PolicyVersion
	paused, err := repo.IsAutomationPaused(intent.ID)
	if err != nil {
		return nil, err
	}
	result.AutomationPaused = paused
	links, err := repo.ListExternalLinksByIntent(intent.ID)
	if err != nil {
		return nil, err
	}
	result.External = []OperationExternalLink{}
	var seerrPublicURL string
	if config, cfgErr := repo.GetSeerrIntegration(); cfgErr == nil {
		seerrPublicURL = config.PublicURL
	}
	for _, link := range links {
		divergence, err := repo.ListExternalDivergences(link.ID)
		if err != nil {
			return nil, err
		}
		requester := link.UserDisplayName
		if requester == "" {
			requester = link.UserID
		}
		item := OperationExternalLink{URL: link.URL, Requester: requester, Status: link.RemoteStatus, Divergence: divergence}
		if link.Source == "seerr" && seerrPublicURL != "" {
			item.URL = rewriteLinkURL(link.URL, seerrPublicURL)
		}
		if !link.LastSyncAt.IsZero() {
			item.LastSyncAt = link.LastSyncAt.Format(timeFormat)
		}
		result.External = append(result.External, item)
	}
	if retry, retryErr := repo.GetRetryState(intent.ID); retryErr == nil {
		result.NextAction, result.NextActionAt = retry.NextAction, retry.NextActionAt.Format(timeFormat)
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
	candidateTitles := reservoirEntryTitles(entries)
	for _, entry := range entries {
		candidate := OperationCandidate{Rank: entry.Rank, Title: entry.Title, Score: entry.Score, Accepted: entry.Accepted, Reason: entry.RejectReason, Components: decodeScoreComponents(entry.PolicyEvidence)}
		if entry.SourceCandidateID > 0 {
			if source, err := repo.GetCandidate(entry.SourceCandidateID); err == nil {
				candidate.SizeBytes, candidate.Seeds = source.SizeBytes, source.Seeds
			}
		}
		result.Candidates = append(result.Candidates, candidate)
		result.candidateIDs[entry.Rank] = entry.ID
	}
	if err := decorateCandidatesWithRankings(repo, intent.ID, result.Candidates, entries); err != nil {
		return nil, err
	}
	if attempt != nil {
		result.Attempt, _, err = buildOperationAttempt(repo, attempt, candidateTitles)
		if err != nil {
			return nil, err
		}
	}
	timeline, err := s.Timeline(id)
	if err != nil {
		return nil, err
	}
	for _, transition := range timeline.Transitions {
		result.Timeline = append(result.Timeline, OperationEvent{State: string(transition.ToState), Reason: transition.Reason, OccurredAt: transition.CreatedAt.Format(timeFormat)})
	}
	for _, imported := range timeline.Imports {
		result.Timeline = append(result.Timeline, OperationEvent{State: "imported", Reason: "verified import committed", OccurredAt: imported.ImportedAt.Format(timeFormat)})
	}
	if downloaderHealth != nil && downloaderHealth.State != "healthy" {
		result.Degradation = &OperationDegradation{System: downloaderHealth.Name, Reason: downloaderHealth.Reason}
	}
	result.Actions = projectActions(intent, paused, result.Attempt, result.Candidates, controlsAvailable, result.Degradation != nil)
	for i := range result.Candidates {
		result.Candidates[i].Selectable = result.Candidates[i].Accepted && actionEnabled(result.Actions, "choose_candidate")
	}
	return result, nil
}

// decorateCandidatesWithRankings joins persisted download rankings onto the candidates. Candidates the
// ranking layer has not scored yet stay search-only.
func decorateCandidatesWithRankings(repo *fulfillment.Repository, intentID int64, candidates []OperationCandidate, entries []*fulfillment.CandidateReservoirEntry) error {
	rankings, err := repo.ListCandidateDownloadRankings(intentID)
	if err != nil {
		return err
	}
	byHash := make(map[string]*fulfillment.CandidateDownloadRanking, len(rankings))
	for _, ranking := range rankings {
		if ranking == nil {
			continue
		}
		byHash[canonicalHashKey(ranking.CanonicalHash)] = ranking
	}
	hashByRank := make(map[int]string, len(entries))
	for _, entry := range entries {
		if entry == nil {
			continue
		}
		hashByRank[entry.Rank] = canonicalHashKey(entry.InfoHash)
	}
	for i := range candidates {
		ranking, ok := byHash[hashByRank[candidates[i].Rank]]
		if !ok {
			continue
		}
		candidates[i].SearchScore = ranking.NormalizedSearchPrior
		candidates[i].DownloadScore = ranking.DownloadScore
		candidates[i].DownloadDisposition = string(ranking.Disposition)
		if !ranking.CooldownUntil.IsZero() {
			candidates[i].CooldownUntil = ranking.CooldownUntil.Format(timeFormat)
		}
		if ranking.PredictedRemainingSeconds > 0 {
			candidates[i].PredictedRemainingSeconds = ranking.PredictedRemainingSeconds
		}
		candidates[i].DownloadComponents = decodeDownloadEvidence(ranking.Evidence)
	}
	return nil
}

// canonicalHashKey normalizes a BTIH identity the same way the fulfillment
// repository keys its ranking rows, so movies-side joins match by hash.
func canonicalHashKey(value string) string {
	if canonical, ok := indexer.CanonicalInfoHash(value); ok {
		return canonical
	}
	return strings.ToLower(strings.TrimSpace(value))
}

// decodeDownloadEvidence surfaces the persisted per-component download score as
// display-safe contribution lines. Unknown components score neutrally and are
// omitted; corrupt evidence degrades to no breakdown.
func decodeDownloadEvidence(evidence []byte) []OperationScoreComponent {
	if len(evidence) == 0 {
		return nil
	}
	var payload struct {
		SearchPrior         float64 `json:"search_prior"`
		CompletionScore     float64 `json:"completion_score"`
		ProgressScore       float64 `json:"progress_score"`
		ProgressRecency     float64 `json:"progress_recency"`
		ConnectedSwarmScore float64 `json:"connected_swarm_score"`
		ConnectedSources    int     `json:"connected_sources"`
		AvailabilityScore   float64 `json:"availability_score"`
		Availability        float64 `json:"availability"`
		CooldownPenalty     float64 `json:"cooldown_penalty"`
		PredictedSeconds    float64 `json:"predicted_seconds"`
		PredictedUnknown    bool    `json:"predicted_unknown"`
		RollingSpeedBPS     float64 `json:"rolling_speed_bps"`
	}
	if err := json.Unmarshal(evidence, &payload); err != nil {
		return nil
	}
	components := make([]OperationScoreComponent, 0, 8)
	add := func(name string, score float64, detail string) {
		if score == 0 {
			return
		}
		components = append(components, OperationScoreComponent{Name: name, Score: score, Detail: detail})
	}
	add("search_prior", payload.SearchPrior, "The release's search ranking carried into the download decision")
	add("completion", payload.CompletionScore, predictedDetail(payload.PredictedSeconds, payload.PredictedUnknown))
	add("progress", payload.ProgressScore, "Download progress within the observation window")
	if payload.ConnectedSources > 0 {
		add("connected_swarm", payload.ConnectedSwarmScore, fmt.Sprintf("%d connected seeders or peers", payload.ConnectedSources))
	}
	if payload.Availability > 0 {
		add("availability", payload.AvailabilityScore, fmt.Sprintf("%.0f%% of the release is available", payload.Availability*100))
	}
	add("cooldown", payload.CooldownPenalty, "Recovering from an earlier switch")
	return components
}

func predictedDetail(seconds float64, unknown bool) string {
	if unknown || seconds <= 0 {
		return "Predicted completion time is not yet known"
	}
	hours := int64(seconds / 3600)
	minutes := int64(seconds/60) % 60
	if hours > 0 {
		return fmt.Sprintf("Predicted completion in %dh %dm", hours, minutes)
	}
	if minutes > 0 {
		return fmt.Sprintf("Predicted completion in %dm", minutes)
	}
	return fmt.Sprintf("Predicted completion in %ds", int64(seconds))
}

// decodeScoreComponents degrades corrupt evidence to no breakdown.
func decodeScoreComponents(evidence []byte) []OperationScoreComponent {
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

func reservoirEntryTitles(entries []*fulfillment.CandidateReservoirEntry) map[int64]string {
	titles := make(map[int64]string, len(entries))
	for _, entry := range entries {
		titles[entry.ID] = entry.Title
		if entry.SourceCandidateID != 0 {
			titles[entry.SourceCandidateID] = entry.Title
		}
	}
	return titles
}

// buildOperationAttempt degrades gracefully when health or observations are missing; the release name
// falls back to the observed torrent name. It also returns the latest observation time (zero when none).
func buildOperationAttempt(repo *fulfillment.Repository, attempt *fulfillment.DownloadAttempt, candidateTitles map[int64]string) (*OperationAttempt, time.Time, error) {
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
		projection.ObservedAt = observation.ObservedAt.Format(timeFormat)
		return projection, observation.ObservedAt, nil
	} else if !errors.Is(obsErr, fulfillment.ErrNotFound) {
		return nil, time.Time{}, obsErr
	}
	return projection, time.Time{}, nil
}

const timeFormat = "2006-01-02T15:04:05Z07:00"

func formatOptionalTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.Format(timeFormat)
}

// rewriteLinkURL swaps an internal container base for the operator-facing
// public URL, preserving the stored request path and query. Evidence stays raw;
// only the display projection is rewritten.
func rewriteLinkURL(linkURL, publicURL string) string {
	parsed, err := url.Parse(linkURL)
	if err != nil {
		return linkURL
	}
	public, err := url.Parse(publicURL)
	if err != nil || public.Scheme == "" || public.Host == "" {
		return linkURL
	}
	parsed.Scheme = public.Scheme
	parsed.Host = public.Host
	return parsed.String()
}

func projectActions(intent *fulfillment.Intent, paused bool, attempt *OperationAttempt, candidates []OperationCandidate, controlsAvailable, degraded bool) []OperationAction {
	actions := []OperationAction{}
	add := func(name, label string, enabled bool, reason string) {
		if !controlsAvailable {
			enabled, reason = false, "Fulfillment control is unavailable."
		} else if degraded && enabled {
			enabled, reason = false, "Downloader health is degraded; reconnect before changing this movie."
		}
		actions = append(actions, OperationAction{Name: name, Label: label, Enabled: enabled, DisabledReason: reason})
	}
	if intent.State == fulfillment.IntentWanted || intent.State == fulfillment.IntentNeedsAttention {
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
		// While a download runs, choosing switches to the chosen release the same reversible way
		// "try another release" does: the current torrent is paused, never deleted.
		add("choose_candidate", "Choose candidate", true, "")
	}
	if attempt != nil {
		switch attempt.State {
		case string(fulfillment.AttemptPending), string(fulfillment.AttemptQueued), string(fulfillment.AttemptActive):
			add("try_another_release", "Try another release", true, "")
		case string(fulfillment.AttemptFailed):
			add("replace", "Blacklist release", true, "")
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

func actionEnabled(actions []OperationAction, name string) bool {
	for _, action := range actions {
		if action.Name == name {
			return action.Enabled
		}
	}
	return false
}

// Command validates a UI action against the projection created for the current state.
func (o *Operations) Command(name string, candidateRank int) (OperationCommand, error) {
	if !actionEnabled(o.Actions, name) {
		return OperationCommand{}, fmt.Errorf("action %q is not allowed for this movie", name)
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
	case "try_another_release":
		command.Action = fulfillment.InterventionTryAnother
	case "choose_candidate":
		command.Action = fulfillment.InterventionChooseCandidate
		if !candidateSelectable(o.Candidates, candidateRank) {
			return OperationCommand{}, fmt.Errorf("candidate rank is not selectable")
		}
		command.CandidateID = o.candidateIDs[candidateRank]
		if command.CandidateID == 0 {
			return OperationCommand{}, fmt.Errorf("candidate rank is not selectable")
		}
	default:
		return OperationCommand{}, fmt.Errorf("unknown movie action %q", name)
	}
	return command, nil
}

func candidateSelectable(candidates []OperationCandidate, rank int) bool {
	for _, candidate := range candidates {
		if candidate.Rank == rank {
			return candidate.Selectable
		}
	}
	return false
}
