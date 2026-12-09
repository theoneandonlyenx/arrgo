package shows

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

type removalDownloader struct {
	downloader.Client
	torrents map[string]string // hash -> content path
	removed  []downloader.RemoveOptions
}

func (d *removalDownloader) Inspect(_ context.Context, hash string) (*downloader.Torrent, error) {
	if path, ok := d.torrents[hash]; ok {
		return &downloader.Torrent{Hash: hash, ContentPath: path}, nil
	}
	return nil, &downloader.Error{Kind: downloader.ErrKindNotFound}
}

func (d *removalDownloader) Remove(_ context.Context, hash string, opts downloader.RemoveOptions) error {
	d.removed = append(d.removed, opts)
	delete(d.torrents, hash)
	return nil
}

type removalSeerr struct{ media []string }

func (s *removalSeerr) CancelRequest(context.Context, fulfillment.ExternalServer, string) error {
	return nil
}
func (s *removalSeerr) DeleteMedia(_ context.Context, _ fulfillment.ExternalServer, id string) error {
	s.media = append(s.media, id)
	return nil
}

// Removing a show that was re-requested after an earlier removal must cancel
// its reopened intents again rather than replay the first cancellation.
func TestRemoveShowAgainAfterReRequestCancelsItsIntents(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)
	add := func() *Show {
		show := &Show{TmdbID: 1396, Title: "Breaking Bad", Year: 2008, Status: "Ended", Monitored: true, MonitoringMode: MonitoringModeAll, WatchOrder: WatchOrderStandard, QualityProfileID: 1, RootFolderPath: "/shows"}
		if _, err := svc.Add(show); err != nil {
			t.Fatal(err)
		}
		return show
	}
	if _, err := svc.Remove(context.Background(), add().ID, RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Remove(context.Background(), add().ID, RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	intents, err := svc.lifecycle.engine.ListIntents()
	if err != nil || len(intents) == 0 {
		t.Fatalf("intents = %d, %v", len(intents), err)
	}
	for _, intent := range intents {
		if intent.State != fulfillment.IntentCancelled && intent.State != fulfillment.IntentFulfilled {
			t.Fatalf("intent %s is %s after the second removal; want cancelled", intent.ExternalKey, intent.State)
		}
	}
}

type gatedOperation struct{}

// gatedRemovalSeerr mimics the managed Seerr client: every call outside an
// operation takes a rate-limit slot, and a second one in the same instant is refused.
type gatedRemovalSeerr struct {
	removalSeerr
	gates int
}

func (g *gatedRemovalSeerr) gate(ctx context.Context) error {
	if ctx.Value(gatedOperation{}) != nil {
		return nil
	}
	if g.gates++; g.gates > 1 {
		return &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestRateLimited, Op: "gate"}
	}
	return nil
}

func (g *gatedRemovalSeerr) BeginOperation(ctx context.Context) (context.Context, error) {
	if err := g.gate(ctx); err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, gatedOperation{}, true), nil
}

func (g *gatedRemovalSeerr) DeleteMedia(ctx context.Context, server fulfillment.ExternalServer, id string) error {
	if err := g.gate(ctx); err != nil {
		return err
	}
	return g.removalSeerr.DeleteMedia(ctx, server, id)
}

func TestRemoveShowClearsEverySeerrRequestUnderOneRateLimitSlot(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)
	show := &Show{TmdbID: 1396, Title: "Breaking Bad", Year: 2008, Status: "Ended", Monitored: true, MonitoringMode: MonitoringModeAll, WatchOrder: WatchOrderStandard, RootFolderPath: t.TempDir()}
	if _, err := svc.lifecycle.Upsert(show); err != nil {
		t.Fatal(err)
	}
	if err := svc.lifecycle.ReconcileWanted(show.ID); err != nil {
		t.Fatal(err)
	}
	intents := mustShowEpisodeIntents(t, svc.lifecycle.engine)
	if len(intents) < 2 {
		t.Fatalf("intents = %d, want at least two episodes", len(intents))
	}
	repo := svc.lifecycle.fulfillmentRepo
	server, err := repo.EnsureExternalServer(&fulfillment.ExternalServer{Source: "seerr", ServerKey: "primary", BaseURL: "http://seerr:5055", CreatedAt: clock.now})
	if err != nil {
		t.Fatal(err)
	}
	for i, intent := range intents[:2] {
		if err := repo.CreateExternalLink(&fulfillment.ExternalLink{IntentID: intent.ID, ServerID: server.ID, Source: "seerr", RequestID: fmt.Sprint(70 + i), MediaID: fmt.Sprint(40 + i), LastSyncAt: clock.now}); err != nil {
			t.Fatal(err)
		}
	}
	seerr := &gatedRemovalSeerr{}
	svc.ConfigureRemoval(nil, seerr)

	result, err := svc.Remove(context.Background(), show.ID, RemoveOptions{CancelSeerr: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Warnings) != 0 || len(seerr.media) != 2 || seerr.gates != 1 {
		t.Fatalf("warnings = %v, media deletes = %v, gates = %d; want both deletes under one slot", result.Warnings, seerr.media, seerr.gates)
	}
}

