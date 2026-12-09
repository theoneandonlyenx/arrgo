package fulfillment

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

func shortHealthPolicy() HealthPolicy {
	return HealthPolicy{Version: 7, MetadataGrace: 2 * time.Minute, PeerDiscoveryGrace: 2 * time.Minute,
		ThroughputWindow: 5 * time.Minute, NoProgressWindow: 3 * time.Minute, ProgressMinBytes: 1,
		TargetETA: 45 * time.Minute, NormalETACap: 2 * time.Hour, NormalETASustain: 2 * time.Minute,
		HardETACap: 6 * time.Hour, HardETASustain: 2 * time.Minute, AvailabilitySustain: 2 * time.Minute,
		NextEvaluationInterval: time.Minute, SwitchMargin: 15, SwitchDwell: time.Minute, SwitchCooldown: time.Minute,
		MaxSwitchAttempts: 3, SwitchWindow: 30 * time.Minute, TrialObservation: 2 * time.Minute}
}

func TestAttemptHealthEvaluatorTimelines(t *testing.T) {
	tests := []struct {
		name     string
		timeline []downloader.Torrent
		advance  []time.Duration
		want     string
	}{
		{"metadata grace", []downloader.Torrent{{State: downloader.StateMetadata}}, []time.Duration{0}, "waiting"},
		{"peer grace", []downloader.Torrent{{State: downloader.StateDownloading}}, []time.Duration{0}, "waiting"},
		{"honest slow swarm", []downloader.Torrent{
			{State: downloader.StateDownloading, ConnectedPeers: 1, Size: 10 * 1024 * 1024 * 1024, AmountLeft: 5 * 1024 * 1024 * 1024, Availability: 1},
			{State: downloader.StateDownloading, ConnectedPeers: 1, Size: 10 * 1024 * 1024 * 1024, AmountLeft: 4995 * 1024 * 1024, Speed: 10, Availability: 1}},
			[]time.Duration{0, time.Minute}, "healthy"},
		{"temporary zero speed", []downloader.Torrent{
			{State: downloader.StateDownloading, ConnectedPeers: 1, Size: 100 * 1024 * 1024, AmountLeft: 90 * 1024 * 1024, Availability: 1},
			{State: downloader.StateDownloading, ConnectedPeers: 1, Size: 100 * 1024 * 1024, AmountLeft: 90 * 1024 * 1024, Speed: 0, Availability: 1}},
			[]time.Duration{0, time.Minute}, "waiting"},
		{"lying peers", []downloader.Torrent{{State: downloader.StateDownloading, ConnectedPeers: 10, SwarmSeeds: 999, Progress: .10}, {State: downloader.StateStalled, ConnectedPeers: 10, SwarmSeeds: 999, Progress: .10}, {State: downloader.StateStalled, ConnectedPeers: 10, SwarmSeeds: 999, Progress: .10}}, []time.Duration{0, 4 * time.Minute, 2 * time.Minute}, "failed"},
		{"minute polling retains suspect duration", []downloader.Torrent{{State: downloader.StateDownloading, ConnectedPeers: 1, Progress: .10}, {State: downloader.StateStalled, ConnectedPeers: 1, Progress: .10}, {State: downloader.StateStalled, ConnectedPeers: 1, Progress: .10}, {State: downloader.StateStalled, ConnectedPeers: 1, Progress: .10}}, []time.Duration{0, 4 * time.Minute, time.Minute, time.Minute}, "failed"},
		{"progress clears prior suspect", []downloader.Torrent{
			{State: downloader.StateDownloading, ConnectedPeers: 1, Size: 100 * 1024 * 1024, AmountLeft: 90 * 1024 * 1024, Availability: 1},
			{State: downloader.StateStalled, ConnectedPeers: 1, Size: 100 * 1024 * 1024, AmountLeft: 90 * 1024 * 1024, Availability: 1},
			{State: downloader.StateDownloading, ConnectedPeers: 1, Size: 100 * 1024 * 1024, AmountLeft: 80 * 1024 * 1024, Availability: 1}},
			[]time.Duration{0, 4 * time.Minute, 2 * time.Minute}, "healthy"},
		{"stalled near completion", []downloader.Torrent{{State: downloader.StateDownloading, ConnectedPeers: 1, Progress: .99}, {State: downloader.StateStalled, ConnectedPeers: 1, Progress: .99}, {State: downloader.StateStalled, ConnectedPeers: 1, Progress: .99}}, []time.Duration{0, 4 * time.Minute, 2 * time.Minute}, "failed"},
		{"complete not fulfilled", []downloader.Torrent{{State: downloader.StateSeeding, Progress: 1}}, []time.Duration{0}, "complete"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, engine, clock, _ := newEngineFixture(t)
			attempt := seedQueuedReconcileAttempt(t, engine, tt.name, "health-"+tt.name, "/downloads")
			evaluator, err := NewAttemptHealthEvaluator(repo, shortHealthPolicy())
			if err != nil {
				t.Fatal(err)
			}
			for i, torrent := range tt.timeline {
				clock.Advance(tt.advance[i])
				_, err = evaluator.Evaluate(&AttemptObservation{AttemptID: attempt.ID, Status: ObservationPresent, Torrent: torrent, ObservedAt: clock.Now()})
				if err != nil {
					t.Fatal(err)
				}
			}
			health, err := repo.GetAttemptHealth(attempt.ID)
			if err != nil {
				t.Fatal(err)
			}
			if health.State != tt.want || health.PolicyVersion != 7 {
				t.Fatalf("health=%#v, want state=%s version=7", health, tt.want)
			}
			if got, err := repo.GetAttempt(attempt.ID); err != nil || got.State != AttemptQueued {
				t.Fatalf("evaluator changed attempt: %#v, %v", got, err)
			}
		})
	}
}

