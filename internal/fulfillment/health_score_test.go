package fulfillment

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

func TestEstimateThroughputRobustness(t *testing.T) {
	policy := shortHealthPolicy()
	policy.NextEvaluationInterval = time.Minute
	policy.ThroughputWindow = 15 * time.Minute
	now := time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC)
	obs := func(at time.Time, left int64) *AttemptObservation {
		return &AttemptObservation{Status: ObservationPresent, Torrent: downloader.Torrent{State: downloader.StateDownloading, AmountLeft: left, Size: 1000}, ObservedAt: at}
	}
	history := []*AttemptObservation{
		obs(now, 900),
		obs(now.Add(30*time.Second), 890),                // 10 bytes / 30s = 0.333 B/s
		obs(now.Add(60*time.Second), 895),                // counter reset (left increased): interval ignored
		obs(now.Add(90*time.Second), 885),                // 10 bytes / 30s
		obs(now.Add(10*time.Minute), 885),                // outage gap beyond max interval span: ignored
		obs(now.Add(10*time.Minute+30*time.Second), 880), // 5 bytes / 30s = 0.167 B/s
	}
	est := estimateThroughput(history, now.Add(10*time.Minute+30*time.Second), policy)
	if est.validSamples != 3 {
		t.Fatalf("valid samples = %d, want 3 (reset and outage intervals excluded)", est.validSamples)
	}
	// Median of {0.333, 0.333, 0.167} is 0.333.
	want := 10.0 / 30.0
	if est.speedBPS != want {
		t.Fatalf("median rolling speed = %v, want %v", est.speedBPS, want)
	}
	if est.lastProgressAt != now.Add(10*time.Minute+30*time.Second) {
		t.Fatalf("last progress = %s", est.lastProgressAt)
	}
}

func TestEstimateThroughputRejectsUnknownAndAbsent(t *testing.T) {
	policy := shortHealthPolicy()
	now := time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC)
	missing := &AttemptObservation{AttemptID: 1, Status: ObservationMissing, ObservedAt: now}
	present := &AttemptObservation{AttemptID: 1, Status: ObservationPresent, Torrent: downloader.Torrent{State: downloader.StateDownloading, AmountLeft: 900}, ObservedAt: now}
	est := estimateThroughput([]*AttemptObservation{missing, present}, now, policy)
	if est.validSamples != 0 || est.speedBPS != 0 {
		t.Fatalf("absent/unknown observations must never yield throughput: %#v", est)
	}
}

func TestCompletionScoreGolden(t *testing.T) {
	policy := shortHealthPolicy()
	tests := []struct {
		name  string
		pred  time.Duration
		known bool
		want  float64
	}{
		{"target", 45 * time.Minute, true, 35},
		{"below target", 20 * time.Minute, true, 35},
		{"mid target-normal", 90 * time.Minute, true, 20},
		{"normal cap", 2 * time.Hour, true, 10},
		{"mid normal-hard", 4 * time.Hour, true, 5},
		{"hard cap", 6 * time.Hour, true, 0},
		{"beyond hard cap", 8 * time.Hour, true, 0},
		{"unknown neutral", 0, false, 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := completionScore(tt.pred, tt.known, policy); got != tt.want {
				t.Fatalf("completionScore(%v) = %v, want %v", tt.pred, got, tt.want)
			}
		})
	}
}

func TestScoreComponentHelpers(t *testing.T) {
	if got := connectedSwarmScore(0); got != 0 {
		t.Fatalf("zero sources = %v, want 0 (never indexer-advertised)", got)
	}
	if got := connectedSwarmScore(2); got != 5 {
		t.Fatalf("two sources = %v, want 5", got)
	}
	if got := availabilityScore(-1); got != 5 {
		t.Fatalf("unknown availability = %v, want neutral 5", got)
	}
	if got := availabilityScore(1); got != 10 {
		t.Fatalf("full availability = %v, want 10", got)
	}
}

