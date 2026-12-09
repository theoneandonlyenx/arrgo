package fulfillment

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

const AttemptHealthSampleLimit = 64

// downloaderErrorCondition is both the poor_since key and the failed reason of
// a sustained downloader error.
const downloaderErrorCondition = "downloader_error"

// HealthPolicy is the versioned, deterministic health and download-scoring
// policy. Ratio is never scored (it measures upload, not swarm viability), and
// indexer-advertised seeds never override observed behavior.
type HealthPolicy struct {
	Version int
	// MetadataGrace and PeerDiscoveryGrace bound the early download phase where
	// no byte evidence exists yet. Both count from this attempt's first durable
	// observation, never the torrent's added time: a resumed or returned-to
	// torrent may have been added hours earlier.
	MetadataGrace      time.Duration
	PeerDiscoveryGrace time.Duration
	// ThroughputWindow is the rolling window over which bytes downloaded are
	// derived exclusively from monotonic amount_left deltas. qBittorrent's
	// instantaneous speed and ETA are evidence, never authority.
	ThroughputWindow time.Duration
	// NoProgressWindow is the continuous no-meaningful-progress boundary;
	// sustained beyond it makes the candidate trial-eligible.
	NoProgressWindow time.Duration
	// ProgressMinBytes is the minimum amount_left decrease that counts as
	// meaningful byte movement.
	ProgressMinBytes int64
	// TargetETA is the full-score completion target (not a failure boundary).
	TargetETA time.Duration
	// NormalETACap is the normal poor-performance boundary.
	NormalETACap time.Duration
	// NormalETASustain is how long a candidate may stay above the normal cap
	// before it becomes trial-eligible.
	NormalETASustain time.Duration
	// HardETACap is the absolute unacceptable ETA. It is a rejection threshold
	// for alternatives, never permission to destroy the only possible download.
	HardETACap time.Duration
	// HardETASustain is how long a candidate may exceed the hard cap before it
	// becomes trial-eligible.
	HardETASustain time.Duration
	// AvailabilitySustain is how long known-incomplete availability may persist
	// before it becomes trial-eligible, unless bytes keep moving and predicted
	// completion stays within the normal cap.
	AvailabilitySustain time.Duration
	// NextEvaluationInterval is the durable spacing between decisions.
	NextEvaluationInterval time.Duration
	// SwitchMargin is the minimum point advantage a candidate must show to
	// displace the current torrent in a normal switch.
	SwitchMargin float64
	// SwitchDwell is the minimum time on a torrent before a health-driven
	// switch, except explicit downloader error or objectively invalid content.
	SwitchDwell time.Duration
	// SwitchCooldown is how long a health-demoted candidate stays cooled down
	// before it becomes re-eligible; the cooldown penalty decays to zero over
	// this period.
	SwitchCooldown time.Duration
	// MaxSwitchAttempts bounds health-driven switches per intent inside one
	// SwitchWindow. Exhaustion schedules reservoir refresh/re-search.
	MaxSwitchAttempts int
	// SwitchWindow is the rolling window that bounds MaxSwitchAttempts.
	SwitchWindow time.Duration
	// TrialObservation is how long an unobserved candidate is watched before a
	// return or another switch is considered.
	TrialObservation time.Duration
}

func DefaultHealthPolicy() HealthPolicy {
	return HealthPolicy{
		Version:                2,
		MetadataGrace:          10 * time.Minute,
		PeerDiscoveryGrace:     10 * time.Minute,
		ThroughputWindow:       10 * time.Minute,
		NoProgressWindow:       20 * time.Minute,
		ProgressMinBytes:       1,
		TargetETA:              45 * time.Minute,
		NormalETACap:           2 * time.Hour,
		NormalETASustain:       15 * time.Minute,
		HardETACap:             6 * time.Hour,
		HardETASustain:         10 * time.Minute,
		AvailabilitySustain:    15 * time.Minute,
		NextEvaluationInterval: time.Minute,
		SwitchMargin:           15,
		SwitchDwell:            15 * time.Minute,
		SwitchCooldown:         30 * time.Minute,
		MaxSwitchAttempts:      3,
		SwitchWindow:           2 * time.Hour,
		TrialObservation:       20 * time.Minute,
	}
}

