package shows

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

type recordingNotifier struct {
	events []notificationEvent
}

type notificationEvent struct {
	eventType notifications.EventType
	subject   string
	message   string
	payload   *notifications.NotificationPayload
}

func (r *recordingNotifier) Notify(eventType notifications.EventType, subject, message string, payload *notifications.NotificationPayload) {
	r.events = append(r.events, notificationEvent{eventType: eventType, subject: subject, message: message, payload: payload})
}

func (r *recordingNotifier) count(eventType notifications.EventType) int {
	n := 0
	for _, e := range r.events {
		if e.eventType == eventType {
			n++
		}
	}
	return n
}

func TestEpisodeQualityControllerOnGrabCarriesEpisodeFields(t *testing.T) {
	fx := newQualityControllerFixture(t)
	rec := &recordingNotifier{}
	fx.controller.notifier = rec
	entry := acceptedEpisodeEntry(t, fx, parser.ParsedRelease{Title: "Breaking.Bad.S01E01.WEB-DL.1080p", RawTitle: "Breaking.Bad.S01E01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p", Confidence: 0.9})

	attempt, _, err := fx.controller.Select(fx.show.TmdbID, 1, 1, entry, "episode:controller", "grab-notify")
	if err != nil || attempt == nil {
		t.Fatalf("expected accepted grab, got attempt=%v err=%v", attempt, err)
	}
	if n := rec.count(notifications.EventTypeGrab); n != 1 {
		t.Fatalf("grab notifications = %d, want 1", n)
	}
	p := rec.events[len(rec.events)-1].payload
	if p == nil {
		t.Fatal("grab notification has nil payload")
	}
	if p.SeriesID != fx.show.ID || p.SeriesTitle != "Breaking Bad" {
		t.Fatalf("grab series identity = %d %q, want %d Breaking Bad", p.SeriesID, p.SeriesTitle, fx.show.ID)
	}
	if p.SeasonNumber != 1 || len(p.Episodes) != 1 || p.Episodes[0].EpisodeNumber != 1 || p.Episodes[0].Title != "Pilot" {
		t.Fatalf("grab episode identity = S%02d %+v, want S01E01 Pilot", p.SeasonNumber, p.Episodes)
	}
	if p.TmdbID != 1396 || p.Quality == "" || p.Release == "" {
		t.Fatalf("grab quality/release/tmdb payload = %#v", p)
	}
}

func TestEpisodeQualityControllerOnGrabNilNotifierSafe(t *testing.T) {
	fx := newQualityControllerFixture(t)
	entry := acceptedEpisodeEntry(t, fx, parser.ParsedRelease{Title: "Breaking.Bad.S01E01.WEB-DL.1080p", RawTitle: "Breaking.Bad.S01E01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p", Confidence: 0.9})
	attempt, _, err := fx.controller.Select(fx.show.TmdbID, 1, 1, entry, "episode:controller", "grab-nil-notifier")
	if err != nil || attempt == nil {
		t.Fatalf("expected accepted grab, got attempt=%v err=%v", attempt, err)
	}
}

// seedImportedEpisodeVersion writes a committed import (attempt, plan, file)
// plus its quality version row for the intent, returning the imported file id.
func seedImportedEpisodeVersion(t *testing.T, db *database.DB, intentID int64, attemptNumber int, parsed parser.ParsedRelease, created time.Time) int64 {
	t.Helper()
	now := created.UTC().Format("2006-01-02T15:04:05Z")
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	res, err := tx.Exec(`INSERT INTO fulfillment_download_attempts (intent_id,attempt_number,state,downloader_hash,info_hash) VALUES (?,?,'verified','deadbeef','aa')`, intentID, attemptNumber)
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	attemptID, _ := res.LastInsertId()
	res, err = tx.Exec(`INSERT INTO fulfillment_import_plans (intent_id,attempt_id,source_path,destination_path,requested_mode,size_bytes,state,created_at,updated_at) VALUES (?,?,?,?,'copy',12345,'committed',?,?)`, intentID, attemptID, "/tmp/a.mkv", "/shows/BB/Season 1/a.mkv", now, now)
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	planID, _ := res.LastInsertId()
	res, err = tx.Exec(`INSERT INTO fulfillment_imported_media_files (intent_id,attempt_id,import_plan_id,source_path,path,size_bytes,mode,imported_at) VALUES (?,?,?,?,'/shows/BB/Season 1/a.mkv',12345,'copy',?)`, intentID, attemptID, planID, "/tmp/a.mkv", now)
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	fileID, _ := res.LastInsertId()
	evidence := mustJSON(t, struct {
		Release    parser.ParsedRelease `json:"release"`
		Warnings   []string             `json:"warnings"`
		Confidence float64              `json:"confidence"`
	}{Release: parsed, Confidence: 0.9})
	if err := NewRepository(db).RecordEpisodeQualityVersionTx(tx, &EpisodeQualityVersion{
		IntentID:        intentID,
		AttemptID:       attemptID,
		ImportedMediaID: fileID,
		QualityID:       quality.GetQualityByAttributes(&parsed).ID,
		ParsedEvidence:  evidence,
		ProfileID:       1,
		ProfileVersion:  1,
		CreatedAt:       created,
	}); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return fileID
}

