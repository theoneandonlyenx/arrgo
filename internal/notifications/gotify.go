package notifications

import (
	"context"
	"fmt"
	"net/http"
)

type GotifyConfig struct {
	ServerURL string `json:"serverUrl"`
	AppToken  string `json:"appToken"`
	// Priority is a pointer because 0 is a valid Gotify priority; unset means 5.
	Priority *int `json:"priority"`
}

type GotifyProvider struct{}

func init() { register("Gotify", &GotifyProvider{}, "appToken") }

func (p *GotifyProvider) Send(ctx context.Context, n *Notification, ev Event) error {
	var config GotifyConfig
	if err := decodeConfig(n, &config); err != nil {
		return err
	}
	base, err := checkChannelURL("Gotify", "serverUrl", config.ServerURL)
	if err != nil {
		return err
	}
	if config.AppToken == "" {
		return fmt.Errorf("Gotify appToken is required")
	}
	priority := 5
	if config.Priority != nil {
		priority = *config.Priority
	}
	if priority < 0 || priority > 10 {
		return fmt.Errorf("Gotify priority must be between 0 and 10")
	}
	header := http.Header{}
	header.Set("X-Gotify-Key", config.AppToken)
	body := map[string]any{"title": ev.Subject, "message": ev.Message, "priority": priority}
	return scrubSecrets(sendJSON(ctx, http.MethodPost, base+"/message", body, header), config.AppToken)
}