func (p HealthPolicy) Validate() error {
	if p.Version <= 0 || p.MetadataGrace < 0 || p.PeerDiscoveryGrace < 0 || p.ThroughputWindow <= 0 ||
		p.NoProgressWindow <= 0 || p.ProgressMinBytes < 0 || p.TargetETA <= 0 || p.NormalETACap < p.TargetETA ||
		p.HardETACap < p.NormalETACap || p.NormalETASustain <= 0 || p.HardETASustain <= 0 || p.AvailabilitySustain <= 0 ||
		p.NextEvaluationInterval <= 0 || p.SwitchMargin < 0 || p.SwitchDwell < 0 || p.SwitchCooldown < 0 ||
		p.MaxSwitchAttempts < 0 || p.SwitchWindow <= 0 || p.TrialObservation <= 0 {
		return fmt.Errorf("invalid attempt health policy")
	}
	return nil
}

// healthEvidencePayload is the display-safe JSON in
// fulfillment_attempt_health.evidence and must never contain credentials.
// PoorSince keys are sustained-condition names.
type healthEvidencePayload struct {
	Progress             float64              `json:"progress"`
	SizeBytes            int64                `json:"size"`
	AmountLeft           int64                `json:"amount_left"`
	Speed                int64                `json:"speed"`
	ConnectedSeeds       int                  `json:"connected_seeds"`
	ConnectedPeers       int                  `json:"connected_peers"`
	Availability         float64              `json:"availability"`
	Tracker              string               `json:"tracker"`
	LastActivity         time.Time            `json:"last_activity"`
	ElapsedSeconds       int64                `json:"elapsed_seconds"`
	SuspectSince         time.Time            `json:"suspect_since"`
	SourceAttributable   bool                 `json:"source_attributable"`
	RollingSpeedBPS      float64              `json:"rolling_speed_bps,omitempty"`
	PredictedSeconds     float64              `json:"predicted_seconds,omitempty"`
	PredictedUnknown     bool                 `json:"predicted_unknown"`
	LastProgressAt       time.Time            `json:"last_progress_at,omitempty"`
	HeldAt               time.Time            `json:"held_at,omitempty"`
	Condition            string               `json:"condition"`
	PoorSince            map[string]time.Time `json:"poor_since,omitempty"`
	SourceObservationIDs []string             `json:"source_observation_ids,omitempty"`
}

// AttemptHealthEvaluator derives decisions solely from persisted observations.
type AttemptHealthEvaluator struct {
	repo   *Repository
	policy HealthPolicy
}