func notificationServiceFixture(t *testing.T, rec Notifier) (*Service, *fulfillment.Intent) {
	t.Helper()
	db := newTestDB(t)
	t.Cleanup(func() { db.Close() })
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	qualitySvc := quality.NewService(quality.NewRepository(db))
	svc := NewService(db, &config.Config{}, newLifecycleTMDbWithFuture(t), qualitySvc, nil, rec, nil)
	configureLifecycle(t, svc, clock)
	if _, err := svc.Add(&Show{TmdbID: 1396, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll}); err != nil {
		t.Fatal(err)
	}
	intentID := intentsByKey(t, svc)["tmdb:1396:s1e1"]
	return svc, &fulfillment.Intent{ID: intentID, ExternalKey: "tmdb:1396:s1e1"}
}

func TestServiceReconcileAfterImportFiresOnImportThenUpgrade(t *testing.T) {
	rec := &recordingNotifier{}
	svc, intent := notificationServiceFixture(t, rec)

	firstFile := seedImportedEpisodeVersion(t, svc.repo.db, intent.ID, 1, parser.ParsedRelease{Title: "BB.S01E01.WEB-DL.1080p", RawTitle: "BB.S01E01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p", Confidence: 0.9}, time.Date(2026, 8, 24, 13, 0, 0, 0, time.UTC))
	if err := svc.ReconcileAfterImport(intent); err != nil {
		t.Fatal(err)
	}
	if n := rec.count(notifications.EventTypeImport); n != 1 {
		t.Fatalf("import notifications = %d, want 1", n)
	}
	if n := rec.count(notifications.EventTypeUpgrade); n != 0 {
		t.Fatalf("upgrade notifications on first import = %d, want 0", n)
	}
	first := rec.events[len(rec.events)-1]
	if first.eventType != notifications.EventTypeImport || first.subject != "Episode Imported" {
		t.Fatalf("first event = %#v", first)
	}
	p := first.payload
	if p == nil || p.SeriesID != 1 || p.SeriesTitle != "Breaking Bad" || p.TmdbID != 1396 {
		t.Fatalf("import series identity = %#v", p)
	}
	if p.SeasonNumber != 1 || len(p.Episodes) != 1 || p.Episodes[0].EpisodeNumber != 1 || p.Episodes[0].Title != "Pilot" {
		t.Fatalf("import episode identity = S%02d %+v, want S01E01 Pilot", p.SeasonNumber, p.Episodes)
	}
	if len(p.Files) != 1 || p.Files[0].ID != firstFile || p.Quality == "" || p.Release != "BB.S01E01.WEB-DL.1080p" {
		t.Fatalf("import file/quality/release = %#v", p)
	}

	secondFile := seedImportedEpisodeVersion(t, svc.repo.db, intent.ID, 2, parser.ParsedRelease{Title: "BB.S01E01.WEB-DL.2160p", RawTitle: "BB.S01E01.WEB-DL.2160p", Source: "WEB-DL", Resolution: "2160p", Confidence: 0.9}, time.Date(2026, 8, 24, 14, 0, 0, 0, time.UTC))
	if err := svc.ReconcileAfterImport(intent); err != nil {
		t.Fatal(err)
	}
	if n := rec.count(notifications.EventTypeUpgrade); n != 1 {
		t.Fatalf("upgrade notifications = %d, want 1", n)
	}
	second := rec.events[len(rec.events)-1]
	if second.eventType != notifications.EventTypeUpgrade || second.subject != "Episode Upgraded" {
		t.Fatalf("second event = %#v", second)
	}
	p2 := second.payload
	if p2 == nil || len(p2.Files) != 1 || p2.Files[0].ID != secondFile || p2.Release != "BB.S01E01.WEB-DL.2160p" {
		t.Fatalf("upgrade file/release = %#v", p2)
	}
}

