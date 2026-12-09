package notifications

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func sendDiscord(t *testing.T, ev Event) recordedRequest {
	t.Helper()
	srv, next := newRequestRecorder(t, http.StatusNoContent, "")
	n := channelNotification(t, "Discord", DiscordConfig{WebhookURL: srv.URL + "/api/webhooks/1/secret-token", Username: "ArrGo", AvatarURL: "https://example.test/a.png"})
	if err := (&DiscordProvider{}).Send(context.Background(), n, ev); err != nil {
		t.Fatalf("Send: %v", err)
	}
	req := next()
	if req.method != http.MethodPost || req.path != "/api/webhooks/1/secret-token" {
		t.Fatalf("request = %s %s", req.method, req.path)
	}
	if ct := req.header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q", ct)
	}
	return req
}

func TestDiscordProvider_MovieImport(t *testing.T) {
	req := sendDiscord(t, Event{
		Type:    EventTypeImport,
		Subject: "Movie Imported",
		Message: "Heat (1995) imported successfully",
		Payload: &NotificationPayload{MovieID: 1, MovieTitle: "Heat", PosterURL: "https://image.test/heat.jpg", Quality: "Bluray-1080p", Release: "Heat.1995.1080p.BluRay.x264"},
	})
	assertJSONBody(t, req.body, `{
		"username": "ArrGo",
		"avatar_url": "https://example.test/a.png",
		"embeds": [{
			"title": "Movie Imported",
			"description": "Heat (1995) imported successfully",
			"color": 3066993,
			"thumbnail": {"url": "https://image.test/heat.jpg"},
			"fields": [
				{"name": "Quality", "value": "Bluray-1080p", "inline": true},
				{"name": "Release", "value": "Heat.1995.1080p.BluRay.x264", "inline": false}
			]
		}]
	}`)
}

func TestDiscordProvider_SeasonPackImportListsEpisodeRange(t *testing.T) {
	req := sendDiscord(t, Event{
		Type:    EventTypeImport,
		Subject: "Season Imported",
		Message: "Show - Season 1",
		Payload: &NotificationPayload{SeriesID: 2, SeriesTitle: "Show", SeasonNumber: 1, Quality: "WEBDL-1080p", Episodes: []EpisodeInfo{
			{SeasonNumber: 1, EpisodeNumber: 3}, {SeasonNumber: 1, EpisodeNumber: 1}, {SeasonNumber: 1, EpisodeNumber: 2},
		}},
	})
	assertJSONBody(t, req.body, `{
		"username": "ArrGo",
		"avatar_url": "https://example.test/a.png",
		"embeds": [{
			"title": "Season Imported",
			"description": "Show - Season 1",
			"color": 3066993,
			"fields": [
				{"name": "Quality", "value": "WEBDL-1080p", "inline": true},
				{"name": "Episodes", "value": "S01E01–E03", "inline": false}
			]
		}]
	}`)
}

func TestDiscordProvider_TestEventSendsSimpleEmbed(t *testing.T) {
	req := sendDiscord(t, Event{Type: EventTypeTest, Subject: "Test Notification", Message: "This is a test notification from ArrGo."})
	assertJSONBody(t, req.body, `{
		"username": "ArrGo",
		"avatar_url": "https://example.test/a.png",
		"embeds": [{"title": "Test Notification", "description": "This is a test notification from ArrGo.", "color": 9807270}]
	}`)
}

func TestDiscordProvider_ErrorHidesWebhookURL(t *testing.T) {
	srv, _ := newRequestRecorder(t, http.StatusUnauthorized, `{"message": "Invalid Webhook Token", "code": 50027}`)
	n := channelNotification(t, "Discord", DiscordConfig{WebhookURL: srv.URL + "/api/webhooks/1/secret-token"})
	err := (&DiscordProvider{}).Send(context.Background(), n, Event{Type: EventTypeTest, Subject: "T"})
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "Invalid Webhook Token") {
		t.Fatalf("err = %v, want 401 with Discord's message", err)
	}
	if strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("error leaks the webhook token: %v", err)
	}
}

func TestDiscordProvider_ErrorScrubsWebhookURLAndToken(t *testing.T) {
	srv, _ := newRequestRecorder(t, http.StatusInternalServerError, `failed for /api/webhooks/1/secret-token with secret-token`)
	n := channelNotification(t, "Discord", DiscordConfig{WebhookURL: srv.URL + "/api/webhooks/1/secret-token"})
	err := (&DiscordProvider{}).Send(context.Background(), n, Event{Type: EventTypeTest, Subject: "T"})
	if err == nil {
		t.Fatal("Send returned no error")
	}
	if strings.Contains(err.Error(), "secret-token") || strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("error leaks the webhook URL or token: %v", err)
	}
}

func TestDiscordProvider_RequiresWebhookURL(t *testing.T) {
	err := (&DiscordProvider{}).Send(context.Background(), channelNotification(t, "Discord", DiscordConfig{}), Event{Type: EventTypeTest})
	if err == nil || !strings.Contains(err.Error(), "webhookUrl") {
		t.Fatalf("err = %v", err)
	}
}

