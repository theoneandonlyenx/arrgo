package fulfillment

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

// SourceReliabilityPolicy bounds learned evidence so it remains a reversible
// preference, never a hidden rejection or permanent source reputation.
type SourceReliabilityPolicy struct {
	Version        int
	MinimumSamples float64
	HalfLife       time.Duration
	MaxAdjustment  float64
}

func DefaultSourceReliabilityPolicy() SourceReliabilityPolicy {
	return SourceReliabilityPolicy{Version: 1, MinimumSamples: 3, HalfLife: 30 * 24 * time.Hour, MaxAdjustment: 10}
}

func (p SourceReliabilityPolicy) Validate() error {
	if p.Version < 1 || p.MinimumSamples < 1 || p.HalfLife <= 0 || p.MaxAdjustment < 0 || p.MaxAdjustment > 100 {
		return fmt.Errorf("invalid source reliability policy")
	}
	return nil
}

// SourceReliabilityService derives durable, local source evidence. It runs
// before candidate policy persistence so restart recovery and fresh searches
// see the same idempotent outcome.
type SourceReliabilityService struct {
	repo   *Repository
	clock  Clock
	policy SourceReliabilityPolicy
}

func NewSourceReliabilityService(repo *Repository, clock Clock, policy SourceReliabilityPolicy) (*SourceReliabilityService, error) {
	if repo == nil || clock == nil {
		return nil, fmt.Errorf("new source reliability service: repository and clock are required")
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	return &SourceReliabilityService{repo: repo, clock: clock, policy: policy}, nil
}

// RecordEligibleOutcomes catches commits that happened before a process crash.
func (s *SourceReliabilityService) RecordEligibleOutcomes() error {
	ids, err := s.repo.ListUnrecordedSourceOutcomeAttempts(s.policy.Version)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := s.RecordAttempt(id); err != nil {
			return err
		}
	}
	return nil
}

// RecordAttempt counts only imported success or a persisted failed health
// classification; cancellation, local outages and verification/import failures
// are ignored, including on replay after a restart.
func (s *SourceReliabilityService) RecordAttempt(attemptID int64) (bool, error) {
	return s.recordAttempt(s.repo, attemptID)
}

func (s *SourceReliabilityService) recordAttempt(repo *Repository, attemptID int64) (bool, error) {
	attempt, err := repo.GetAttempt(attemptID)
	if err != nil {
		return false, err
	}
	outcome := ""
	reason := attempt.Reason
	observedAt := s.clock.Now()
	switch attempt.State {
	case AttemptImported:
		outcome, reason = "imported", ReasonAttemptImportCompleted
		if imported, err := repo.GetImportedMediaByAttempt(attempt.ID); err == nil {
			observedAt = imported.ImportedAt
		} else if err != ErrNotFound {
			return false, err
		}
	case AttemptFailed:
		if attempt.Reason != ReasonAttemptFailedHealth {
			return false, nil
		}
		health, err := repo.GetAttemptHealth(attempt.ID)
		if err != nil || health.State != "failed" {
			return false, nil
		}
		if !sourceAttributableHealthFailure(health) {
			return false, nil
		}
		outcome, reason = "health_failed", health.Reason
		observedAt = health.DecidedAt
	default:
		return false, nil
	}
	if attempt.CandidateID == 0 {
		return false, nil
	}
	candidate, err := repo.GetCandidate(attempt.CandidateID)
	if err != nil {
		return false, err
	}
	attribution := outcomeAttribution(candidate)
	if len(attribution) == 0 {
		return false, nil
	}
	metadata, firstByte, speed := s.measurements(repo, attempt.ID)
	return repo.CreateSourceOutcome(&SourceOutcome{AttemptID: attempt.ID, PolicyVersion: s.policy.Version, Outcome: outcome, Reason: reason, Attribution: attribution,
		MetadataLatencyMS: metadata, TimeToFirstByteMS: firstByte, SustainedSpeedBytesPerSecond: speed, ObservedAt: observedAt})
}

func sourceAttributableHealthFailure(health *AttemptHealth) bool {
	if health == nil || health.State != "failed" {
		return false
	}
	var evidence struct {
		SourceAttributable bool `json:"source_attributable"`
	}
	return json.Unmarshal(health.Evidence, &evidence) == nil && evidence.SourceAttributable
}