func TestCooldownPenaltyDecay(t *testing.T) {
	policy := shortHealthPolicy()
	policy.SwitchCooldown = 30 * time.Minute
	start := time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC)
	previous := &CandidateDownloadRanking{CooldownUntil: start.Add(30 * time.Minute), UpdatedAt: start}
	if got := cooldownPenalty(previous, policy, start); got != 20 {
		t.Fatalf("fresh cooldown penalty = %v, want 20", got)
	}
	if got := cooldownPenalty(previous, policy, start.Add(15*time.Minute)); got != 10 {
		t.Fatalf("half cooldown penalty = %v, want 10", got)
	}
	if got := cooldownPenalty(previous, policy, start.Add(31*time.Minute)); got != 0 {
		t.Fatalf("expired cooldown penalty = %v, want 0", got)
	}
	if got := cooldownPenalty(nil, policy, start); got != 0 {
		t.Fatalf("no prior = %v, want 0", got)
	}
}

func TestScoreCandidateDownloadGolden(t *testing.T) {
	policy := shortHealthPolicy()
	policy.ThroughputWindow = 10 * time.Minute
	now := time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC)
	entry := &CandidateReservoirEntry{IntentID: 1, InfoHash: "aaa", Score: 80, Rank: 1, PolicyVersion: 1}
	samples := []*AttemptObservation{
		{AttemptID: 1, Status: ObservationPresent, Torrent: downloader.Torrent{State: downloader.StateDownloading, Size: 5000, AmountLeft: 5000, ConnectedSeeds: 3, ConnectedPeers: 0, Availability: 1}, ObservedAt: now},
		{AttemptID: 1, Status: ObservationPresent, Torrent: downloader.Torrent{State: downloader.StateDownloading, Size: 5000, AmountLeft: 4500, ConnectedSeeds: 3, ConnectedPeers: 0, Availability: 1}, ObservedAt: now.Add(time.Minute)},
	}
	ranking, err := ScoreCandidateDownload(policy, entry, samples, nil, 100, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if ranking.IntentID != 1 || ranking.CanonicalHash != "aaa" || ranking.SearchScore != 80 || ranking.SearchRank != 1 {
		t.Fatalf("identity fields: %#v", ranking)
	}
	if ranking.ScorePolicyVersion != policy.Version {
		t.Fatalf("policy version = %d, want %d", ranking.ScorePolicyVersion, policy.Version)
	}
	// 500 bytes over 1m = ~8.33 B/s; 4500 left predicts ~9 minutes <= target.
	if ranking.PredictedRemainingSeconds > 60*10 {
		t.Fatalf("predicted remaining = %ds, want ~9 minutes", ranking.PredictedRemainingSeconds)
	}
	var evidence scoreEvidencePayload
	if err := json.Unmarshal(ranking.Evidence, &evidence); err != nil {
		t.Fatal(err)
	}
	if evidence.CompletionScore != 35 {
		t.Fatalf("completion score = %v, want 35 at <= target ETA", evidence.CompletionScore)
	}
	if evidence.SearchPrior != 24 {
		t.Fatalf("search prior = %v, want 24 (30 * 80/100)", evidence.SearchPrior)
	}
	if evidence.ConnectedSources != 3 || evidence.Availability != 1 {
		t.Fatalf("observed telemetry: %#v", evidence)
	}
	if len(evidence.SourceObservationIDs) != 2 {
		t.Fatalf("source observation ids = %v, want both in-window samples", evidence.SourceObservationIDs)
	}
	if ranking.DownloadScore < 50 || ranking.DownloadScore > 100 {
		t.Fatalf("download score = %v, want clamped inside 0..100", ranking.DownloadScore)
	}
	// Policy version change must re-score rather than reuse a stale prior.
	policy.Version = 3
	recomputed, err := ScoreCandidateDownload(policy, entry, samples, ranking, 100, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if recomputed.ScorePolicyVersion != 3 {
		t.Fatalf("rescored policy version = %d, want 3", recomputed.ScorePolicyVersion)
	}
}
