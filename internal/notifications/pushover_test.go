package notifications

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func usePushoverServer(t *testing.T, status int, reply string) func() recordedRequest {
	t.Helper()
	srv, next := newRequestRecorder(t, status, reply)
	old := pushoverAPIURL
	pushoverAPIURL = srv.URL + "/1/messages.json"
	t.Cleanup(func() { pushoverAPIURL = old })
	return next
}

func TestPushoverProvider_Bodies(t *testing.T) {
	cases := []struct {
		name string
		ev   Event
		want string
	}{
		{"movie import", movieImportFixture(), `{"token":"app-token","user":"user-key","title":"Movie Imported","message":"Heat (1995) imported successfully","priority":1,"device":"phone,tablet","sound":"magic"}`},
		{"season pack", seasonPackFixture(), `{"token":"app-token","user":"user-key","title":"Episodes Imported","message":"Show - S01 - 3 episodes","priority":1,"device":"phone,tablet","sound":"magic"}`},
		{"test", testEventFixture(), `{"token":"app-token","user":"user-key","title":"Test Notification","message":"This is a test notification from ArrGo.","priority":1,"device":"phone,tablet","sound":"magic"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next := usePushoverServer(t, http.StatusOK, `{"status":1}`)
			n := channelNotification(t, "Pushover", PushoverConfig{APIToken: "app-token", UserKey: "user-key", Devices: " phone, ,tablet ", Priority: 1, Sound: "magic"})
			if err := (&PushoverProvider{}).Send(context.Background(), n, tc.ev); err != nil {
				t.Fatalf("Send: %v", err)
			}
			r := next()
			if r.method != http.MethodPost || r.path != "/1/messages.json" {
				t.Errorf("request = %s %s, want POST /1/messages.json", r.method, r.path)
			}
			if got := r.header.Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q", got)
			}
			assertJSONBody(t, r.body, tc.want)
		})
	}
}

func TestPushoverProvider_OmitsEmptyDeviceAndSound(t *testing.T) {
	next := usePushoverServer(t, http.StatusOK, `{"status":1}`)
	n := channelNotification(t, "Pushover", PushoverConfig{APIToken: "a", UserKey: "u"})
	if err := (&PushoverProvider{}).Send(context.Background(), n, testEventFixture()); err != nil {
		t.Fatalf("Send: %v", err)
	}
	assertJSONBody(t, next().body, `{"token":"a","user":"u","title":"Test Notification","message":"This is a test notification from ArrGo.","priority":0}`)
}

func TestPushoverProvider_ErrorSurfacesErrorsNotKeys(t *testing.T) {
	usePushoverServer(t, http.StatusBadRequest, `{"user":"invalid","errors":["user identifier is not a valid user, group, or subscribed user key: user-key"],"status":0,"token":"app-token"}`)
	n := channelNotification(t, "Pushover", PushoverConfig{APIToken: "app-token", UserKey: "user-key"})
	err := (&PushoverProvider{}).Send(context.Background(), n, movieImportFixture())
	if err == nil || !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), "user identifier is not a valid user") {
		t.Fatalf("err = %v, want 400 with Pushover's errors", err)
	}
	if strings.Contains(err.Error(), "app-token") || strings.Contains(err.Error(), "user-key") {
		t.Fatalf("error leaks a key: %v", err)
	}
}

func TestPushoverProvider_ValidatesConfig(t *testing.T) {
	for name, cfg := range map[string]PushoverConfig{
		"missing token": {UserKey: "u"},
		"missing user":  {APIToken: "a"},
		"emergency":     {APIToken: "a", UserKey: "u", Priority: 2},
		"too low":       {APIToken: "a", UserKey: "u", Priority: -3},
	} {
		if err := (&PushoverProvider{}).Send(context.Background(), channelNotification(t, "Pushover", cfg), testEventFixture()); err == nil {
			t.Errorf("%s: want a config error", name)
		}
	}
}

func TestPushoverProvider_ClipsToLimits(t *testing.T) {
	next := usePushoverServer(t, http.StatusOK, `{"status":1}`)
	n := channelNotification(t, "Pushover", PushoverConfig{APIToken: "a", UserKey: "u"})
	ev := Event{Type: EventTypeTest, Subject: strings.Repeat("é", 300), Message: strings.Repeat("m", 2000)}
	if err := (&PushoverProvider{}).Send(context.Background(), n, ev); err != nil {
		t.Fatalf("Send: %v", err)
	}
	var got struct{ Title, Message string }
	if err := json.Unmarshal([]byte(next().body), &got); err != nil {
		t.Fatal(err)
	}
	if a, b := len([]rune(got.Title)), len([]rune(got.Message)); a != 250 || b != 1024 {
		t.Errorf("title/message runes = %d/%d, want 250/1024", a, b)
	}
}
