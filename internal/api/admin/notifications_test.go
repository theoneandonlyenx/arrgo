package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"

	"github.com/go-chi/chi/v5"
)

func newAdminWithNotifications(t *testing.T) (*Handler, *notifications.Service) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "admin.db")})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc := notifications.NewService(db.DB)
	return New(nil, nil, nil, nil, nil, nil, svc, nil, nil, nil, nil), svc
}

func createNotification(t *testing.T, router http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := performIndexerRequest(t, router, http.MethodPost, "/notification", json.RawMessage(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("create status = %d, body = %s", rec.Code, rec.Body.String())
	}
	return rec
}

func TestAdminNotificationListRedactsSecrets(t *testing.T) {
	h, _ := newAdminWithNotifications(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	createNotification(t, router, `{"name":"Jellyfin","implementation":"Jellyfin","config":{"host":"jellyfin:8096","apiKey":"jf-secret","updateLibrary":true},"onImport":true}`)
	createNotification(t, router, `{"name":"Bazarr","implementation":"ArrWebhook","config":{"url":"http://bazarr:6767/api/webhook","method":"POST","username":"op","password":"bz-secret"}}`)

	listed := performIndexerRequest(t, router, http.MethodGet, "/notification", nil)
	if listed.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", listed.Code, listed.Body.String())
	}
	body := listed.Body.String()
	if strings.Contains(body, "jf-secret") || strings.Contains(body, "bz-secret") {
		t.Fatalf("list leaked secrets: %q", body)
	}

	var views []notificationView
	if err := json.Unmarshal(listed.Body.Bytes(), &views); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(views) != 2 {
		t.Fatalf("list = %d items, want 2", len(views))
	}
	var jelly, bazarr *notificationView
	for i := range views {
		if views[i].Implementation == "Jellyfin" {
			jelly = &views[i]
		}
		if views[i].Implementation == "ArrWebhook" {
			bazarr = &views[i]
		}
	}
	if jelly == nil || !slices.Contains(jelly.SavedSecrets, "apiKey") {
		t.Fatalf("Jellyfin view = %+v, want hasApiKey true", jelly)
	}
	if bazarr == nil || !slices.Contains(bazarr.SavedSecrets, "password") {
		t.Fatalf("Bazarr view = %+v, want hasPassword true", bazarr)
	}
	var jfConfig notifications.JellyfinConfig
	if err := json.Unmarshal(jelly.Config, &jfConfig); err != nil {
		t.Fatalf("decode Jellyfin config: %v", err)
	}
	if jfConfig.APIKey != "" || !jfConfig.UpdateLibrary {
		t.Fatalf("Jellyfin config = %+v, want empty apiKey with updateLibrary retained", jfConfig)
	}
	var bzConfig notifications.ArrWebhookConfig
	if err := json.Unmarshal(bazarr.Config, &bzConfig); err != nil {
		t.Fatalf("decode Bazarr config: %v", err)
	}
	if bzConfig.Password != "" || bzConfig.Username != "op" {
		t.Fatalf("Bazarr config = %+v, want empty password with username retained", bzConfig)
	}
}

func TestAdminNotificationUpdateBlankSecretRetainsStoredValue(t *testing.T) {
	h, svc := newAdminWithNotifications(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	createNotification(t, router, `{"name":"Jellyfin","implementation":"Jellyfin","config":{"host":"jellyfin:8096","apiKey":"jf-secret","updateLibrary":false},"onImport":true}`)

	// Update without a secret: blank must keep the stored key, not clear it.
	updated := performIndexerRequest(t, router, http.MethodPut, "/notification/1", json.RawMessage(`{"name":"Jellyfin","implementation":"Jellyfin","config":{"host":"other:8096","apiKey":"","updateLibrary":true},"onImport":true}`))
	if updated.Code != http.StatusOK {
		t.Fatalf("update status = %d, body = %s", updated.Code, updated.Body.String())
	}
	if body := updated.Body.String(); strings.Contains(body, "jf-secret") {
		t.Fatalf("update response leaked secret: %q", body)
	}

	stored, err := svc.Get(1)
	if err != nil || stored == nil {
		t.Fatalf("read stored notification: %v", err)
	}
	var cfg notifications.JellyfinConfig
	if err := json.Unmarshal(stored.Config, &cfg); err != nil {
		t.Fatalf("decode stored config: %v", err)
	}
	if cfg.APIKey != "jf-secret" {
		t.Fatalf("stored API key = %q, want retained secret", cfg.APIKey)
	}
	if cfg.Host != "other:8096" || !cfg.UpdateLibrary {
		t.Fatalf("stored config = %+v, want non-secret fields updated", cfg)
	}

	performIndexerRequest(t, router, http.MethodPut, "/notification/1", json.RawMessage(`{"name":"Jellyfin","implementation":"Jellyfin","config":{"host":"other:8096","apiKey":"new-secret","updateLibrary":true},"onImport":true}`))
	stored, err = svc.Get(1)
	if err != nil || stored == nil {
		t.Fatalf("read stored notification: %v", err)
	}
	if err := json.Unmarshal(stored.Config, &cfg); err != nil {
		t.Fatalf("decode stored config: %v", err)
	}
	if cfg.APIKey != "new-secret" {
		t.Fatalf("stored API key = %q, want replaced secret", cfg.APIKey)
	}
}

func TestAdminNotificationEnabledDefaultAndToggle(t *testing.T) {
	h, svc := newAdminWithNotifications(t)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	// Omitting enabled on create defaults to true for backward compatibility.
	createdDefault := createNotification(t, router, `{"name":"DefaultOn","implementation":"Discord","config":{"webhookUrl":"https://discord.example/1"},"onGrab":true}`)
	var defaultView notificationView
	if err := json.Unmarshal(createdDefault.Body.Bytes(), &defaultView); err != nil {
		t.Fatalf("decode created default view: %v", err)
	}
	if !defaultView.Enabled || !defaultView.OnGrab {
		t.Fatalf("default create view = %+v, want enabled=true onGrab=true", defaultView)
	}

	// Explicit enabled=false persists disabled while keeping event toggles.
	createdOff := createNotification(t, router, `{"name":"MigratedOff","implementation":"Discord","config":{"webhookUrl":""},"enabled":false,"onGrab":true,"onImport":true}`)
	var offView notificationView
	if err := json.Unmarshal(createdOff.Body.Bytes(), &offView); err != nil {
		t.Fatalf("decode created off view: %v", err)
	}
	if offView.Enabled || !offView.OnGrab || !offView.OnImport {
		t.Fatalf("disabled create view = %+v, want enabled=false with event flags preserved", offView)
	}

	// Omitting enabled on update preserves the stored enabled flag (false).
	updatedOmit := performIndexerRequest(t, router, http.MethodPut, "/notification/2", json.RawMessage(`{"name":"MigratedOffRenamed","implementation":"Discord","config":{"webhookUrl":"https://discord.example/2"},"onGrab":true,"onImport":true}`))
	if updatedOmit.Code != http.StatusOK {
		t.Fatalf("update omit status = %d, body = %s", updatedOmit.Code, updatedOmit.Body.String())
	}
	stored, err := svc.Get(2)
	if err != nil || stored == nil {
		t.Fatalf("get notification 2: %v", err)
	}
	if stored.Enabled || stored.Name != "MigratedOffRenamed" || !stored.OnGrab || !stored.OnImport {
		t.Fatalf("stored after omit update = %+v, want enabled=false preserved", stored)
	}

	// Explicit enabled=true turns the channel on with its event toggles intact.
	updatedOn := performIndexerRequest(t, router, http.MethodPut, "/notification/2", json.RawMessage(`{"name":"MigratedOffRenamed","implementation":"Discord","config":{"webhookUrl":""},"enabled":true,"onGrab":true,"onImport":true}`))
	if updatedOn.Code != http.StatusOK {
		t.Fatalf("update enable status = %d, body = %s", updatedOn.Code, updatedOn.Body.String())
	}
	var onView notificationView
	if err := json.Unmarshal(updatedOn.Body.Bytes(), &onView); err != nil {
		t.Fatalf("decode enabled view: %v", err)
	}
	if !onView.Enabled || !onView.OnGrab || !onView.OnImport {
		t.Fatalf("enabled view = %+v, want enabled=true with event flags preserved", onView)
	}
}
