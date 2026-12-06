package notifications

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestWebhookProvider_Bodies(t *testing.T) {
	webhookNow = func() time.Time { return time.Date(2026, 12, 6, 13, 4, 5, 0, time.FixedZone("CET", 3600)) }
	t.Cleanup(func() { webhookNow = time.Now })
	cases := []struct {
		name string
		ev   Event
		want string
	}{
		{"movie import", movieImportFixture(), `{"eventType":"OnImport","instanceName":"ArrGo","subject":"Movie Imported","message":"Heat (1995) imported successfully","timestamp":"2026-12-06T12:04:05Z",
			"payload":{"movieId":7,"movieTitle":"Heat","movieYear":1995,"tmdbId":949,"quality":"Bluray-1080p","files":[{"id":11,"path":"/movies/Heat (1995)/Heat.mkv","sizeBytes":1000}]}}`},
		{"season pack", seasonPackFixture(), `{"eventType":"OnImport","instanceName":"ArrGo","subject":"Episodes Imported","message":"Show - S01 - 3 episodes","timestamp":"2026-12-06T12:04:05Z",
			"payload":{"seriesId":3,"seriesTitle":"Show","tvdbId":81189,"seasonNumber":1,
			"episodes":[{"id":21,"seasonNumber":1,"episodeNumber":1,"title":"Pilot"},{"id":22,"seasonNumber":1,"episodeNumber":2},{"id":23,"seasonNumber":1,"episodeNumber":3}],
			"files":[{"id":31,"path":"/tv/Show/S01E01.mkv"},{"id":32,"path":"/tv/Show/S01E02.mkv"},{"id":33,"path":"/tv/Show/S01E03.mkv"}]}}`},
		{"test", testEventFixture(), `{"eventType":"Test","instanceName":"ArrGo","subject":"Test Notification","message":"This is a test notification from ArrGo.","timestamp":"2026-12-06T12:04:05Z","payload":null}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, next := newRequestRecorder(t, http.StatusOK, "")
			n := channelNotification(t, "Webhook", WebhookConfig{URL: srv.URL + "/hooks/arrgo", Method: "put", Username: "bob", Password: "hunter2"})
			if err := (&WebhookProvider{}).Send(context.Background(), n, tc.ev); err != nil {
				t.Fatalf("Send: %v", err)
			}
			r := next()
			if r.method != http.MethodPut || r.path != "/hooks/arrgo" {
				t.Errorf("request = %s %s, want PUT /hooks/arrgo", r.method, r.path)
			}
			if got := r.header.Get("Authorization"); got != "Basic Ym9iOmh1bnRlcjI=" {
				t.Errorf("Authorization = %q", got)
			}
			if got := r.header.Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q", got)
			}
			assertJSONBody(t, r.body, tc.want)
		})
	}
}

func TestWebhookProvider_DefaultsToPOSTWithoutAuth(t *testing.T) {
	srv, next := newRequestRecorder(t, http.StatusNoContent, "")
	n := channelNotification(t, "Webhook", WebhookConfig{URL: srv.URL})
	if err := (&WebhookProvider{}).Send(context.Background(), n, testEventFixture()); err != nil {
		t.Fatalf("Send: %v", err)
	}
	r := next()
	if r.method != http.MethodPost || r.header.Get("Authorization") != "" {
		t.Errorf("got %s with Authorization %q, want POST without auth", r.method, r.header.Get("Authorization"))
	}
}

func TestWebhookProvider_ErrorOmitsSecrets(t *testing.T) {
	srv, _ := newRequestRecorder(t, http.StatusUnauthorized, "bad credentials bob:hunter2")
	n := channelNotification(t, "Webhook", WebhookConfig{URL: srv.URL + "/hook?token=url-secret", Username: "bob", Password: "hunter2"})
	err := (&WebhookProvider{}).Send(context.Background(), n, movieImportFixture())
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v, want 401", err)
	}
	if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "url-secret") {
		t.Fatalf("error leaks a secret: %v", err)
	}
}

func TestWebhookProvider_ValidatesConfig(t *testing.T) {
	for name, cfg := range map[string]WebhookConfig{
		"missing url":  {},
		"not http":     {URL: "ftp://example.com/x"},
		"bad method":   {URL: "http://example.com", Method: "GET"},
		"relative url": {URL: "/hook"},
	} {
		if err := (&WebhookProvider{}).Send(context.Background(), channelNotification(t, "Webhook", cfg), testEventFixture()); err == nil {
			t.Errorf("%s: want a config error", name)
		}
	}
}

func TestWebhookProvider_ErrorMasksEchoedCredentialAndQuery(t *testing.T) {
	srv, _ := newRequestRecorder(t, http.StatusBadRequest, "echo Ym9iOmh1bnRlcjI= and url-secret")
	n := channelNotification(t, "Webhook", WebhookConfig{URL: srv.URL + "/hook?token=url-secret", Username: "bob", Password: "hunter2"})
	err := (&WebhookProvider{}).Send(context.Background(), n, testEventFixture())
	if err == nil || strings.Contains(err.Error(), "Ym9iOmh1bnRlcjI=") || strings.Contains(err.Error(), "url-secret") {
		t.Fatalf("err = %v, want echoed credential and query value masked", err)
	}
}
