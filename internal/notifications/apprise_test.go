package notifications

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestAppriseProvider_ConfigKeyBodies(t *testing.T) {
	cases := []struct {
		name string
		ev   Event
		want string
	}{
		{"movie import", movieImportFixture(), `{"title":"Movie Imported","body":"Heat (1995) imported successfully","type":"success","tag":"media,admin"}`},
		{"season pack", seasonPackFixture(), `{"title":"Episodes Imported","body":"Show - S01 - 3 episodes","type":"success","tag":"media,admin"}`},
		{"test", testEventFixture(), `{"title":"Test Notification","body":"This is a test notification from ArrGo.","type":"info","tag":"media,admin"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, next := newRequestRecorder(t, http.StatusOK, "")
			n := channelNotification(t, "Apprise", AppriseConfig{ServerURL: srv.URL + "/apprise", ConfigKey: "arr go/1", Tags: "media,admin"})
			if err := (&AppriseProvider{}).Send(context.Background(), n, tc.ev); err != nil {
				t.Fatalf("Send: %v", err)
			}
			r := next()
			if r.method != http.MethodPost || r.path != "/apprise/notify/arr%20go%2F1" {
				t.Errorf("request = %s %s, want POST /apprise/notify/arr%%20go%%2F1", r.method, r.path)
			}
			assertJSONBody(t, r.body, tc.want)
		})
	}
}

func TestAppriseProvider_StatelessBodies(t *testing.T) {
	cases := []struct {
		name string
		ev   Event
		want string
	}{
		{"movie import", movieImportFixture(), `{"urls":"tgram://bot-secret/123","title":"Movie Imported","body":"Heat (1995) imported successfully","type":"success"}`},
		{"season pack", seasonPackFixture(), `{"urls":"tgram://bot-secret/123","title":"Episodes Imported","body":"Show - S01 - 3 episodes","type":"success"}`},
		{"test", testEventFixture(), `{"urls":"tgram://bot-secret/123","title":"Test Notification","body":"This is a test notification from ArrGo.","type":"info"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, next := newRequestRecorder(t, http.StatusOK, "")
			n := channelNotification(t, "Apprise", AppriseConfig{ServerURL: srv.URL, URLs: "tgram://bot-secret/123", Tags: "ignored-without-key"})
			if err := (&AppriseProvider{}).Send(context.Background(), n, tc.ev); err != nil {
				t.Fatalf("Send: %v", err)
			}
			r := next()
			if r.method != http.MethodPost || r.path != "/notify" {
				t.Errorf("request = %s %s, want POST /notify", r.method, r.path)
			}
			assertJSONBody(t, r.body, tc.want)
		})
	}
}

func TestAppriseType(t *testing.T) {
	cases := map[string]struct {
		ev   Event
		want string
	}{
		"upgrade":        {Event{Type: EventTypeUpgrade}, "success"},
		"failure":        {Event{Type: EventTypeDownloadFailure}, "failure"},
		"removal":        {Event{Type: EventTypeMovieDelete}, "info"},
		"file delete":    {Event{Type: EventTypeMovieFileDelete}, "info"},
		"manual":         {Event{Type: EventTypeManualInteraction}, "warning"},
		"health error":   {Event{Type: EventTypeHealthIssue, Payload: &NotificationPayload{HealthLevel: "error"}}, "failure"},
		"health warning": {Event{Type: EventTypeHealthIssue, Payload: &NotificationPayload{HealthLevel: "warning"}}, "warning"},
		"grab":           {Event{Type: EventTypeGrab}, "info"},
	}
	for name, tc := range cases {
		if got := appriseType(tc.ev); got != tc.want {
			t.Errorf("%s: type = %q, want %q", name, got, tc.want)
		}
	}
}

func TestAppriseProvider_ErrorOmitsURLs(t *testing.T) {
	srv, _ := newRequestRecorder(t, http.StatusFailedDependency, "failed to notify tgram://bot-secret/123")
	n := channelNotification(t, "Apprise", AppriseConfig{ServerURL: srv.URL, URLs: "tgram://bot-secret/123"})
	err := (&AppriseProvider{}).Send(context.Background(), n, movieImportFixture())
	if err == nil || !strings.Contains(err.Error(), "424") || strings.Contains(err.Error(), "bot-secret") {
		t.Fatalf("err = %v, want 424 without the Apprise URLs", err)
	}
}

func TestAppriseProvider_ValidatesConfig(t *testing.T) {
	for name, cfg := range map[string]AppriseConfig{
		"missing server":     {URLs: "json://x"},
		"no key and no urls": {ServerURL: "http://apprise"},
		"blank key and urls": {ServerURL: "http://apprise", ConfigKey: " ", URLs: " "},
	} {
		if err := (&AppriseProvider{}).Send(context.Background(), channelNotification(t, "Apprise", cfg), testEventFixture()); err == nil {
			t.Errorf("%s: want a config error", name)
		}
	}
}

func TestAppriseProvider_ErrorOmitsEachOfSeveralURLs(t *testing.T) {
	srv, _ := newRequestRecorder(t, http.StatusFailedDependency, "failed to notify json://second-secret/x")
	n := channelNotification(t, "Apprise", AppriseConfig{ServerURL: srv.URL, URLs: "tgram://first-secret/1, json://second-secret/x"})
	err := (&AppriseProvider{}).Send(context.Background(), n, movieImportFixture())
	if err == nil || !strings.Contains(err.Error(), "424") || strings.Contains(err.Error(), "second-secret") {
		t.Fatalf("err = %v, want 424 without the second URL", err)
	}
}