func NewAttemptHealthEvaluator(repo *Repository, policy HealthPolicy) (*AttemptHealthEvaluator, error) {
	if repo == nil {
		return nil, fmt.Errorf("new attempt health evaluator: repository is required")
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	return &AttemptHealthEvaluator{repo: repo, policy: policy}, nil
}

// Evaluate records one fresh present observation. Missing and outage evidence
// never reaches this method and cannot be mistaken for completion.
func (e *AttemptHealthEvaluator) Evaluate(observation *AttemptObservation) (*AttemptHealth, error) {
	if observation == nil || observation.Status != ObservationPresent {
		return nil, fmt.Errorf("evaluate attempt health: fresh present observation is required")
	}
	attempt, err := e.repo.GetAttempt(observation.AttemptID)
	if err != nil {
		return nil, err
	}
	if IsTerminal(attempt.State.State()) {
		return nil, ErrAttemptTerminal
	}
	history, err := e.repo.ListAttemptHealthSamples(observation.AttemptID)
	if err != nil {
		return nil, err
	}
	previous, err := e.repo.GetAttemptHealth(observation.AttemptID)
	if err != nil && err != ErrNotFound {
		return nil, err
	}
	health := e.classify(observation, history, previous)
	inserted, err := e.repo.RecordAttemptHealth(observation, health, AttemptHealthSampleLimit)
	if err != nil {
		return nil, err
	}
	if !inserted {
		return e.repo.GetAttemptHealth(observation.AttemptID)
	}
	return health, nil
}

// classify is pure and restart-safe: sustained-condition origins persist in the
// previous evidence, so a restart never resets a timer.
func (e *AttemptHealthEvaluator) classify(o *AttemptObservation, history []*AttemptObservation, previous *AttemptHealth) *AttemptHealth {
	now, t := o.ObservedAt, o.Torrent
	first := now
	if previous != nil && !previous.GraceOriginAt.IsZero() {
		first = previous.GraceOriginAt
	} else if len(history) > 0 {
		first = history[0].ObservedAt
	}
	prior := healthEvidencePayload{}
	if previous != nil {
		_ = json.Unmarshal(previous.Evidence, &prior)
	}
	// Time the client holds the torrent (queue slot, pause, move, recheck) is
	// not swarm evidence: the grace, dwell and no-progress clocks restart when
	// it is released. grace_origin_at is write-once, so the release point
	// persists in the evidence.
	heldAt := prior.HeldAt
	held, heldReason := clientHeld(t)
	if held {
		heldAt = now
	}
	if heldAt.After(first) {
		first = heldAt
	}
	elapsed := now.Sub(first)

	var est throughputEstimate
	var pred time.Duration
	predKnown := false
	state, reason := "healthy", "progress_window"
	var poorSince map[string]time.Time

	if t.IsComplete() {
		state, reason = "complete", "downloader_complete"
	} else if t.State == downloader.StateError {
		// One error sample is not proof: qBittorrent reports missingFiles while
		// a late storage mount comes up. The error must persist for the
		// no-progress window across consecutive samples before it fails.
		onset := now
		if since := prior.PoorSince[downloaderErrorCondition]; !since.IsZero() && !since.After(now) {
			onset = since
		}
		poorSince = map[string]time.Time{downloaderErrorCondition: onset}
		state, reason = "suspect", "downloader_error_unconfirmed"
		if now.Sub(onset) >= e.policy.NoProgressWindow {
			state, reason = "failed", downloaderErrorCondition
		}
	} else if held {
		state, reason = "waiting", heldReason
	} else if t.State == downloader.StateMetadata && elapsed < e.policy.MetadataGrace {
		state, reason = "waiting", "metadata_grace"
	} else if t.State == downloader.StateMetadata {
		// Metadata that never resolved within its grace is immediately
		// trial-eligible; it cannot produce byte evidence.
		state, reason = "failed", "metadata_timeout"
	} else if t.ConnectedSeeds+t.ConnectedPeers == 0 && elapsed < e.policy.PeerDiscoveryGrace {
		state, reason = "waiting", "peer_discovery_grace"
	} else {
		samples := append([]*AttemptObservation{}, history...)
		samples = append(samples, o)
		est = estimateThroughput(samples, now, e.policy)
		amountLeft := t.AmountLeft
		if amountLeft <= 0 && t.Size > 0 {
			amountLeft = t.Size - int64(t.Progress*float64(t.Size))
		}
		pred, predKnown = predictedCompletion(est, amountLeft, e.policy)
		state, reason, poorSince = e.classifyConditions(est, t, now, first, pred, predKnown, prior)
	}

	latestProgress := est.lastProgressAt
	if latestProgress.IsZero() {
		latestProgress = prior.LastProgressAt
	} else if prior.LastProgressAt.After(latestProgress) {
		latestProgress = prior.LastProgressAt
	}
	suspectSince := time.Time{}
	for _, since := range poorSince {
		if suspectSince.IsZero() || since.Before(suspectSince) {
			suspectSince = since
		}
	}
	if state != "suspect" && state != "failed" {
		suspectSince = time.Time{}
	}
	evidence := healthEvidencePayload{
		Progress:             t.Progress,
		SizeBytes:            t.Size,
		AmountLeft:           t.AmountLeft,
		Speed:                t.Speed,
		ConnectedSeeds:       t.ConnectedSeeds,
		ConnectedPeers:       t.ConnectedPeers,
		Availability:         t.Availability,
		Tracker:              t.PrimaryTracker,
		LastActivity:         t.LastActivity,
		ElapsedSeconds:       int64(elapsed.Seconds()),
		SuspectSince:         suspectSince,
		SourceAttributable:   state == "failed",
		RollingSpeedBPS:      est.speedBPS,
		PredictedSeconds:     pred.Seconds(),
		PredictedUnknown:     !predKnown,
		LastProgressAt:       latestProgress,
		HeldAt:               heldAt,
		Condition:            reason,
		PoorSince:            poorSince,
		SourceObservationIDs: est.observationIDs,
	}
	payload, _ := json.Marshal(evidence)
	return &AttemptHealth{AttemptID: o.AttemptID, State: state, Reason: reason, PolicyVersion: e.policy.Version,
		ObservedAt: now, DecidedAt: now, NextEvaluationAt: now.Add(e.policy.NextEvaluationInterval), GraceOriginAt: first, Evidence: payload}
}

// healthClockOrigin is when the attempt's current observation clock started:
// its first sample, or its latest release from a client hold.
func healthClockOrigin(h *AttemptHealth) time.Time {
	var evidence healthEvidencePayload
	_ = json.Unmarshal(h.Evidence, &evidence)
	if evidence.HeldAt.After(h.GraceOriginAt) {
		return evidence.HeldAt
	}
	return h.GraceOriginAt
}

// clientHeld reports a torrent the downloader itself is holding back: queued
// for a slot (qBittorrent runs few downloads at once by default), paused, or
// moving/rechecking its files. It is waiting, never failing.
func clientHeld(t downloader.Torrent) (bool, string) {
	switch {
	case t.State == downloader.StateQueued:
		return true, "downloader_queued"
	case t.State == downloader.StatePaused:
		return true, "downloader_paused"
	case t.IsSettling():
		return true, "downloader_settling"
	}
	return false, ""
}

// conditionAssessment is one active health condition's contribution to the
// final verdict. Priority is lower-more-severe; tiers rank waiting < suspect <
// failed.
type conditionAssessment struct {
	failed        bool
	suspect       bool
	waiting       bool
	failedReason  string
	suspectReason string
	waitingReason string
	priority      int
}

// classifyConditions combines the ETA, progress, source and availability
// conditions into one state, most severe first: failed (sustained conditions),
// suspect, waiting, healthy. A healthy sample clears only the timers it
// disproves; poorSince carries the durable timer origins across restarts.
func (e *AttemptHealthEvaluator) classifyConditions(est throughputEstimate, t downloader.Torrent, now time.Time, first time.Time, pred time.Duration, predKnown bool, prior healthEvidencePayload) (string, string, map[string]time.Time) {
	noProgressOnset := first
	latest := est.lastProgressAt
	if latest.IsZero() {
		latest = prior.LastProgressAt
	} else if latest.Before(prior.LastProgressAt) {
		latest = prior.LastProgressAt
	}
	if !latest.IsZero() && latest.After(noProgressOnset) {
		noProgressOnset = latest
	}

	progressRecent := !est.lastProgressAt.IsZero() && now.Sub(est.lastProgressAt) <= e.policy.ThroughputWindow
	if !progressRecent && !prior.LastProgressAt.IsZero() && now.Sub(prior.LastProgressAt) <= e.policy.ThroughputWindow {
		progressRecent = true
	}
	healthyForecast := predKnown && pred <= e.policy.NormalETACap

	assessments := map[string]conditionAssessment{}
	if !progressRecent {
		if now.Sub(noProgressOnset) >= e.policy.NoProgressWindow {
			assessments["no_progress"] = conditionAssessment{failed: true, failedReason: "sustained_no_progress", priority: 1}
		} else {
			assessments["no_progress"] = conditionAssessment{waiting: true, waitingReason: "no_progress_window", priority: 1}
		}
	}
	if predKnown && pred > e.policy.HardETACap {
		assessments["eta_absolute"] = conditionAssessment{failed: true, failedReason: "sustained_eta_absolute",
			suspect: true, suspectReason: "eta_absolute", priority: 2}
	} else if predKnown && pred > e.policy.NormalETACap {
		assessments["eta_high"] = conditionAssessment{failed: true, failedReason: "sustained_eta_high",
			suspect: true, suspectReason: "eta_high", priority: 3}
	}
	if t.Availability >= 0 && t.Availability < 1.0 && !(progressRecent && healthyForecast) {
		assessments["availability"] = conditionAssessment{failed: true, failedReason: "sustained_availability",
			suspect: true, suspectReason: "availability_incomplete", priority: 4}
	}
	if t.ConnectedSeeds+t.ConnectedPeers == 0 {
		assessments["no_connected_sources"] = conditionAssessment{suspect: true, suspectReason: "no_connected_sources", priority: 5}
	}

	// Persist sustained-condition origins (poor_since) for restart safety. A
	// condition that clears this sample drops its origin; a fresh onset starts
	// the timer anew.
	poorSince := map[string]time.Time{}
	bestTier, bestPriority := 0, 99
	bestReason := ""
	for name, a := range assessments {
		if a.failed {
			onset := now
			if since, ok := prior.PoorSince[name]; ok && !since.IsZero() && !since.After(now) {
				onset = since
			}
			poorSince[name] = onset
			if now.Sub(onset) >= e.sustain(a, name) {
				if v := newHealthVerdict(3, a.priority, a.failedReason); v.tier > bestTier || (v.tier == bestTier && v.priority < bestPriority) {
					bestTier, bestPriority, bestReason = v.tier, v.priority, v.reason
				}
			}
		}
		if a.suspect {
			if v := newHealthVerdict(2, a.priority, a.suspectReason); v.tier > bestTier || (v.tier == bestTier && v.priority < bestPriority) {
				bestTier, bestPriority, bestReason = v.tier, v.priority, v.reason
			}
		}
		if a.waiting {
			if v := newHealthVerdict(1, a.priority, a.waitingReason); v.tier > bestTier || (v.tier == bestTier && v.priority < bestPriority) {
				bestTier, bestPriority, bestReason = v.tier, v.priority, v.reason
			}
		}
	}

	switch bestTier {
	case 3:
		return "failed", bestReason, poorSince
	case 2:
		return "suspect", bestReason, poorSince
	case 1:
		return "waiting", bestReason, poorSince
	}
	if progressRecent {
		return "healthy", "progress_window", poorSince
	}
	if healthyForecast {
		return "healthy", "predicted_healthy", poorSince
	}
	if t.ConnectedSeeds+t.ConnectedPeers > 0 {
		return "healthy", "connected_sources", poorSince
	}
	return "waiting", "no_progress_window", poorSince
}

func (e *AttemptHealthEvaluator) sustain(a conditionAssessment, name string) time.Duration {
	switch name {
	case "no_progress":
		return 0
	case "eta_absolute":
		return e.policy.HardETASustain
	case "eta_high":
		return e.policy.NormalETASustain
	case "availability":
		return e.policy.AvailabilitySustain
	}
	return 0
}

type healthVerdict struct {
	tier, priority int
	reason         string
}

func newHealthVerdict(tier, priority int, reason string) healthVerdict {
	return healthVerdict{tier: tier, priority: priority, reason: reason}
}

type throughputEstimate struct {
	speedBPS       float64
	validSamples   int
	activeSamples  int
	lastProgressAt time.Time
	observationIDs []string
}

// estimateThroughput derives rolling throughput only from valid monotonic
// amount_left deltas in the policy window. Unknown samples are never bridged or
// treated as zero; resets, malformed samples and downloader absences are
// skipped. Speed is the median per-interval rate, so one spike cannot dominate.
func estimateThroughput(history []*AttemptObservation, now time.Time, policy HealthPolicy) throughputEstimate {
	out := throughputEstimate{}
	window := now.Add(-policy.ThroughputWindow)
	type interval struct {
		rate   float64
		active bool
		at     time.Time
	}
	var rates []interval
	var lastLeft int64 = -1
	var lastAt time.Time
	var latestActive time.Time
	for _, o := range history {
		if o == nil || o.Status != ObservationPresent || o.ObservedAt.After(now) || o.ObservedAt.Before(window) {
			continue
		}
		t := o.Torrent
		left := t.AmountLeft
		if left <= 0 && t.Size > 0 {
			left = t.Size - int64(t.Progress*float64(t.Size))
		}
		if left < 0 {
			left = -1
		}
		out.observationIDs = append(out.observationIDs, fmtTime(o.ObservedAt))
		if lastLeft >= 0 && left >= 0 && left <= lastLeft {
			if left < lastLeft {
				span := o.ObservedAt.Sub(lastAt).Seconds()
				if span > 0 && span <= maxIntervalSpan(policy) {
					decrease := float64(lastLeft - left)
					rate := decrease / span
					out.validSamples++
					if decrease >= float64(policy.ProgressMinBytes) {
						out.activeSamples++
						out.lastProgressAt = o.ObservedAt
						latestActive = o.ObservedAt
					}
					rates = append(rates, interval{rate: rate, active: decrease >= float64(policy.ProgressMinBytes), at: o.ObservedAt})
				}
			}
		}
		lastLeft = left
		lastAt = o.ObservedAt
	}
	if out.validSamples == 0 {
		return out
	}
	sort.Slice(rates, func(i, j int) bool { return rates[i].rate < rates[j].rate })
	out.speedBPS = rates[len(rates)/2].rate
	out.lastProgressAt = latestActive
	return out
}

func maxIntervalSpan(policy HealthPolicy) float64 {
	span := 2 * policy.NextEvaluationInterval
	if span <= 0 {
		span = 2 * time.Minute
	}
	return span.Seconds()
}

// predictedCompletion returns amount_left / rolling throughput when a complete
// rolling window is available. Without one it is unknown, never zero/infinite.
func predictedCompletion(est throughputEstimate, amountLeft int64, policy HealthPolicy) (time.Duration, bool) {
	if est.speedBPS <= 0 || amountLeft <= 0 {
		return 0, false
	}
	seconds := float64(amountLeft) / est.speedBPS
	return time.Duration(seconds * float64(time.Second)), true
}

// scoreEvidencePayload persists every score component, input window and
// threshold so the UI and audit stream can explain each decision.
type scoreEvidencePayload struct {
	SearchPrior          float64   `json:"search_prior"`
	CompletionScore      float64   `json:"completion_score"`
	ProgressScore        float64   `json:"progress_score"`
	ProgressFraction     float64   `json:"progress_fraction"`
	ProgressRecency      float64   `json:"progress_recency"`
	ConnectedSwarmScore  float64   `json:"connected_swarm_score"`
	ConnectedSources     int       `json:"connected_sources"`
	AvailabilityScore    float64   `json:"availability_score"`
	Availability         float64   `json:"availability"`
	CooldownPenalty      float64   `json:"cooldown_penalty"`
	PredictedSeconds     float64   `json:"predicted_seconds,omitempty"`
	PredictedUnknown     bool      `json:"predicted_unknown"`
	RollingSpeedBPS      float64   `json:"rolling_speed_bps,omitempty"`
	ValidSamples         int       `json:"valid_samples"`
	ActiveSamples        int       `json:"active_samples"`
	LastProgressAt       time.Time `json:"last_progress_at,omitempty"`
	SourceObservationIDs []string  `json:"source_observation_ids,omitempty"`
}

// ScoreCandidateDownload derives a reservoir candidate's download score from
// its static search score (normalized within the intent's reservoir) plus live
// evidence. It is pure, and unknown live components score neutrally, never as
// zero or infinite.
func ScoreCandidateDownload(policy HealthPolicy, entry *CandidateReservoirEntry, samples []*AttemptObservation, previous *CandidateDownloadRanking, maxSearchScore float64, now time.Time) (*CandidateDownloadRanking, error) {
	if err := policy.Validate(); err != nil {
		return nil, fmt.Errorf("score candidate download: %w", err)
	}
	if entry == nil {
		return nil, fmt.Errorf("score candidate download: reservoir entry is required")
	}
	searchPrior := 0.0
	if maxSearchScore > 0 && entry.Score > 0 {
		searchPrior = 30 * clamp01(entry.Score/maxSearchScore)
	}

	est := estimateThroughput(samples, now, policy)
	var amountLeft int64
	availability := -1.0
	sources := 0
	for _, o := range samples {
		if o == nil || o.Status != ObservationPresent || o.ObservedAt.After(now) {
			continue
		}
		t := o.Torrent
		if t.AmountLeft >= 0 {
			amountLeft = t.AmountLeft
		} else if t.Size > 0 {
			amountLeft = t.Size - int64(t.Progress*float64(t.Size))
		}
		if t.Availability >= 0 {
			availability = t.Availability
		}
		sources = t.ConnectedSeeds + t.ConnectedPeers
	}
	pred, predKnown := predictedCompletion(est, amountLeft, policy)

	completion := completionScore(pred, predKnown, policy)
	progressFraction := 0.0
	if est.validSamples > 0 {
		progressFraction = float64(est.activeSamples) / float64(est.validSamples)
	}
	recency := 0.0
	if !est.lastProgressAt.IsZero() {
		age := now.Sub(est.lastProgressAt)
		if age < 0 {
			age = 0
		}
		if age < policy.NoProgressWindow {
			recency = 1 - float64(age)/float64(policy.NoProgressWindow)
		}
	}
	progress := 15 * (0.6*clamp01(progressFraction) + 0.4*clamp01(recency))
	swarm := connectedSwarmScore(sources)
	availScore := availabilityScore(availability)
	cooldown := cooldownPenalty(previous, policy, now)

	total := searchPrior + completion + progress + swarm + availScore - cooldown
	total = clamp(total, 0, 100)

	payload, _ := json.Marshal(scoreEvidencePayload{
		SearchPrior:          round2(searchPrior),
		CompletionScore:      round2(completion),
		ProgressScore:        round2(progress),
		ProgressFraction:     round2(progressFraction),
		ProgressRecency:      round2(recency),
		ConnectedSwarmScore:  round2(swarm),
		ConnectedSources:     sources,
		AvailabilityScore:    round2(availScore),
		Availability:         availability,
		CooldownPenalty:      round2(cooldown),
		PredictedSeconds:     round2(pred.Seconds()),
		PredictedUnknown:     !predKnown,
		RollingSpeedBPS:      round2(est.speedBPS),
		ValidSamples:         est.validSamples,
		ActiveSamples:        est.activeSamples,
		LastProgressAt:       est.lastProgressAt,
		SourceObservationIDs: est.observationIDs,
	})

	ranking := &CandidateDownloadRanking{
		IntentID:                           entry.IntentID,
		CanonicalHash:                      entry.InfoHash,
		SearchScore:                        entry.Score,
		SearchRank:                         entry.Rank,
		NormalizedSearchPrior:              round2(searchPrior),
		DownloadScore:                      round2(total),
		ScorePolicyVersion:                 policy.Version,
		Evidence:                           payload,
		ObservedRollingSpeedBytesPerSecond: int64(round2(est.speedBPS)),
		PredictedRemainingSeconds:          int64(round2(pred.Seconds())),
		ConnectedSources:                   sources,
		Availability:                       availability,
		LastProgressAt:                     est.lastProgressAt,
	}
	if previous != nil {
		ranking.CooldownUntil = previous.CooldownUntil
	}
	return ranking, nil
}

// completionScore awards 35 at or below the target, decreases continuously to
// 10 at the normal cap, and reaches 0 at the hard cap. Unknown completion gets
// a neutral 10, expressing uncertainty rather than fabricated quality.
func completionScore(pred time.Duration, known bool, policy HealthPolicy) float64 {
	if !known {
		return 10
	}
	target, normal, hard := float64(policy.TargetETA), float64(policy.NormalETACap), float64(policy.HardETACap)
	p := float64(pred)
	switch {
	case p <= target:
		return 35
	case p <= normal:
		return clamp(35-25*((p-target)/(normal-target)), 0, 35)
	case p <= hard:
		return clamp(10-10*((p-normal)/(hard-normal)), 0, 10)
	default:
		return 0
	}
}

// connectedSwarmScore credits real connected sources with diminishing returns;
// zero connected sources gets zero, never a positive score from
// indexer-advertised seeds.
func connectedSwarmScore(sources int) float64 {
	if sources <= 0 {
		return 0
	}
	return 10 * float64(sources) / float64(sources+2)
}

// availabilityScore gives 10 at >= 1.0, scales below that, and a neutral 5
// when unknown.
func availabilityScore(availability float64) float64 {
	if availability < 0 {
		return 5
	}
	if availability >= 1 {
		return 10
	}
	return clamp(10*availability, 0, 10)
}

// cooldownPenalty starts at 20 after a health-driven switch and decays
// linearly to zero over the cooldown window.
func cooldownPenalty(previous *CandidateDownloadRanking, policy HealthPolicy, now time.Time) float64 {
	if previous == nil || previous.CooldownUntil.IsZero() || now.After(previous.CooldownUntil) {
		return 0
	}
	span := policy.SwitchCooldown
	if span <= 0 {
		span = previous.CooldownUntil.Sub(previous.UpdatedAt)
	}
	if span <= 0 {
		span = 30 * time.Minute
	}
	remaining := previous.CooldownUntil.Sub(now)
	return clamp(20*float64(remaining)/float64(span), 0, 20)
}

func clamp01(v float64) float64 { return clamp(v, 0, 1) }

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
