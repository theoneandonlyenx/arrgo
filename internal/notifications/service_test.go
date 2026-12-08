package notifications

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

func newTestNotificationService(t *testing.T) *Service {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "notifications.db")})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return NewService(db.DB)
}

func TestNotificationWantsHonorsEnabledWhilePreservingEventFlags(t *testing.T) {
	n := &Notification{
		Enabled:                     false,
		OnGrab:                      true,
		OnImport:                    true,
		OnUpgrade:                   true,
		OnRename:                    true,
		OnMovieAdded:                true,
		OnMovieDelete:               true,
		OnMovieFileDelete:           true,
		OnMovieFileDeleteUpgrade:    true,
		OnDownloadFailure:           true,
		OnManualInteractionRequired: true,
		OnHealthIssue:               true,
		IncludeHealthWarnings:       true,
		OnApplicationUpdate:         true,
	}

	events := []Event{
		{Type: EventTypeGrab},
		{Type: EventTypeImport},
		{Type: EventTypeUpgrade},
		{Type: EventTypeRename},
		{Type: EventTypeMovieAdded},
		{Type: EventTypeMovieDelete},
		{Type: EventTypeSeriesDelete},
		{Type: EventTypeMovieFileDelete},
		{Type: EventTypeMovieFileDeleteUpgrade},
		{Type: EventTypeDownloadFailure},
		{Type: EventTypeManualInteraction},
		{Type: EventTypeHealthIssue, Payload: &NotificationPayload{HealthLevel: "warning"}},
		{Type: EventTypeApplicationUpdate},
	}

	for _, ev := range events {
		if n.Wants(ev) {
			t.Fatalf("disabled notification wanted %s", ev.Type)
		}
	}

	n.Enabled = true
	for _, ev := range events {
		if !n.Wants(ev) {
			t.Fatalf("enabled notification did not want %s", ev.Type)
		}
	}
}

func TestNotificationServicePersistsEnabledAndPreservesEventFlags(t *testing.T) {
	svc := newTestNotificationService(t)

	disabled := &Notification{
		Name:           "Migrated Discord",
		Implementation: "Discord",
		Config:         json.RawMessage(`{"webhookUrl":""}`),
		Enabled:        false,
		OnGrab:         true,
		OnImport:       true,
		OnUpgrade:      true,
	}
	if err := svc.Create(disabled); err != nil {
		t.Fatalf("Create disabled: %v", err)
	}

	got, err := svc.Get(disabled.ID)
	if err != nil || got == nil {
		t.Fatalf("Get(%d) = %+v, err=%v", disabled.ID, got, err)
	}
	if got.Enabled || !got.OnGrab || !got.OnImport || !got.OnUpgrade {
		t.Fatalf("stored disabled notification = %+v, want enabled=false with event flags intact", got)
	}
	if got.Wants(Event{Type: EventTypeGrab}) || got.Wants(Event{Type: EventTypeImport}) {
		t.Fatalf("disabled stored notification should not want events")
	}

	got.Enabled = true
	if err := svc.Update(got); err != nil {
		t.Fatalf("Update to enabled: %v", err)
	}
	reloaded, err := svc.Get(disabled.ID)
	if err != nil || reloaded == nil {
		t.Fatalf("Get after enable = %+v, err=%v", reloaded, err)
	}
	if !reloaded.Enabled || !reloaded.OnGrab || !reloaded.OnImport || !reloaded.OnUpgrade {
		t.Fatalf("re-enabled notification = %+v, want enabled=true and preserved event flags", reloaded)
	}
	if !reloaded.Wants(Event{Type: EventTypeGrab}) || !reloaded.Wants(Event{Type: EventTypeImport}) {
		t.Fatalf("re-enabled notification should want subscribed events")
	}

	all, err := svc.GetAll()
	if err != nil || len(all) != 1 || !all[0].Enabled {
		t.Fatalf("GetAll = %+v, err=%v", all, err)
	}
}