func TestAttemptHealthEvaluatorStaleConcurrentSafe(t *testing.T) {
	repo, engine, clock, _ := newEngineFixture(t)
	attempt := seedQueuedReconcileAttempt(t, engine, "health-restart", "health-restart", "/downloads")
	evaluator, err := NewAttemptHealthEvaluator(repo, shortHealthPolicy())
	if err != nil {
		t.Fatal(err)
	}
	newer := &AttemptObservation{AttemptID: attempt.ID, Status: ObservationPresent, Torrent: downloader.Torrent{State: downloader.StateDownloading, ConnectedPeers: 1, Progress: .5}, ObservedAt: clock.Now()}
	if _, err := evaluator.Evaluate(newer); err != nil {
		t.Fatal(err)
	}
	stale := *newer
	stale.ObservedAt = stale.ObservedAt.Add(-time.Minute)
	stale.Torrent.Progress = .1
	if _, err := evaluator.Evaluate(&stale); err != nil {
		t.Fatal(err)
	}
	health, err := repo.GetAttemptHealth(attempt.ID)
	if err != nil || !health.ObservedAt.Equal(newer.ObservedAt) {
		t.Fatalf("stale health=%#v err=%v", health, err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := evaluator.Evaluate(newer); errs <- err }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent evaluate: %v", err)
		}
	}
	if samples, err := repo.ListAttemptHealthSamples(attempt.ID); err != nil || len(samples) != 2 {
		t.Fatalf("samples=%d err=%v, want current plus stale", len(samples), err)
	}
}

