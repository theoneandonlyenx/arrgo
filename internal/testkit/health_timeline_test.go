package testkit

import (
	"context"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

func TestAttemptHealthProtocolTimelines(t *testing.T) {
	policy := fulfillment.HealthPolicy{Version: 9, MetadataGrace: 2 * time.Minute, PeerDiscoveryGrace: 2 * time.Minute,
		ThroughputWindow: 5 * time.Minute, NoProgressWindow: 3 * time.Minute, ProgressMinBytes: 100,
		TargetETA: 45 * time.Minute, NormalETACap: 2 * time.Hour, NormalETASustain: 2 * time.Minute,
		HardETACap: 6 * time.Hour, HardETASustain: time.Minute, AvailabilitySustain: 2 * time.Minute,
		NextEvaluationInterval: time.Minute, SwitchMargin: 15, SwitchDwell: time.Minute, SwitchCooldown: time.Minute,
		MaxSwitchAttempts: 3, SwitchWindow: 30 * time.Minute, TrialObservation: 2 * time.Minute}
	mib := func(left int64) Torrent {
		return Torrent{State: "downloading", Size: 100 * 1024 * 1024, AmountLeft: left, Availability: 1.0}
	}
	tests := []struct {
		name    string
		steps   []Torrent
		advance []time.Duration
		want    string
	}{
		{"metadata grace", []Torrent{{State: "metaDL"}}, []time.Duration{0}, "waiting"},
		{"peer grace", []Torrent{{State: "downloading"}}, []time.Duration{0}, "waiting"},
		{"healthy rolling progress", []Torrent{mib(90 * 1024 * 1024), func() Torrent { v := mib(89 * 1024 * 1024); v.NumLeechs = 1; return v }()}, []time.Duration{0, time.Minute}, "healthy"},
		{"temporary zero speed", []Torrent{func() Torrent { v := mib(90 * 1024 * 1024); v.NumLeechs = 1; return v }(), mib(90 * 1024 * 1024)}, []time.Duration{0, time.Minute}, "waiting"},
		{"lying peers", []Torrent{func() Torrent {
			v := mib(90 * 1024 * 1024)
			v.State = "stalledDL"
			v.NumLeechs = 8
			v.NumComplete = 999
			return v
		}(), func() Torrent {
			v := mib(90 * 1024 * 1024)
			v.State = "stalledDL"
			v.NumLeechs = 8
			v.NumComplete = 999
			return v
		}()}, []time.Duration{0, 4 * time.Minute}, "failed"},
		{"near completion stall", []Torrent{func() Torrent { v := mib(1 * 1024 * 1024); v.State = "stalledDL"; v.NumLeechs = 1; return v }(), func() Torrent { v := mib(1 * 1024 * 1024); v.State = "stalledDL"; v.NumLeechs = 1; return v }()}, []time.Duration{0, 4 * time.Minute}, "failed"},
		{"tracker outage dht peers", []Torrent{func() Torrent { v := mib(90 * 1024 * 1024); v.NumLeechs = 2; return v }(), func() Torrent { v := mib(80 * 1024 * 1024); v.NumLeechs = 2; return v }()}, []time.Duration{0, time.Minute}, "healthy"},
		{"availability starvation", []Torrent{func() Torrent { v := mib(90 * 1024 * 1024); v.Availability = 0.5; v.NumLeechs = 1; return v }(), func() Torrent { v := mib(89 * 1024 * 1024); v.Availability = 0.5; v.NumLeechs = 1; return v }()}, []time.Duration{0, time.Minute}, "healthy"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := NewAppWithHealthPolicy(t, "health-api-key", policy)
			attempt := seedQueuedReconciliationAttempt(t, app, "tmdb:health:"+tt.name, "health-"+tt.name)
			app.QBit.AddTorrent(attempt.DownloaderHash, "Health Test", "/downloads", "movies")
			repo := fulfillment.NewRepository(app.DB.DB)
			for i, step := range tt.steps {
				app.Clock.Advance(tt.advance[i])
				app.QBit.SetTelemetry(attempt.DownloaderHash, step)
				if err := app.Reconciler.Reconcile(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			health, err := repo.GetAttemptHealth(attempt.ID)
			if err != nil {
				t.Fatal(err)
			}
			if health.State != tt.want {
				t.Fatalf("health=%#v, want %s", health, tt.want)
			}
		})
	}
}

func TestAttemptHealthETATimeline(t *testing.T) {
	policy := fulfillment.HealthPolicy{Version: 9, MetadataGrace: time.Minute, PeerDiscoveryGrace: time.Minute,
		ThroughputWindow: 30 * time.Minute, NoProgressWindow: 30 * time.Minute, ProgressMinBytes: 100,
		TargetETA: 45 * time.Minute, NormalETACap: 2 * time.Hour, NormalETASustain: 4 * time.Minute,
		HardETACap: 6 * time.Hour, HardETASustain: 4 * time.Minute, AvailabilitySustain: 4 * time.Minute,
		NextEvaluationInterval: 3 * time.Minute, SwitchMargin: 15, SwitchDwell: time.Minute, SwitchCooldown: time.Minute,
		MaxSwitchAttempts: 3, SwitchWindow: 30 * time.Minute, TrialObservation: time.Minute}
	dl := func(left int64) Torrent {
		return Torrent{State: "downloading", Size: 1000 * 1024 * 1024, AmountLeft: left, NumLeechs: 2, Availability: 1.0}
	}
	mib := func(v int) int64 { return int64(v) * 1024 * 1024 }
	tests := []struct {
		name    string
		steps   []Torrent
		advance []time.Duration
		want    string
	}{
		// 10 MiB over 5m = ~34 KiB/s; 490 MiB remaining predicts ~4h: above the
		// 2h normal cap but below the 6h hard cap, not yet sustained -> suspect.
		{"high eta suspect", []Torrent{dl(mib(500)), dl(mib(490))}, []time.Duration{0, 5 * time.Minute}, "suspect"},
		// Same rate sustained past the 4m sustain -> failed, still moving bytes.
		{"sustained high eta fails", []Torrent{dl(mib(500)), dl(mib(490)), dl(mib(480))}, []time.Duration{0, 5 * time.Minute, 5 * time.Minute}, "failed"},
		// 25 MiB over 5m = ~87 KiB/s; 475 MiB remaining predicts ~95m, inside the
		// 2h normal cap with rolling progress -> healthy.
		{"slow but inside normal cap stays healthy", []Torrent{dl(mib(500)), dl(mib(475))}, []time.Duration{0, 5 * time.Minute}, "healthy"},
		// 5 MiB over 5m = ~17 KiB/s; 495 MiB remaining predicts ~8.2h, above the
		// 6h hard cap -> suspect (not yet sustained).
		{"hard cap suspect", []Torrent{dl(mib(500)), dl(mib(495))}, []time.Duration{0, 5 * time.Minute}, "suspect"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := NewAppWithHealthPolicy(t, "health-api-key", policy)
			attempt := seedQueuedReconciliationAttempt(t, app, "tmdb:health-eta:"+tt.name, "health-eta-"+tt.name)
			app.QBit.AddTorrent(attempt.DownloaderHash, "Health Test", "/downloads", "movies")
			repo := fulfillment.NewRepository(app.DB.DB)
			for i, step := range tt.steps {
				app.Clock.Advance(tt.advance[i])
				app.QBit.SetTelemetry(attempt.DownloaderHash, step)
				if err := app.Reconciler.Reconcile(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			health, err := repo.GetAttemptHealth(attempt.ID)
			if err != nil {
				t.Fatal(err)
			}
			if health.State != tt.want {
				t.Fatalf("health=%#v, want %s", health, tt.want)
			}
		})
	}
}

func TestAttemptHealthRestartCancellationAndOutage(t *testing.T) {
	app := NewApp(t, "health-api-key")
	attempt := seedQueuedReconciliationAttempt(t, app, "tmdb:health:restart", "health-restart")
	app.QBit.AddTorrent(attempt.DownloaderHash, "Health Test", "/downloads", "movies")
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := fulfillment.NewRepository(app.DB.DB).GetAttemptHealth(attempt.ID); err != nil {
		t.Fatal(err)
	}
	app.Restart(t)
	if _, err := fulfillment.NewRepository(app.DB.DB).GetAttemptHealth(attempt.ID); err != nil {
		t.Fatalf("health lost across restart: %v", err)
	}
	if _, _, err := app.Fulfillment.ApplyAttemptTransition(fulfillment.TransitionCommand{EntityID: attempt.ID, To: fulfillment.AttemptCancelled.State(), Reason: fulfillment.ReasonAttemptCancelledUser, Actor: fulfillment.Actor("user:test")}); err != nil {
		t.Fatal(err)
	}
	app.Clock.Advance(time.Minute)
	if err := app.Reconciler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := fulfillment.NewRepository(app.DB.DB).GetAttemptHealth(attempt.ID); err != nil {
		t.Fatalf("cancellation erased history: %v", err)
	}
	app.QBit.SetListErr(context.DeadlineExceeded)
	if err := app.Reconciler.Reconcile(context.Background()); err == nil {
		t.Fatal("outage must be returned")
	}
}
