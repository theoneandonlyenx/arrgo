package notifications

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestGotifyProvider_Bodies(t *testing.T) {
	cases := []struct {
		name string
		ev   Event
		want string
	}{
		{"movie import", movieImportFixture(), `{"title":"Movie Imported","message":"Heat (1995) imported successfully","priority":5}`},
		{"season pack", seasonPackFixture(), `{"title":"Episodes Imported","message":"Show - S01 - 3 episodes","priority":5}`},
		{"test", testEventFixture(), `{"title":"Test Notification","message":"This is a test notification from ArrGo.","priority":5}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, next := newRequestRecorder(t, http.StatusOK, `{"id":1}`)
			n := channelNotification(t, "Gotify", map[string]any{"serverUrl": srv.URL + "/gotify/", "appToken": "app-secret"})
			if err := (&GotifyProvider{}).Send(context.Background(), n, tc.ev); err != nil {
				t.Fatalf("Send: %v", err)
			}
			r := next()
			if r.method != http.MethodPost || r.path != "/gotify/message" {
				t.Errorf("request = %s %s, want POST /gotify/message", r.method, r.path)
			}
			if got := r.header.Get("X-Gotify-Key"); got != "app-secret" {
				t.Errorf("X-Gotify-Key = %q", got)
			}
			assertJSONBody(t, r.body, tc.want)
		})
	}
}

func TestGotifyProvider_ZeroPriorityIsKept(t *testing.T) {
	srv, next := newRequestRecorder(t, http.StatusOK, "")
	n := channelNotification(t, "Gotify", map[string]any{"serverUrl": srv.URL, "appToken": "t", "priority": 0})
	if err := (&GotifyProvider{}).Send(context.Background(), n, testEventFixture()); err != nil {
		t.Fatalf("Send: %v", err)
	}
	assertJSONBody(t, next().body, `{"title":"Test Notification","message":"This is a test notification from ArrGo.","priority":0}`)
}

func TestGotifyProvider_ErrorOmitsToken(t *testing.T) {
	srv, _ := newRequestRecorder(t, http.StatusUnauthorized, `{"error":"Unauthorized","errorDescription":"token app-secret is invalid"}`)
	n := channelNotification(t, "Gotify", map[string]any{"serverUrl": srv.URL, "appToken": "app-secret"})
	err := (&GotifyProvider{}).Send(context.Background(), n, movieImportFixture())
	if err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "app-secret") {
		t.Fatalf("err = %v, want 401 without the token", err)
	}
}

func TestGotifyProvider_ValidatesConfig(t *testing.T) {
	for name, cfg := range map[string]map[string]any{
		"missing server": {"appToken": "t"},
		"missing token":  {"serverUrl": "http://gotify"},
		"bad priority":   {"serverUrl": "http://gotify", "appToken": "t", "priority": 11},
	} {
		if err := (&GotifyProvider{}).Send(context.Background(), channelNotification(t, "Gotify", cfg), testEventFixture()); err == nil {
			t.Errorf("%s: want a config error", name)
		}
	}
}
