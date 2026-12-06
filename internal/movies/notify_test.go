package movies

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
)

type captured struct {
	typ     notifications.EventType
	subject string
	payload *notifications.NotificationPayload
}

type captureNotifier struct{ got []captured }

func (c *captureNotifier) Notify(t notifications.EventType, subject, _ string, p *notifications.NotificationPayload) {
	c.got = append(c.got, captured{t, subject, p})
}

func (c *captureNotifier) last(t *testing.T, typ notifications.EventType) captured {
	t.Helper()
	for i := len(c.got) - 1; i >= 0; i-- {
		if c.got[i].typ == typ {
			return c.got[i]
		}
	}
	t.Fatalf("no %s event in %v", typ, c.got)
	return captured{}
}

func notifyFixture(t *testing.T) (*Service, *captureNotifier, *Movie) {
	t.Helper()
	svc, _ := newStatusService(t, &MockDownloader{})
	rec := &captureNotifier{}
	svc.notificationSvc = rec
	movie := addMovieWithDownload(t, svc, 2001, "")
	movie.PosterPath = "/p.jpg"
	if err := svc.repo.Update(movie); err != nil {
		t.Fatal(err)
	}
	return svc, rec, movie
}

// commitImport writes an imported file and its quality version the way the
// importer's commit transaction does, then runs the post-commit hook.
func commitImport(t *testing.T, svc *Service, movie *Movie, attemptNumber int) *fulfillment.ImportedMediaFile {
	t.Helper()
	repo := fulfillment.NewRepository(svc.repo.db.DB)
	attempt := &fulfillment.DownloadAttempt{IntentID: movie.FulfillmentIntentID, AttemptNumber: attemptNumber, State: fulfillment.AttemptImported, PolicyVersion: 1}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	dest := filepath.Join(movie.RootFolderPath, movie.FolderName(), fmt.Sprintf("movie%d.mkv", attemptNumber))
	plan := &fulfillment.ImportPlan{IntentID: movie.FulfillmentIntentID, AttemptID: attempt.ID, SourcePath: "/dl/m.mkv", DestinationPath: dest, StagingPath: dest + ".partial", RequestedMode: fulfillment.ImportModeCopy, EffectiveMode: fulfillment.ImportModeCopy, SizeBytes: 4242, State: "committed", CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	file := &fulfillment.ImportedMediaFile{IntentID: movie.FulfillmentIntentID, AttemptID: attempt.ID, ImportPlanID: plan.ID, SourcePath: plan.SourcePath, Path: dest, SizeBytes: 4242, Mode: fulfillment.ImportModeCopy, ImportedAt: now}
	if err := repo.CreateImportedMediaFile(file); err != nil {
		t.Fatal(err)
	}
	tx, err := svc.repo.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.repo.RecordCurrentQualityVersionTx(tx, &MovieQualityVersion{MovieID: movie.ID, AttemptID: attempt.ID, ImportedMediaID: file.ID, QualityID: 7, ParsedEvidence: []byte(`{"RawTitle":"Heat.1995.1080p"}`), CreatedAt: now}); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportPostCommitted(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestMovieGrabPayloadCarriesDownloadAndDedupKey(t *testing.T) {
	svc, rec, movie := notifyFixture(t)
	grab := &fulfillment.GrabbedRelease{IntentID: movie.FulfillmentIntentID, AttemptID: 9, Release: "Movie.2020.1080p", DownloadID: "abc123"}
	for i := 0; i < 2; i++ {
		if err := svc.GrabAdded(context.Background(), grab); err != nil {
			t.Fatal(err)
		}
	}
	ev := rec.last(t, notifications.EventTypeGrab)
	p := ev.payload
	if p.DownloadClient != "qBittorrent" || p.DownloadID != "abc123" || p.Release != "Movie.2020.1080p" || p.DedupKey != "grab:9" {
		t.Fatalf("grab payload = %#v", p)
	}
	if p.PosterURL != "https://image.tmdb.org/t/p/w500/p.jpg" || p.MovieID != movie.ID {
		t.Fatalf("grab identity = %#v", p)
	}
}

func TestMovieImportThenUpgradeCarryFilesAndStableKeys(t *testing.T) {
	svc, rec, movie := notifyFixture(t)
	first := commitImport(t, svc, movie, 1)
	ev := rec.last(t, notifications.EventTypeImport)
	p := ev.payload
	if len(p.Files) != 1 || p.Files[0].ID != first.ID || p.Files[0].Path != first.Path || p.Files[0].SizeBytes != 4242 {
		t.Fatalf("import files = %#v", p.Files)
	}
	if p.DedupKey != fmt.Sprintf("import:%d", first.AttemptID) || p.Release != "Heat.1995.1080p" || p.PosterURL == "" {
		t.Fatalf("import payload = %#v", p)
	}
	// A replayed post-commit hook (restart recovery) reuses the same key.
	if err := svc.ImportPostCommitted(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	if again := rec.got[len(rec.got)-1]; again.payload.DedupKey != p.DedupKey {
		t.Fatalf("replayed key = %q, want %q", again.payload.DedupKey, p.DedupKey)
	}

	second := commitImport(t, svc, movie, 2)
	up := rec.last(t, notifications.EventTypeUpgrade).payload
	if len(up.Files) != 1 || up.Files[0].ID != second.ID || up.DedupKey != fmt.Sprintf("import:%d", second.AttemptID) {
		t.Fatalf("upgrade payload = %#v", up)
	}
}

func TestMovieFailureAndAttentionEventsAreKeyedPerTransition(t *testing.T) {
	svc, rec, movie := notifyFixture(t)
	failed := &fulfillment.DownloadAttempt{ID: 31, IntentID: movie.FulfillmentIntentID, State: fulfillment.AttemptFailed, Reason: "torrent_stalled"}
	svc.HandleFulfillmentEvent(fulfillment.EventAttemptTransitioned, failed)
	svc.HandleFulfillmentEvent(fulfillment.EventAttemptTransitioned, &fulfillment.DownloadAttempt{ID: 32, IntentID: movie.FulfillmentIntentID, State: fulfillment.AttemptActive})
	p := rec.last(t, notifications.EventTypeDownloadFailure).payload
	if p.Reason != "torrent_stalled" || p.DedupKey != "failure:31" || p.MovieID != movie.ID {
		t.Fatalf("failure payload = %#v", p)
	}
	if n := len(rec.got); n != 2 { // MovieAdded from the fixture plus the one failure
		t.Fatalf("non-failed attempt notified: %v", rec.got)
	}
	intent := &fulfillment.Intent{ID: movie.FulfillmentIntentID, State: fulfillment.IntentNeedsAttention, Reason: "no_candidates", PolicyVersion: 4}
	svc.HandleFulfillmentEvent(fulfillment.EventIntentTransitioned, intent)
	a := rec.last(t, notifications.EventTypeManualInteraction).payload
	if a.Reason != "no_candidates" || a.DedupKey != fmt.Sprintf("attention:%d:4", intent.ID) {
		t.Fatalf("attention payload = %#v", a)
	}
}

func TestRemovalEmitsFileDeleteThenMovieDelete(t *testing.T) {
	service, _, fulfillRepo, movie := setupRemoval(t)
	rec := &captureNotifier{}
	service.notifier = rec
	dir := t.TempDir()
	path := filepath.Join(dir, "movie.mkv")
	if err := writeFile(path); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	attempt := &fulfillment.DownloadAttempt{IntentID: movie.FulfillmentIntentID, AttemptNumber: 1, State: fulfillment.AttemptImported}
	if err := fulfillRepo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	plan := &fulfillment.ImportPlan{IntentID: movie.FulfillmentIntentID, AttemptID: attempt.ID, SourcePath: "/dl/m.mkv", DestinationPath: path, StagingPath: path + ".partial", RequestedMode: fulfillment.ImportModeCopy, EffectiveMode: fulfillment.ImportModeCopy, SizeBytes: 5, State: "committed", CreatedAt: now, UpdatedAt: now}
	if err := fulfillRepo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	file := &fulfillment.ImportedMediaFile{IntentID: movie.FulfillmentIntentID, AttemptID: attempt.ID, ImportPlanID: plan.ID, SourcePath: "/dl/m.mkv", Path: path, SizeBytes: 5, Mode: fulfillment.ImportModeCopy, ImportedAt: now}
	if err := fulfillRepo.CreateImportedMediaFile(file); err != nil {
		t.Fatal(err)
	}
	op, err := service.Preview(movie.ID, RemovalOptions{DeleteLibraryFile: true, TombstoneMovie: true})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := service.Execute(context.Background(), op.ID, op.ConfirmationToken); err != nil {
			t.Fatal(err)
		}
	}
	fd := rec.last(t, notifications.EventTypeMovieFileDelete).payload
	if len(fd.Files) != 1 || fd.Files[0].ID != file.ID || !fd.DeletedFiles || fd.DedupKey != fmt.Sprintf("movie-file-delete:%d", op.ID) {
		t.Fatalf("file delete payload = %#v", fd)
	}
	md := rec.last(t, notifications.EventTypeMovieDelete).payload
	if !md.DeletedFiles || md.DedupKey != fmt.Sprintf("movie-delete:%d", op.ID) || md.MovieID != movie.ID {
		t.Fatalf("movie delete payload = %#v", md)
	}
	if len(rec.got) != 2 {
		t.Fatalf("replayed execute re-notified: %d events", len(rec.got))
	}
}

func writeFile(path string) error { return os.WriteFile(path, []byte("x"), 0o644) }