func TestAttemptHealthEvaluatorRetainsGraceOriginBeyondSampleLimitAndRestart(t *testing.T) {
	repo, engine, clock, _ := newEngineFixture(t)
	attempt := seedQueuedReconcileAttempt(t, engine, "health-grace-origin", "health-grace-origin", "/downloads")
	policy := shortHealthPolicy()
	policy.MetadataGrace = 2 * time.Hour
	evaluator, err := NewAttemptHealthEvaluator(repo, policy)
	if err != nil {
		t.Fatal(err)
	}
	origin := clock.Now()
	for range AttemptHealthSampleLimit + 1 {
		if _, err := evaluator.Evaluate(&AttemptObservation{AttemptID: attempt.ID, Status: ObservationPresent, Torrent: downloader.Torrent{State: downloader.StateMetadata}, ObservedAt: clock.Now()}); err != nil {
			t.Fatal(err)
		}
		clock.Advance(time.Minute)
	}
	health, err := repo.GetAttemptHealth(attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !health.GraceOriginAt.Equal(origin) {
		t.Fatalf("grace origin = %s, want %s", health.GraceOriginAt, origin)
	}
	if samples, err := repo.ListAttemptHealthSamples(attempt.ID); err != nil || len(samples) != AttemptHealthSampleLimit {
		t.Fatalf("samples = %d, err = %v", len(samples), err)
	}
	restarted, err := NewAttemptHealthEvaluator(NewRepository(repo.db), policy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.Evaluate(&AttemptObservation{AttemptID: attempt.ID, Status: ObservationPresent, Torrent: downloader.Torrent{State: downloader.StateMetadata}, ObservedAt: clock.Now()}); err != nil {
		t.Fatal(err)
	}
	health, err = NewRepository(repo.db).GetAttemptHealth(attempt.ID)
	if err != nil || !health.GraceOriginAt.Equal(origin) {
		t.Fatalf("restarted grace origin = %#v, err = %v", health, err)
	}
}

func TestAttemptHealthEvaluatorSameTimestampKeepsWinningSampleAndProjection(t *testing.T) {
	repo, engine, clock, _ := newEngineFixture(t)
	attempt := seedQueuedReconcileAttempt(t, engine, "health-same-time", "health-same-time", "/downloads")
	evaluator, err := NewAttemptHealthEvaluator(repo, shortHealthPolicy())
	if err != nil {
		t.Fatal(err)
	}
	first := &AttemptObservation{AttemptID: attempt.ID, Status: ObservationPresent, Torrent: downloader.Torrent{State: downloader.StateDownloading, ConnectedPeers: 1, Progress: .1}, ObservedAt: clock.Now()}
	if _, err := evaluator.Evaluate(first); err != nil {
		t.Fatal(err)
	}
	second := *first
	second.Torrent.Progress = .9
	if _, err := evaluator.Evaluate(&second); err != nil {
		t.Fatal(err)
	}
	samples, err := repo.ListAttemptHealthSamples(attempt.ID)
	if err != nil || len(samples) != 1 || samples[0].Torrent.Progress != .1 {
		t.Fatalf("samples = %#v, err = %v", samples, err)
	}
	health, err := repo.GetAttemptHealth(attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	var evidence map[string]any
	if err := json.Unmarshal(health.Evidence, &evidence); err != nil || evidence["progress"] != .1 {
		t.Fatalf("projection evidence = %s, err = %v", health.Evidence, err)
	}
}

func TestAttemptHealthEvaluatorRequiresByteProgressThreshold(t *testing.T) {
	repo, engine, clock, _ := newEngineFixture(t)
	attempt := seedQueuedReconcileAttempt(t, engine, "health-byte-progress", "health-byte-progress", "/downloads")
	policy := shortHealthPolicy()
	policy.ProgressMinBytes = 100
	evaluator, err := NewAttemptHealthEvaluator(repo, policy)
	if err != nil {
		t.Fatal(err)
	}
	for _, torrent := range []downloader.Torrent{
		{State: downloader.StateDownloading, ConnectedPeers: 1, Progress: .10, Size: 1000, AmountLeft: 900, Availability: 1},
		{State: downloader.StateDownloading, ConnectedPeers: 1, Progress: .15, Size: 1000, AmountLeft: 850, Availability: 1},
	} {
		if _, err := evaluator.Evaluate(&AttemptObservation{AttemptID: attempt.ID, Status: ObservationPresent, Torrent: torrent, ObservedAt: clock.Now()}); err != nil {
			t.Fatal(err)
		}
		clock.Advance(time.Minute)
	}
	health, err := repo.GetAttemptHealth(attempt.ID)
	if err != nil || health.State != "waiting" {
		t.Fatalf("health = %#v, err = %v", health, err)
	}
	if _, err := evaluator.Evaluate(&AttemptObservation{AttemptID: attempt.ID, Status: ObservationPresent, Torrent: downloader.Torrent{State: downloader.StateDownloading, ConnectedPeers: 1, Progress: .25, Size: 1000, AmountLeft: 700, Availability: 1}, ObservedAt: clock.Now()}); err != nil {
		t.Fatal(err)
	}
	health, err = repo.GetAttemptHealth(attempt.ID)
	if err != nil || health.State != "healthy" {
		t.Fatalf("health = %#v, err = %v", health, err)
	}
}

func TestAttemptHealthEvaluatorSkipsTerminalAttempt(t *testing.T) {
	repo, engine, clock, _ := newEngineFixture(t)
	attempt := seedQueuedReconcileAttempt(t, engine, "health-terminal", "health-terminal", "/downloads")
	if _, _, err := engine.ApplyAttemptTransition(TransitionCommand{EntityID: attempt.ID, To: AttemptCancelled.State(), Reason: ReasonAttemptCancelledUser, Actor: Actor("user:test")}); err != nil {
		t.Fatal(err)
	}
	evaluator, err := NewAttemptHealthEvaluator(repo, shortHealthPolicy())
	if err != nil {
		t.Fatal(err)
	}
	_, err = evaluator.Evaluate(&AttemptObservation{AttemptID: attempt.ID, Status: ObservationPresent, Torrent: downloader.Torrent{State: downloader.StateDownloading}, ObservedAt: clock.Now()})
	if !errors.Is(err, ErrAttemptTerminal) {
		t.Fatalf("evaluate terminal error = %v", err)
	}
	if _, err := repo.GetAttemptHealth(attempt.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("terminal health = %v, want absent", err)
	}
}

// qBittorrent queues downloads beyond its active limit, and a user may pause
// one: the time it is held is not counted against the torrent.
func TestAttemptHealthQueuedOrPausedTorrentWaitsWithoutFailureClock(t *testing.T) {
	for _, raw := range []string{"queuedDL", "pausedDL", "checkingDL", "moving"} {
		t.Run(raw, func(t *testing.T) {
			repo, engine, clock, _ := newEngineFixture(t)
			attempt := seedQueuedReconcileAttempt(t, engine, "held-"+raw, "held-"+raw, "/downloads")
			evaluator, err := NewAttemptHealthEvaluator(repo, DefaultHealthPolicy())
			if err != nil {
				t.Fatal(err)
			}
			observe := func(torrent downloader.Torrent) *AttemptHealth {
				t.Helper()
				h, err := evaluator.Evaluate(&AttemptObservation{AttemptID: attempt.ID, Status: ObservationPresent, Torrent: torrent, ObservedAt: clock.Now()})
				if err != nil {
					t.Fatal(err)
				}
				return h
			}
			held := downloader.Torrent{State: downloader.NormalizeTorrentState(raw), RawState: raw, Progress: 0.3, Size: 1000, AmountLeft: 700, Availability: -1}
			for i := 0; i <= 30; i++ {
				if h := observe(held); h.State != "waiting" {
					t.Fatalf("held t+%dm = %s/%s, want waiting", i, h.State, h.Reason)
				}
				clock.Advance(time.Minute)
			}
			released := held
			released.State, released.ConnectedPeers = downloader.StateDownloading, 1
			for i := 0; i < 5; i++ {
				if h := observe(released); h.State == "failed" || h.State == "suspect" {
					t.Fatalf("released t+%dm = %s/%s: held time counted against it", i, h.State, h.Reason)
				}
				clock.Advance(time.Minute)
			}
		})
	}
}

// A torrent resumed or returned to by a new attempt may have been added hours
// ago; its grace and switch dwell count from this attempt's first sample.
func TestAttemptHealthGraceCountsFromAttemptFirstSampleNotTorrentAddedAt(t *testing.T) {
	e := &AttemptHealthEvaluator{policy: DefaultHealthPolicy()}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	o := &AttemptObservation{AttemptID: 1, Status: ObservationPresent, ObservedAt: now, Torrent: downloader.Torrent{
		State: downloader.StateStalled, Progress: 0.3, Size: 1000, AmountLeft: 700, Availability: -1, AddedAt: now.Add(-3 * time.Hour)}}
	h := e.classify(o, nil, nil)
	if h.State != "waiting" || h.Reason != "peer_discovery_grace" || !h.GraceOriginAt.Equal(now) {
		t.Fatalf("first sample = %s/%s origin %s, want waiting/peer_discovery_grace origin %s", h.State, h.Reason, h.GraceOriginAt, now)
	}
}

// Progress is a 0..1 fraction; the amount_left fallback must not scale it as a
// percentage.
func TestEstimateThroughputDerivesAmountLeftFromFractionalProgress(t *testing.T) {
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	sample := func(at time.Time, progress float64) *AttemptObservation {
		return &AttemptObservation{AttemptID: 1, Status: ObservationPresent, ObservedAt: at,
			Torrent: downloader.Torrent{State: downloader.StateDownloading, Size: 6000, AmountLeft: -1, Progress: progress}}
	}
	now := start.Add(time.Minute)
	est := estimateThroughput([]*AttemptObservation{sample(start, 0.1), sample(now, 0.2)}, now, DefaultHealthPolicy())
	if est.speedBPS != 10 {
		t.Fatalf("speed = %v B/s, want 10 (600 bytes in 60s)", est.speedBPS)
	}
}
