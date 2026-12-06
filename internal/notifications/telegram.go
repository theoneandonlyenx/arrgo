package notifications

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// telegramAPIBase is a var so tests can point it at an httptest server.
var telegramAPIBase = "https://api.telegram.org"

var telegramTokenRe = regexp.MustCompile(`^\d+:[\w-]+$`)

type TelegramConfig struct {
	BotToken     string     `json:"botToken"`
	ChatID       telegramID `json:"chatId"`
	TopicID      telegramID `json:"topicId"`
	SendSilently bool       `json:"sendSilently"`
}

// telegramID accepts a JSON string or number: chat ids are numeric or
// "@channelname", and form inputs may send either.
type telegramID string

func (id *telegramID) UnmarshalJSON(b []byte) error {
	if bytes.Equal(b, []byte("null")) {
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*id = telegramID(strings.TrimSpace(s))
		return nil
	}
	var num json.Number
	if err := json.Unmarshal(b, &num); err != nil {
		return fmt.Errorf("expected a string or number: %w", err)
	}
	*id = telegramID(num.String())
	return nil
}

type TelegramProvider struct{}

func init() { register("Telegram", &TelegramProvider{}, "botToken") }

type telegramMessage struct {
	ChatID              string `json:"chat_id"`
	Text                string `json:"text"`
	ParseMode           string `json:"parse_mode"`
	MessageThreadID     int    `json:"message_thread_id,omitempty"`
	DisableNotification bool   `json:"disable_notification,omitempty"`
}

func (p *TelegramProvider) Send(ctx context.Context, n *Notification, ev Event) error {
	var cfg TelegramConfig
	if err := decodeConfig(n, &cfg); err != nil {
		return err
	}
	token := strings.TrimSpace(cfg.BotToken)
	if token == "" || cfg.ChatID == "" {
		return fmt.Errorf("Telegram needs a bot token and a chat id")
	}
	if !telegramTokenRe.MatchString(token) {
		return fmt.Errorf("Telegram bot token must look like 123456:ABC-DEF")
	}
	msg := telegramMessage{
		ChatID: string(cfg.ChatID),
		// Telegram counts the 4096 limit after parsing, so clip the raw text
		// before escaping: 256 + 3800 stays under it.
		Text:                "<b>" + html.EscapeString(clip(ev.Subject, 256)) + "</b>\n" + html.EscapeString(clip(ev.Message, 3800)),
		ParseMode:           "HTML",
		DisableNotification: cfg.SendSilently,
	}
	if cfg.TopicID != "" {
		topic, err := strconv.Atoi(string(cfg.TopicID))
		if err != nil {
			return fmt.Errorf("Telegram topic id must be a number")
		}
		msg.MessageThreadID = topic
	}
	err := sendJSON(ctx, http.MethodPost, telegramAPIBase+"/bot"+token+"/sendMessage", msg, nil)
	if err != nil {
		// The token is part of the URL path; keep it out of anything echoed back.
		return fmt.Errorf("send Telegram message: %w", scrubSecrets(err, token))
	}
	return nil
}
