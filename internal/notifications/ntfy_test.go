package notifications

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func sendNtfy(t *testing.T, cfg NtfyConfig, ev Event) recordedRequest {
	t.Helper()
	srv, next := newRequestRecorder(t, http.StatusOK, `{"id":"x"}`)
	if cfg.ServerURL == "" {
		cfg.ServerURL = srv.URL + "/"
	}
	if err := (&NtfyProvider{}).Send(context.Background(), channelNotification(t, "Ntfy", cfg), ev); err != nil {
		t.Fatalf("Send: %v", err)
	}
	req := next()
	if req.method != http.MethodPost || req.path != "/" {
		t.Fatalf("request = %s %s", req.method, req.path)
	}
	if ct := req.header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q", ct)
	}
	return req
}

func TestNtfyProvider_MovieImportWithToken(t *testing.T) {
	req := sendNtfy(t, NtfyConfig{Topic: "arrgo", Token: "tk_secret", Priority: 4}, Event{
		Type:    EventTypeImport,
		Subject: "Film importé: Amélie",
		Message: "Amélie (2001) imported successfully",
		Payload: &NotificationPayload{MovieID: 1, MovieTitle: "Amélie"},
	})
	if got := req.header.Get("Authorization"); got != "Bearer tk_secret" {
		t.Errorf("Authorization = %q", got)
	}
	assertJSONBody(t, req.body, `{
		"topic": "arrgo",
		"title": "Film importé: Amélie",
		"message": "Amélie (2001) imported successfully",
		"priority": 4,
		"tags": ["white_check_mark"]
	}`)
}

func TestNtfyProvider_SeasonPackImport(t *testing.T) {
	req := sendNtfy(t, NtfyConfig{Topic: "tv_shows"}, Event{
		Type:    EventTypeImport,
		Subject: "Season Imported",
		Message: "Show - S01E01–E10",
		Payload: &NotificationPayload{SeriesID: 2, Episodes: []EpisodeInfo{{SeasonNumber: 1, EpisodeNumber: 1}, {SeasonNumber: 1, EpisodeNumber: 2}}},
	})
	if got := req.header.Get("Authorization"); got != "" {
		t.Errorf("Authorization = %q, want none", got)
	}
	assertJSONBody(t, req.body, `{
		"topic": "tv_shows",
		"title": "Season Imported",
		"message": "Show - S01E01–E10",
		"priority": 3,
		"tags": ["white_check_mark"]
	}`)
}

func TestNtfyProvider_TestEvent(t *testing.T) {
	req := sendNtfy(t, NtfyConfig{Topic: "arrgo"}, Event{Type: EventTypeTest, Subject: "Test Notification", Message: "This is a test notification from ArrGo."})
	assertJSONBody(t, req.body, `{
		"topic": "arrgo",
		"title": "Test Notification",
		"message": "This is a test notification from ArrGo.",
		"priority": 3,
		"tags": ["bell"]
	}`)
}

func TestNtfyProvider_ErrorHidesToken(t *testing.T) {
	srv, _ := newRequestRecorder(t, http.StatusForbidden, `{"code":40301,"http":403,"error":"forbidden"}`)
	n := channelNotification(t, "Ntfy", NtfyConfig{ServerURL: srv.URL, Topic: "arrgo", Token: "tk_secret"})
	err := (&NtfyProvider{}).Send(context.Background(), n, Event{Type: EventTypeTest, Subject: "T"})
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err = %v, want 403", err)
	}
	if strings.Contains(err.Error(), "tk_secret") {
		t.Fatalf("error leaks the token: %v", err)
	}
}

func TestNtfyProvider_ValidatesConfig(t *testing.T) {
	for _, cfg := range []NtfyConfig{{}, {Topic: "x", Priority: 6}, {Topic: "has space"}, {Topic: "ok", ServerURL: "ftp://x"}} {
		if err := (&NtfyProvider{}).Send(context.Background(), channelNotification(t, "Ntfy", cfg), Event{Type: EventTypeTest}); err == nil {
			t.Errorf("config %+v: want an error", cfg)
		}
	}
}

func TestNtfyTag(t *testing.T) {
	cases := map[EventType]string{
		EventTypeGrab: "arrow_down", EventTypeUpgrade: "arrow_up", EventTypeDownloadFailure: "x",
		EventTypeMovieFileDelete: "wastebasket", EventTypeManualInteraction: "warning", EventTypeHealthIssue: "rotating_light",
	}
	for typ, want := range cases {
		if got := ntfyTag(Event{Type: typ}); got != want {
			t.Errorf("%s tag = %q, want %q", typ, got, want)
		}
	}
}
