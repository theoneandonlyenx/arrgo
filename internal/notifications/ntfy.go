package notifications

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

type NtfyConfig struct {
	ServerURL string `json:"serverUrl"`
	Topic     string `json:"topic"`
	Token     string `json:"token"`
	Priority  int    `json:"priority"`
}

type NtfyProvider struct{}

var ntfyTopicRe = regexp.MustCompile(`^[-_A-Za-z0-9]{1,64}$`)

func init() { register("Ntfy", &NtfyProvider{}, "token") }

type ntfyMessage struct {
	Topic    string   `json:"topic"`
	Title    string   `json:"title"`
	Message  string   `json:"message"`
	Priority int      `json:"priority"`
	Tags     []string `json:"tags"`
}

// Send uses ntfy's JSON publish API (POST to the server root) rather than
// headers, so non-ASCII titles need no RFC 2047 encoding.
func (p *NtfyProvider) Send(ctx context.Context, n *Notification, ev Event) error {
	var cfg NtfyConfig
	if err := decodeConfig(n, &cfg); err != nil {
		return err
	}
	topic := strings.TrimSpace(cfg.Topic)
	if !ntfyTopicRe.MatchString(topic) {
		return fmt.Errorf("Ntfy topic must be 1-64 letters, digits, - or _")
	}
	server := cmp.Or(strings.TrimSpace(cfg.ServerURL), "https://ntfy.sh")
	server, err := checkChannelURL("Ntfy", "serverUrl", server)
	if err != nil {
		return err
	}
	priority := cfg.Priority
	if priority == 0 {
		priority = 3
	}
	if priority < 1 || priority > 5 {
		return fmt.Errorf("Ntfy priority must be between 1 and 5")
	}
	header := http.Header{}
	token := strings.TrimSpace(cfg.Token)
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	msg := ntfyMessage{Topic: topic, Title: ev.Subject, Message: ev.Message, Priority: priority, Tags: []string{ntfyTag(ev)}}
	if err := sendJSON(ctx, http.MethodPost, server, msg, header); err != nil {
		return fmt.Errorf("send ntfy message: %w", scrubSecrets(err, token))
	}
	return nil
}

// ntfyTag picks the emoji shortcode ntfy shows before the title.
func ntfyTag(ev Event) string {
	switch ev.Type {
	case EventTypeImport:
		return "white_check_mark"
	case EventTypeGrab:
		return "arrow_down"
	case EventTypeUpgrade:
		return "arrow_up"
	case EventTypeDownloadFailure:
		return "x"
	case EventTypeMovieDelete, EventTypeSeriesDelete, EventTypeMovieFileDelete, EventTypeMovieFileDeleteUpgrade:
		return "wastebasket"
	case EventTypeManualInteraction:
		return "warning"
	case EventTypeHealthIssue:
		if ev.Payload != nil && ev.Payload.HealthLevel == "warning" {
			return "warning"
		}
		return "rotating_light"
	case EventTypeTest:
		return "bell"
	}
	return "information_source"
}