func TestDiscordProvider_ColorsAndLimits(t *testing.T) {
	cases := map[EventType]int{
		EventTypeGrab: discordBlue, EventTypeUpgrade: discordOrange, EventTypeDownloadFailure: discordRed,
		EventTypeMovieDelete: discordRed, EventTypeManualInteraction: discordYellow, EventTypeHealthIssue: discordRed,
	}
	for typ, want := range cases {
		if got := discordColor(Event{Type: typ}); got != want {
			t.Errorf("%s color = %#x, want %#x", typ, got, want)
		}
	}
	if got := discordColor(Event{Type: EventTypeHealthIssue, Payload: &NotificationPayload{HealthLevel: "warning"}}); got != discordYellow {
		t.Errorf("health warning color = %#x", got)
	}

	req := sendDiscord(t, Event{Type: EventTypeGrab, Subject: strings.Repeat("é", 300), Message: strings.Repeat("m", 5000), Payload: &NotificationPayload{Release: strings.Repeat("r", 2000)}})
	var msg discordMessage
	if err := json.Unmarshal([]byte(req.body), &msg); err != nil {
		t.Fatal(err)
	}
	e := msg.Embeds[0]
	if n := len([]rune(e.Title)); n != 256 {
		t.Errorf("title runes = %d", n)
	}
	if n := len([]rune(e.Description)); n != 4096 {
		t.Errorf("description runes = %d", n)
	}
	if n := len([]rune(e.Fields[0].Value)); n != 1024 {
		t.Errorf("field runes = %d", n)
	}
}

func TestEpisodeSpan(t *testing.T) {
	cases := []struct {
		eps  []EpisodeInfo
		want string
	}{
		{[]EpisodeInfo{{SeasonNumber: 1, EpisodeNumber: 1}, {SeasonNumber: 1, EpisodeNumber: 2}}, "S01E01–E02"},
		{[]EpisodeInfo{{SeasonNumber: 1, EpisodeNumber: 1}, {SeasonNumber: 1, EpisodeNumber: 3}}, "S01E01, S01E03"},
		{[]EpisodeInfo{{SeasonNumber: 1, EpisodeNumber: 10}, {SeasonNumber: 2, EpisodeNumber: 1}}, "S01E10, S02E01"},
		{[]EpisodeInfo{{SeasonNumber: 1, EpisodeNumber: 1}, {SeasonNumber: 1, EpisodeNumber: 1}}, "S01E01, S01E01"},
	}
	for _, c := range cases {
		if got := episodeSpan(c.eps); got != c.want {
			t.Errorf("episodeSpan(%v) = %q, want %q", c.eps, got, c.want)
		}
	}
}

func TestDiscordProvider_EnforcesTotalEmbedLimit(t *testing.T) {
	var eps []EpisodeInfo
	for i := 1; i <= 400; i++ {
		eps = append(eps, EpisodeInfo{SeasonNumber: 1, EpisodeNumber: i * 2})
	}
	req := sendDiscord(t, Event{Type: EventTypeGrab, Subject: strings.Repeat("s", 300), Message: strings.Repeat("m", 5000),
		Payload: &NotificationPayload{Quality: strings.Repeat("q", 2000), Release: strings.Repeat("r", 2000), Episodes: eps}})
	var msg discordMessage
	if err := json.Unmarshal([]byte(req.body), &msg); err != nil {
		t.Fatal(err)
	}
	if n := msg.Embeds[0].textLen(); n > 6000 {
		t.Errorf("embed text = %d chars, want <= 6000", n)
	}
}

func TestDiscordProvider_ValidatesConfig(t *testing.T) {
	for name, cfg := range map[string]DiscordConfig{
		"not http":        {WebhookURL: "ftp://x/y"},
		"long username":   {WebhookURL: "http://x/y", Username: strings.Repeat("u", 81)},
		"discord in name": {WebhookURL: "http://x/y", Username: "My DiScOrD bot"},
	} {
		if err := (&DiscordProvider{}).Send(context.Background(), channelNotification(t, "Discord", cfg), Event{Type: EventTypeTest}); err == nil {
			t.Errorf("%s: want a config error", name)
		}
	}
}

func TestDiscordProvider_DropsNonAbsoluteImageURLs(t *testing.T) {
	srv, next := newRequestRecorder(t, http.StatusNoContent, "")
	n := channelNotification(t, "Discord", DiscordConfig{WebhookURL: srv.URL, AvatarURL: "/avatar.png"})
	ev := Event{Type: EventTypeImport, Subject: "S", Payload: &NotificationPayload{PosterURL: "/poster.jpg"}}
	if err := (&DiscordProvider{}).Send(context.Background(), n, ev); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if body := next().body; strings.Contains(body, "avatar_url") || strings.Contains(body, "thumbnail") {
		t.Errorf("body carries a relative image URL: %s", body)
	}
}