func TestRemoveShowWithFilesFreesTheSpaceAndClearsSeerr(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)
	root := t.TempDir()
	show := &Show{TmdbID: 1396, Title: "Breaking Bad", Year: 2008, Status: "Ended", Monitored: true, MonitoringMode: MonitoringModeAll, WatchOrder: WatchOrderStandard, RootFolderPath: root}
	if _, err := svc.lifecycle.Upsert(show); err != nil {
		t.Fatal(err)
	}
	if err := svc.lifecycle.ReconcileWanted(show.ID); err != nil {
		t.Fatal(err)
	}
	intent := mustShowEpisodeIntents(t, svc.lifecycle.engine)[0]
	repo := svc.lifecycle.fulfillmentRepo

	downloads := t.TempDir()
	source := filepath.Join(downloads, "Breaking.Bad.S01E01.mkv")
	library := filepath.Join(root, "Breaking Bad (2008)", "Season 01", "Breaking Bad - S01E01.mkv")
	if err := os.MkdirAll(filepath.Dir(library), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("media"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(source, library); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(library), "Breaking Bad - S01E01.en.srt"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, AttemptNumber: 1, State: fulfillment.AttemptImported, Reason: fulfillment.ReasonAttemptImportCompleted, PolicyVersion: 1, DownloaderHash: "pack"}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateVerifiedMediaFile(&fulfillment.VerifiedMediaFile{IntentID: intent.ID, AttemptID: attempt.ID, Path: source, SizeBytes: 5, Kind: "episode", VerifiedAt: clock.now}); err != nil {
		t.Fatal(err)
	}
	plan := &fulfillment.ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: source, DestinationPath: library, StagingPath: library + ".partial", RequestedMode: fulfillment.ImportModeHardlink, EffectiveMode: fulfillment.ImportModeHardlink, SizeBytes: 5, State: "committed", CreatedAt: clock.now, UpdatedAt: clock.now}
	if err := repo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateImportedMediaFile(&fulfillment.ImportedMediaFile{IntentID: intent.ID, AttemptID: attempt.ID, ImportPlanID: plan.ID, SourcePath: source, Path: library, SizeBytes: 5, Mode: fulfillment.ImportModeHardlink, ImportedAt: clock.now}); err != nil {
		t.Fatal(err)
	}
	server, err := repo.EnsureExternalServer(&fulfillment.ExternalServer{Source: "seerr", ServerKey: "primary", BaseURL: "http://seerr:5055", CreatedAt: clock.now})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateExternalLink(&fulfillment.ExternalLink{IntentID: intent.ID, ServerID: server.ID, Source: "seerr", RequestID: "7", MediaID: "42", LastSyncAt: clock.now}); err != nil {
		t.Fatal(err)
	}
	dl := &removalDownloader{torrents: map[string]string{"pack": downloads}}
	seerr := &removalSeerr{}
	svc.ConfigureRemoval(dl, seerr)

	result, err := svc.Remove(context.Background(), show.ID, RemoveOptions{DeleteFiles: true, CancelSeerr: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Warnings) != 0 {
		t.Fatalf("warnings = %v", result.Warnings)
	}
	if _, err := os.Stat(filepath.Join(root, "Breaking Bad (2008)")); !os.IsNotExist(err) {
		t.Fatalf("show folder still present: %v", err)
	}
	if len(dl.removed) != 1 || !dl.removed[0].DeleteFiles {
		t.Fatalf("torrent removals = %#v, want one with files", dl.removed)
	}
	if len(seerr.media) != 1 || seerr.media[0] != "42" {
		t.Fatalf("Seerr media deletes = %v, want [42]", seerr.media)
	}
	if got, _ := svc.Get(show.ID); got != nil {
		t.Fatal("show still present")
	}
}

func TestRemoveShowDeletesADownloadTheDownloaderForgot(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	svc := NewService(db, &config.Config{}, newLifecycleTMDb(t), nil, nil, nil, nil)
	configureLifecycle(t, svc, clock)
	root := t.TempDir()
	show := &Show{TmdbID: 1396, Title: "Breaking Bad", Year: 2008, Status: "Ended", Monitored: true, MonitoringMode: MonitoringModeAll, WatchOrder: WatchOrderStandard, RootFolderPath: root}
	if _, err := svc.lifecycle.Upsert(show); err != nil {
		t.Fatal(err)
	}
	if err := svc.lifecycle.ReconcileWanted(show.ID); err != nil {
		t.Fatal(err)
	}
	intent := mustShowEpisodeIntents(t, svc.lifecycle.engine)[0]
	repo := svc.lifecycle.fulfillmentRepo
	source := filepath.Join(t.TempDir(), "ep.mkv")
	library := filepath.Join(root, "Breaking Bad (2008)", "ep.mkv")
	_ = os.MkdirAll(filepath.Dir(library), 0o755)
	if err := os.WriteFile(source, []byte("media"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(source, library); err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, AttemptNumber: 1, State: fulfillment.AttemptImported, Reason: fulfillment.ReasonAttemptImportCompleted, PolicyVersion: 1, DownloaderHash: "gone"}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	plan := &fulfillment.ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: source, DestinationPath: library, StagingPath: library + ".partial", RequestedMode: fulfillment.ImportModeHardlink, EffectiveMode: fulfillment.ImportModeHardlink, SizeBytes: 5, State: "committed", CreatedAt: clock.now, UpdatedAt: clock.now}
	if err := repo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateImportedMediaFile(&fulfillment.ImportedMediaFile{IntentID: intent.ID, AttemptID: attempt.ID, ImportPlanID: plan.ID, SourcePath: source, Path: library, SizeBytes: 5, Mode: fulfillment.ImportModeHardlink, ImportedAt: clock.now}); err != nil {
		t.Fatal(err)
	}
	svc.ConfigureRemoval(&removalDownloader{torrents: map[string]string{}}, nil)

	if _, err := svc.Remove(context.Background(), show.ID, RemoveOptions{DeleteFiles: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf("orphaned download still on disk: %v", err)
	}
}
