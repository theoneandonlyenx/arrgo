package notifications

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode"
)

type AppriseConfig struct {
	ServerURL string `json:"serverUrl"`
	ConfigKey string `json:"configKey"`
	URLs      string `json:"urls"`
	Tags      string `json:"tags"`
}

type AppriseProvider struct{}

func init() { register("Apprise", &AppriseProvider{}, "urls") }

func (p *AppriseProvider) Send(ctx context.Context, n *Notification, ev Event) error {
	var config AppriseConfig
	if err := decodeConfig(n, &config); err != nil {
		return err
	}
	base, err := checkChannelURL("Apprise", "serverUrl", config.ServerURL)
	if err != nil {
		return err
	}
	key := strings.TrimSpace(config.ConfigKey)
	urls := strings.TrimSpace(config.URLs)
	body := map[string]any{"title": ev.Subject, "body": ev.Message, "type": appriseType(ev)}
	var target string
	switch {
	case key != "":
		target = base + "/notify/" + url.PathEscape(key)
		if tags := strings.TrimSpace(config.Tags); tags != "" {
			body["tag"] = tags
		}
	case urls != "":
		target = base + "/notify"
		body["urls"] = urls
	default:
		return fmt.Errorf("Apprise needs a configKey or urls")
	}
	// urls may hold several comma/space separated service URLs; mask each one,
	// since a server may echo only one of them. The config key is also a
	// credential in the request path.
	secrets := append([]string{key, urls}, strings.FieldsFunc(urls, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })...)
	return scrubSecrets(sendJSON(ctx, http.MethodPost, target, body, nil), secrets...)
}

func appriseType(ev Event) string {
	switch ev.Type {
	case EventTypeImport, EventTypeUpgrade:
		return "success"
	case EventTypeDownloadFailure:
		return "failure"
	case EventTypeManualInteraction:
		return "warning"
	case EventTypeHealthIssue:
		if ev.Payload != nil && ev.Payload.HealthLevel == "warning" {
			return "warning"
		}
		return "failure"
	}
	return "info"
}
