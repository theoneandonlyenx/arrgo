package notifications

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

type PushoverConfig struct {
	APIToken string `json:"apiToken"`
	UserKey  string `json:"userKey"`
	Devices  string `json:"devices"`
	Priority int    `json:"priority"`
	Sound    string `json:"sound"`
}

type PushoverProvider struct{}

func init() { register("Pushover", &PushoverProvider{}, "apiToken", "userKey") }

var pushoverAPIURL = "https://api.pushover.net/1/messages.json"

func (p *PushoverProvider) Send(ctx context.Context, n *Notification, ev Event) error {
	var config PushoverConfig
	if err := decodeConfig(n, &config); err != nil {
		return err
	}
	if config.APIToken == "" || config.UserKey == "" {
		return fmt.Errorf("Pushover apiToken and userKey are required")
	}
	// Emergency priority (2) needs retry/expire parameters this channel does not offer.
	if config.Priority < -2 || config.Priority > 1 {
		return fmt.Errorf("Pushover priority must be between -2 and 1")
	}
	var devices []string
	for _, d := range strings.Split(config.Devices, ",") {
		if d = strings.TrimSpace(d); d != "" {
			devices = append(devices, d)
		}
	}
	body := struct {
		Token    string `json:"token"`
		User     string `json:"user"`
		Title    string `json:"title"`
		Message  string `json:"message"`
		Priority int    `json:"priority"`
		Device   string `json:"device,omitempty"`
		Sound    string `json:"sound,omitempty"`
	}{config.APIToken, config.UserKey, clip(ev.Subject, 250), clip(ev.Message, 1024), config.Priority, strings.Join(devices, ","), strings.TrimSpace(config.Sound)}
	err := sendJSON(ctx, http.MethodPost, pushoverAPIURL, body, nil)
	return scrubSecrets(err, config.APIToken, config.UserKey)
}
