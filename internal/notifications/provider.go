package notifications

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

var httpClient = &http.Client{Timeout: 10 * time.Second}

// Provider delivers one event to one channel. A Test event must exercise the
// real delivery path (or the connection), so the test button proves the setup.
type Provider interface {
	Send(ctx context.Context, n *Notification, ev Event) error
}

type registration struct {
	provider Provider
	secrets  []string
}

var registry = map[string]registration{}

// register is called from each provider file's init. secrets are the config
// JSON keys that are write-only: never echoed to the UI, kept when left blank.
func register(implementation string, p Provider, secrets ...string) {
	registry[implementation] = registration{provider: p, secrets: secrets}
}

func GetProvider(implementation string) (Provider, error) {
	r, ok := registry[implementation]
	if !ok {
		return nil, fmt.Errorf("unknown implementation: %s", implementation)
	}
	return r.provider, nil
}

// Implementations lists every registered channel type.
func Implementations() []string {
	names := make([]string, 0, len(registry))
	for name := range registry {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// SecretKeys lists the write-only config keys of an implementation.
func SecretKeys(implementation string) []string { return registry[implementation].secrets }

func decodeConfig(n *Notification, into any) error {
	if err := json.Unmarshal(n.Config, into); err != nil {
		return fmt.Errorf("invalid %s config: %w", n.Implementation, err)
	}
	return nil
}

// sendJSON marshals body and sends it with method to target. See send.
func sendJSON(ctx context.Context, method, target string, body any, header http.Header) error {
	b, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encode body: %w", err)
	}
	if header == nil {
		header = http.Header{}
	}
	header.Set("Content-Type", "application/json")
	return send(ctx, method, target, bytes.NewReader(b), header)
}

// send treats every non-2xx response as a failure. Errors never contain the
// target URL: channel URLs often carry tokens, and errors reach logs and the UI.
func send(ctx context.Context, method, target string, body io.Reader, header http.Header) error {
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return withoutURL(err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return withoutURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		if len(bytes.TrimSpace(snippet)) > 0 {
			return fmt.Errorf("%s returned %s: %s", req.URL.Host, resp.Status, bytes.TrimSpace(snippet))
		}
		return fmt.Errorf("%s returned %s", req.URL.Host, resp.Status)
	}
	return nil
}

// withoutURL strips the request URL from a transport error: channel URLs can
// carry API keys, and these errors are logged and returned to the UI.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return fmt.Errorf("%s: %w", urlErr.Op, urlErr.Err)
	}
	return err
}

// checkChannelURL requires an absolute http(s) URL and returns it without a
// trailing slash. Errors never echo the value: channel URLs can carry tokens.
func checkChannelURL(implementation, key, raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", fmt.Errorf("%s %s is required", implementation, key)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("%s %s must be an http:// or https:// URL", implementation, key)
	}
	return raw, nil
}

// scrubSecrets masks secrets in a delivery error: send includes the response
// body, and a misbehaving server may echo credentials back.
func scrubSecrets(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "[redacted]")
		}
	}
	if msg == err.Error() {
		return err
	}
	return errors.New(msg)
}

// clip truncates s to limit runes, ending with an ellipsis when it cut.
// Chat services reject an oversized message whole.
func clip(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit-1]) + "…"
}
