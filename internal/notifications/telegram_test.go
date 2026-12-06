package notifications

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const telegramTestToken = "123456:ABC-secret"

func sendTelegram(t *testing.T, cfg string, ev Event) recordedRequest {
	t.Helper()
	srv, next := newRequestRecorder(t, http.StatusOK, `{"ok":true}`)
	orig := telegramAPIBase
	telegramAPIBase = srv.URL
	t.Cleanup(func() { telegramAPIBase = orig })
	n := &Notification{Implementation: "Telegram", Config: json.RawMessage(cfg)}
	if err := (&TelegramProvider{}).Send(context.Background(), n, ev); err != nil {
		t.Fatalf("Send: %v", err)
	}
	req := next()
	if req.method != http.MethodPost || req.path != "/bot"+telegramTestToken+"/sendMessage" {
		t.Fatalf("request = %s %s", req.method, req.path)
	}
	if ct := req.header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q", ct)
	}
	return req
}

func TestTelegramProvider_MovieImportEscapesHTML(t *testing.T) {
	req := sendTelegram(t, `{"botToken":"`+telegramTestToken+`","chatId":"-100200300"}`, Event{
		Type:    EventTypeImport,
		Subject: "Movie Imported",
		Message: "Tom & Jerry <2025> imported",
		Payload: &NotificationPayload{MovieID: 1, MovieTitle: "Tom & Jerry"},
	})
	assertJSONBody(t, req.body, `{
		"chat_id": "-100200300",
		"text": "<b>Movie Imported</b>\nTom &amp; Jerry &lt;2025&gt; imported",
		"parse_mode": "HTML"
	}`)
}

func TestTelegramProvider_SeasonPackToTopicSilently(t *testing.T) {
	req := sendTelegram(t, `{"botToken":"`+telegramTestToken+`","chatId":-100200300,"topicId":"42","sendSilently":true}`, Event{
		Type:    EventTypeImport,
		Subject: "Season Imported",
		Message: "Show - S01E01–E10",
		Payload: &NotificationPayload{SeriesID: 2, Episodes: []EpisodeInfo{{SeasonNumber: 1, EpisodeNumber: 1}, {SeasonNumber: 1, EpisodeNumber: 2}}},
	})
	assertJSONBody(t, req.body, `{
		"chat_id": "-100200300",
		"text": "<b>Season Imported</b>\nShow - S01E01–E10",
		"parse_mode": "HTML",
		"message_thread_id": 42,
		"disable_notification": true
	}`)
}

func TestTelegramProvider_TestEvent(t *testing.T) {
	req := sendTelegram(t, `{"botToken":"`+telegramTestToken+`","chatId":"@mychannel","topicId":7}`, Event{Type: EventTypeTest, Subject: "Test Notification", Message: "This is a test notification from ArrGo."})
	assertJSONBody(t, req.body, `{
		"chat_id": "@mychannel",
		"text": "<b>Test Notification</b>\nThis is a test notification from ArrGo.",
		"parse_mode": "HTML",
		"message_thread_id": 7
	}`)
}

func TestTelegramProvider_ErrorShowsDescriptionNotToken(t *testing.T) {
	srv, _ := newRequestRecorder(t, http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found (bot `+telegramTestToken+`)"}`)
	orig := telegramAPIBase
	telegramAPIBase = srv.URL
	t.Cleanup(func() { telegramAPIBase = orig })
	n := &Notification{Implementation: "Telegram", Config: json.RawMessage(`{"botToken":"` + telegramTestToken + `","chatId":"1"}`)}
	err := (&TelegramProvider{}).Send(context.Background(), n, Event{Type: EventTypeTest, Subject: "T"})
	if err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Fatalf("err = %v, want Telegram's description", err)
	}
	if strings.Contains(err.Error(), telegramTestToken) || strings.Contains(err.Error(), "ABC-secret") {
		t.Fatalf("error leaks the bot token: %v", err)
	}
}

func TestTelegramProvider_ValidatesConfig(t *testing.T) {
	for _, cfg := range []string{`{"chatId":"1"}`, `{"botToken":"x"}`} {
		n := &Notification{Implementation: "Telegram", Config: json.RawMessage(cfg)}
		err := (&TelegramProvider{}).Send(context.Background(), n, Event{Type: EventTypeTest})
		if err == nil || !strings.Contains(err.Error(), "bot token and a chat id") {
			t.Errorf("config %s: err = %v", cfg, err)
		}
	}
	n := &Notification{Implementation: "Telegram", Config: json.RawMessage(`{"botToken":"` + telegramTestToken + `","chatId":"1","topicId":"general"}`)}
	if err := (&TelegramProvider{}).Send(context.Background(), n, Event{Type: EventTypeTest}); err == nil || !strings.Contains(err.Error(), "topic id") {
		t.Errorf("non-numeric topic: err = %v", err)
	}
}

func TestTelegramProvider_RejectsMalformedToken(t *testing.T) {
	n := &Notification{Implementation: "Telegram", Config: json.RawMessage(`{"botToken":"not a token","chatId":"1"}`)}
	err := (&TelegramProvider{}).Send(context.Background(), n, Event{Type: EventTypeTest})
	if err == nil || !strings.Contains(err.Error(), "bot token must look like") || strings.Contains(err.Error(), "not a token") {
		t.Fatalf("err = %v", err)
	}
}

func TestTelegramProvider_ClipsLongMessage(t *testing.T) {
	req := sendTelegram(t, `{"botToken":"`+telegramTestToken+`","chatId":"1"}`, Event{Type: EventTypeTest, Subject: "S", Message: strings.Repeat("m", 5000)})
	var msg telegramMessage
	if err := json.Unmarshal([]byte(req.body), &msg); err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(msg.Text)); n > 4096 {
		t.Errorf("text runes = %d, want <= 4096", n)
	}
}