func (s *SourceReliabilityService) measurements(repo *Repository, attemptID int64) (int64, int64, int64) {
	samples, err := repo.ListAttemptHealthSamples(attemptID)
	if err != nil || len(samples) == 0 {
		return 0, 0, 0
	}
	first := samples[0]
	var totalSpeed int64
	var speedCount int64
	var firstByte time.Time
	var metadataReady time.Time
	for _, sample := range samples {
		if metadataReady.IsZero() && sample.Torrent.State != downloader.StateMetadata {
			metadataReady = sample.ObservedAt
		}
		if sample.Torrent.Speed > 0 {
			totalSpeed += sample.Torrent.Speed
			speedCount++
		}
		if firstByte.IsZero() && (sample.Torrent.Progress > first.Torrent.Progress || sample.Torrent.AmountLeft < first.Torrent.AmountLeft) {
			firstByte = sample.ObservedAt
		}
	}
	var ttfb int64
	var metadata int64
	if !metadataReady.IsZero() {
		metadata = metadataReady.Sub(first.ObservedAt).Milliseconds()
	}
	if !firstByte.IsZero() {
		ttfb = firstByte.Sub(first.ObservedAt).Milliseconds()
	}
	if speedCount > 0 {
		totalSpeed /= speedCount
	}
	return metadata, ttfb, totalSpeed
}

func outcomeAttribution(candidate *ReleaseCandidate) []SourceAttribution {
	byDimension := map[string]map[string]struct{}{"indexer": {}, "group": {}, "uploader": {}}
	for _, source := range candidate.Sources {
		if source.ConfigurationID > 0 {
			byDimension["indexer"][fmt.Sprintf("configuration:%d", source.ConfigurationID)] = struct{}{}
		}
	}
	var provenance []indexer.Torrent
	_ = json.Unmarshal([]byte(candidate.Raw), &provenance)
	for _, torrent := range provenance {
		if key := normalizedReliabilityKey(torrent.Uploader); key != "" {
			byDimension["uploader"][key] = struct{}{}
		}
	}
	var parsed struct {
		Release struct {
			Group string `json:"Group"`
		} `json:"release"`
	}
	if json.Unmarshal(candidate.Parsed, &parsed) == nil {
		if key := normalizedReliabilityKey(parsed.Release.Group); key != "" {
			byDimension["group"][key] = struct{}{}
		}
	}
	var out []SourceAttribution
	for _, dimension := range []string{"indexer", "group", "uploader"} {
		keys := make([]string, 0, len(byDimension[dimension]))
		for key := range byDimension[dimension] {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			out = append(out, SourceAttribution{Dimension: dimension, Key: key, Weight: 1 / float64(len(keys))})
		}
	}
	return out
}

func normalizedReliabilityKey(value string) string { return strings.ToLower(strings.TrimSpace(value)) }

// Apply appends a bounded historical component after static policy has accepted
// a candidate. Rejected candidates remain rejected and keep their static score.
func (s *SourceReliabilityService) Apply(evaluation *indexer.PolicyEvaluation, sources []SourceReference, raw, parsed []byte) error {
	return s.ApplyWithRepository(s.repo, evaluation, sources, raw, parsed)
}

// ApplyWithRepository persists static and learned policy evidence in one
// transaction without opening a competing SQLite reader.
func (s *SourceReliabilityService) ApplyWithRepository(repo *Repository, evaluation *indexer.PolicyEvaluation, sources []SourceReference, raw, parsed []byte) error {
	if evaluation == nil || !evaluation.Accepted {
		return nil
	}
	candidate := &ReleaseCandidate{Sources: sources, Raw: string(raw), Parsed: parsed}
	keys := outcomeAttribution(candidate)
	staticScore := evaluation.Total
	var signals []float64
	var effectiveSamples float64
	now := s.clock.Now()
	for _, key := range keys {
		outcomes, err := repo.ListSourceReliabilityOutcomes(s.policy.Version, key.Dimension, key.Key)
		if err != nil {
			return err
		}
		var success, failure float64
		for _, outcome := range outcomes {
			decay := math.Pow(0.5, now.Sub(outcome.ObservedAt).Hours()/s.policy.HalfLife.Hours())
			for _, item := range outcome.Attribution {
				if item.Dimension != key.Dimension || item.Key != key.Key {
					continue
				}
				if outcome.Outcome == "imported" {
					success += item.Weight * decay
				} else {
					failure += item.Weight * decay
				}
			}
		}
		samples := success + failure
		if samples < s.policy.MinimumSamples {
			continue
		}
		effectiveSamples += samples
		signals = append(signals, (success-failure)/samples)
	}
	adjustment := 0.0
	detail := fmt.Sprintf("neutral: static_score=%.2f; effective_samples=%.2f", staticScore, effectiveSamples)
	if len(signals) > 0 {
		for _, signal := range signals {
			adjustment += signal
		}
		adjustment = clampReliability(adjustment/float64(len(signals))*s.policy.MaxAdjustment, s.policy.MaxAdjustment)
		detail = fmt.Sprintf("static_score=%.2f; effective_samples=%.2f; dimensions=%d", staticScore, effectiveSamples, len(signals))
	}
	evaluation.Components = append(evaluation.Components, indexer.ScoreComponent{Name: "historical_reliability", Score: adjustment, Detail: detail})
	evaluation.Total = math.Round((evaluation.Total+adjustment)*100) / 100
	return nil
}

func clampReliability(score, maximum float64) float64 {
	return math.Max(-maximum, math.Min(maximum, score))
}
