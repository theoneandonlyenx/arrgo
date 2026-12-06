package notifications

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type WebhookConfig struct {
	URL      string `json:"url"`
	Method   string `json:"method"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// WebhookBody is the generic Webhook channel's JSON body, ArrGo's own schema
// (not Radarr/Sonarr's; that is the ArrWebhook channel):
//
//	eventType    the EventType string, e.g. "OnImport"; "Test" for the test button
//	instanceName always "ArrGo"
//	subject      short human title, e.g. "Movie Imported"
//	message      human text, e.g. "Heat (1995) imported successfully"
//	timestamp    send time, RFC 3339 in UTC
//	payload      NotificationPayload, or null (Test, some health events)
type WebhookBody struct {
	EventType    string               `json:"eventType"`
	InstanceName string               `json:"instanceName"`
	Subject      string               `json:"subject"`
	Message      string               `json:"message"`
	Timestamp    string               `json:"timestamp"`
	Payload      *NotificationPayload `json:"payload"`
}

type WebhookProvider struct{}

func init() { register("Webhook", &WebhookProvider{}, "password") }

var webhookNow = time.Now

func (p *WebhookProvider) Send(ctx context.Context, n *Notification, ev Event) error {
	var config WebhookConfig
	if err := decodeConfig(n, &config); err != nil {
		return err
	}
	target, err := checkChannelURL("Webhook", "url", config.URL)
	if err != nil {
		return err
	}
	method := strings.ToUpper(strings.TrimSpace(config.Method))
	switch method {
	case "":
		method = http.MethodPost
	case http.MethodPost, http.MethodPut:
	default:
		return fmt.Errorf("Webhook method must be POST or PUT")
	}
	body := WebhookBody{
		EventType:    string(ev.Type),
		InstanceName: "ArrGo",
		Subject:      ev.Subject,
		Message:      ev.Message,
		Timestamp:    webhookNow().UTC().Format(time.RFC3339),
		Payload:      ev.Payload,
	}
	header := http.Header{}
	secrets := []string{config.Password}
	if config.Username != "" || config.Password != "" {
		cred := base64.StdEncoding.EncodeToString([]byte(config.Username + ":" + config.Password))
		header.Set("Authorization", "Basic "+cred)
		secrets = append(secrets, cred)
	}
	if u, err := url.Parse(target); err == nil {
		for _, vs := range u.Query() {
			secrets = append(secrets, vs...)
		}
	}
	return scrubSecrets(sendJSON(ctx, method, target, body, header), secrets...)
}