func TestServiceReconcileAfterImportNilNotifierSafe(t *testing.T) {
	svc, intent := notificationServiceFixture(t, nil)
	seedImportedEpisodeVersion(t, svc.repo.db, intent.ID, 1, parser.ParsedRelease{Title: "BB.S01E01.WEB-DL.1080p", RawTitle: "BB.S01E01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p", Confidence: 0.9}, time.Date(2026, 8, 24, 13, 0, 0, 0, time.UTC))
	if err := svc.ReconcileAfterImport(intent); err != nil {
		t.Fatal(err)
	}
}

func TestSeasonPackImportIsOneEventWithEveryEpisodeAndFile(t *testing.T) {
	rec := &recordingNotifier{}
	svc, intent := notificationServiceFixture(t, rec)
	parsed := parser.ParsedRelease{Title: "BB.S01.WEB-DL.1080p", RawTitle: "BB.S01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p", Confidence: 0.9}
	first := seedImportedEpisodeVersion(t, svc.repo.db, intent.ID, 1, parsed, time.Date(2026, 8, 24, 13, 0, 0, 0, time.UTC))
	var attemptID int64
	if err := svc.repo.db.QueryRow(`SELECT attempt_id FROM fulfillment_imported_media_files WHERE id=?`, first).Scan(&attemptID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.repo.db.Exec(`UPDATE fulfillment_imported_media_files SET episodes='[{"Season":1,"Episode":1}]' WHERE id=?`, first); err != nil {
		t.Fatal(err)
	}
	for ep := 2; ep <= 3; ep++ {
		path := fmt.Sprintf("/shows/BB/Season 1/e%d.mkv", ep)
		res, err := svc.repo.db.Exec(`INSERT INTO fulfillment_import_plans (intent_id,attempt_id,source_path,destination_path,requested_mode,size_bytes,state,created_at,updated_at) SELECT intent_id,attempt_id,?,?,requested_mode,?,'committed',created_at,updated_at FROM fulfillment_import_plans WHERE attempt_id=? LIMIT 1`, "/tmp/"+path, path, 100+ep, attemptID)
		if err != nil {
			t.Fatal(err)
		}
		planID, _ := res.LastInsertId()
		if _, err := svc.repo.db.Exec(`INSERT INTO fulfillment_imported_media_files (intent_id,attempt_id,import_plan_id,source_path,path,size_bytes,mode,episodes,imported_at) SELECT intent_id,attempt_id,?,source_path,?,?,mode,?,imported_at FROM fulfillment_imported_media_files WHERE id=?`,
			planID, path, 100+ep, fmt.Sprintf(`[{"Season":1,"Episode":%d}]`, ep), first); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := svc.ReconcileAfterImport(intent); err != nil {
			t.Fatal(err)
		}
	}
	// A retried work item re-sends under the same key; the service dedups on it.
	if n := rec.count(notifications.EventTypeImport); n != 2 {
		t.Fatalf("emissions = %d, want 2 (one per pass, same key)", n)
	}
	p := rec.events[len(rec.events)-1].payload
	if len(p.Episodes) != 3 || len(p.Files) != 3 {
		t.Fatalf("pack payload episodes=%+v files=%+v, want 3 and 3", p.Episodes, p.Files)
	}
	if p.Episodes[0].ID == 0 || p.Episodes[0].EpisodeNumber != 1 || p.Files[1].Path != "/shows/BB/Season 1/e2.mkv" {
		t.Fatalf("pack identity = %+v %+v", p.Episodes, p.Files)
	}
	for _, e := range rec.events {
		if e.payload.DedupKey != fmt.Sprintf("import:%d", attemptID) {
			t.Fatalf("dedup key = %q, want import:%d", e.payload.DedupKey, attemptID)
		}
	}
}

func TestSeasonPackImportWaitsForSiblingFiles(t *testing.T) {
	rec := &recordingNotifier{}
	svc, intent := notificationServiceFixture(t, rec)
	seedImportedEpisodeVersion(t, svc.repo.db, intent.ID, 1, parser.ParsedRelease{Title: "BB.S01", RawTitle: "BB.S01", Source: "WEB-DL", Resolution: "1080p", Confidence: 0.9}, time.Date(2026, 8, 24, 13, 0, 0, 0, time.UTC))
	if _, err := svc.repo.db.Exec(`INSERT INTO fulfillment_import_plans (intent_id,attempt_id,source_path,destination_path,requested_mode,size_bytes,state,created_at,updated_at) SELECT intent_id,attempt_id,'/tmp/b.mkv','/shows/b.mkv','copy',1,'importing',created_at,updated_at FROM fulfillment_import_plans WHERE intent_id=?`, intent.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.ReconcileAfterImport(intent); err != nil {
		t.Fatal(err)
	}
	if n := rec.count(notifications.EventTypeImport); n != 0 {
		t.Fatalf("notified with a sibling file still importing: %d", n)
	}
}

func TestEpisodeGrabPackListsEpisodesAndKeysOnAttempt(t *testing.T) {
	fx := newQualityControllerFixture(t)
	rec := &recordingNotifier{}
	fx.controller.notifier = rec
	parsed := parser.ParsedRelease{RawTitle: "BB.S01.1080p", EpisodeSet: []parser.EpisodeRef{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}, {Season: 1, Episode: 3}}}
	attempt := &fulfillment.DownloadAttempt{ID: 77, InfoHash: "AABBCC"}
	fx.controller.notifyGrab(fx.show, 1, 1, quality.Quality{Name: "WEBDL-1080p"}, parsed, attempt)
	p := rec.events[0].payload
	if len(p.Episodes) != 3 || p.DedupKey != "grab:77" || p.DownloadClient != "qBittorrent" || p.DownloadID == "" {
		t.Fatalf("pack grab payload = %#v", p)
	}
}

func TestFailureAndAttentionEventsAreKeyedPerTransition(t *testing.T) {
	rec := &recordingNotifier{}
	svc, intent := notificationServiceFixture(t, rec)
	svc.HandleFulfillmentEvent(fulfillment.EventAttemptTransitioned, &fulfillment.DownloadAttempt{ID: 9, IntentID: intent.ID, State: fulfillment.AttemptFailed, Reason: "stalled"})
	svc.HandleFulfillmentEvent(fulfillment.EventAttemptTransitioned, &fulfillment.DownloadAttempt{ID: 10, IntentID: intent.ID, State: fulfillment.AttemptActive})
	f := rec.events[len(rec.events)-1]
	if f.eventType != notifications.EventTypeDownloadFailure || f.payload.Reason != "stalled" || f.payload.DedupKey != "failure:9" || len(f.payload.Episodes) != 1 {
		t.Fatalf("failure event = %#v", f)
	}
	svc.HandleFulfillmentEvent(fulfillment.EventIntentTransitioned, &fulfillment.Intent{ID: intent.ID, ExternalKey: intent.ExternalKey, State: fulfillment.IntentNeedsAttention, Reason: "no_candidates", PolicyVersion: 3})
	a := rec.events[len(rec.events)-1]
	if a.eventType != notifications.EventTypeManualInteraction || a.payload.DedupKey != fmt.Sprintf("attention:%d:3", intent.ID) {
		t.Fatalf("attention event = %#v", a)
	}
}

func TestSeriesRemovalEmitsDeleteOnceRemovalCommits(t *testing.T) {
	rec := &recordingNotifier{}
	svc, _ := notificationServiceFixture(t, rec)
	show, err := svc.repo.GetByTmdbID(1396)
	if err != nil || show == nil {
		t.Fatal(err)
	}
	if _, err := svc.Remove(context.Background(), show.ID, RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	e := rec.events[len(rec.events)-1]
	if e.eventType != notifications.EventTypeSeriesDelete || e.payload.SeriesID != show.ID || e.payload.DedupKey != fmt.Sprintf("series-delete:%d", show.ID) || e.payload.DeletedFiles {
		t.Fatalf("series delete event = %#v", e)
	}
}
