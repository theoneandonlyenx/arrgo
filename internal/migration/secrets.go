package migration

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"unicode"

	"github.com/theoneandonlyenx/arrgo/internal/notifications"
)

// ErrSecretLeaked is returned by AssertNoSecrets when a forbidden secret value
// appears in a serialized payload.
var ErrSecretLeaked = errors.New("serialized payload contains a forbidden secret")

// canonicalSecretNames maps normalized (alphanumeric lowercase) field names to
// canonical camelCase secret identifiers surfaced in needsSecrets.
var canonicalSecretNames = map[string]string{
	"apikey":            "apiKey",
	"apikeys":           "apiKey",
	"password":          "password",
	"passwd":            "password",
	"passwordpbkdf2":    "password",
	"authpassword":      "authPassword",
	"proxypassword":     "password",
	"smtppassword":      "password",
	"passkey":           "passkey",
	"cookie":            "cookie",
	"cookies":           "cookie",
	"webhook":           "webhookUrl",
	"webhookurl":        "webhookUrl",
	"discordwebhook":    "webhookUrl",
	"slackwebhook":      "webhookUrl",
	"bottoken":          "botToken",
	"apptoken":          "appToken",
	"apitoken":          "apiToken",
	"userkey":           "userKey",
	"token":             "token",
	"urls":              "urls",
	"accesstoken":       "accessToken",
	"refreshtoken":      "refreshToken",
	"authtoken":         "token",
	"bearertoken":       "token",
	"plextoken":         "token",
	"oauthtoken":        "accessToken",
	"traktaccesstoken":  "accessToken",
	"traktrefreshtoken": "refreshToken",
	"clientsecret":      "clientSecret",
	"appsecret":         "clientSecret",
	"sharedsecret":      "secret",
	"signingsecret":     "secret",
	"privatekey":        "secret",
	"secret":            "secret",
}

var secretKeySuffixes = []struct {
	suffix    string
	canonical string
}{
	{"authpassword", "authPassword"},
	{"password", "password"},
	{"apikey", "apiKey"},
	{"webhookurl", "webhookUrl"},
	{"bottoken", "botToken"},
	{"apptoken", "appToken"},
	{"apitoken", "apiToken"},
	{"accesstoken", "accessToken"},
	{"refreshtoken", "refreshToken"},
	{"clientsecret", "clientSecret"},
	{"userkey", "userKey"},
	{"passkey", "passkey"},
	{"cookie", "cookie"},
	{"token", "token"},
	{"secret", "secret"},
}

// normalizeKey strips all non-alphanumeric characters and lowercases s so
// apiKey, api_key, API-Key, and Api Key all resolve identically.
func normalizeKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// IsSecretField reports whether name denotes a credential/secret field
// (case- and punctuation-insensitive).
func IsSecretField(name string) bool {
	_, ok := canonicalSecretField(name)
	return ok
}

func canonicalSecretField(name string) (string, bool) {
	norm := normalizeKey(name)
	if norm == "" {
		return "", false
	}
	if canonical, ok := canonicalSecretNames[norm]; ok {
		return canonical, true
	}
	for _, rule := range secretKeySuffixes {
		if strings.HasSuffix(norm, rule.suffix) {
			return rule.canonical, true
		}
	}
	return "", false
}

// HasNonEmptyValue reports whether v holds a populated credential/config value.
func HasNonEmptyValue(v any) bool {
	if v == nil {
		return false
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x) != ""
	case []byte:
		return len(bytes.TrimSpace(x)) > 0
	case []string:
		for _, s := range x {
			if strings.TrimSpace(s) != "" {
				return true
			}
		}
		return false
	case []any:
		for _, elem := range x {
			if HasNonEmptyValue(elem) {
				return true
			}
		}
		return false
	case map[string]any:
		return len(x) > 0
	default:
		rv := reflect.ValueOf(v)
		switch rv.Kind() {
		case reflect.Slice, reflect.Array, reflect.Map:
			return rv.Len() > 0
		case reflect.String:
			return strings.TrimSpace(rv.String()) != ""
		}
		return true
	}
}

// ExtractNonSecretFields filters raw through an explicit non-secret allowlist.
// Any secret field is never copied (even if accidentally listed in allowedKeys);
// populated secret fields are recorded in the returned sorted needsSecrets slice.
// URL string values on allowed keys have any embedded userinfo or secret query
// parameters stripped.
func ExtractNonSecretFields(raw map[string]any, allowedKeys []string) (map[string]any, []string) {
	return ExtractNonSecretFieldsWithSecrets(raw, allowedKeys, nil)
}

// ExtractNonSecretFieldsWithSecrets behaves like ExtractNonSecretFields while
// also treating extraSecretKeys as secrets for implementation-specific fields.
func ExtractNonSecretFieldsWithSecrets(raw map[string]any, allowedKeys []string, extraSecretKeys []string) (map[string]any, []string) {
	sanitized := make(map[string]any)
	secretSet := make(map[string]struct{})

	extraSecrets := make(map[string]string, len(extraSecretKeys))
	for _, k := range extraSecretKeys {
		if norm := normalizeKey(k); norm != "" {
			extraSecrets[norm] = k
		}
	}

	allowed := make(map[string]string, len(allowedKeys))
	for _, k := range allowedKeys {
		norm := normalizeKey(k)
		if norm == "" {
			continue
		}
		if IsSecretField(k) {
			continue
		}
		if _, isExtra := extraSecrets[norm]; isExtra {
			continue
		}
		allowed[norm] = k
	}

	for k, v := range raw {
		norm := normalizeKey(k)
		if canonical, isSecret := canonicalSecretField(k); isSecret {
			if HasNonEmptyValue(v) {
				secretSet[canonical] = struct{}{}
			}
			continue
		}
		if canonical, isExtra := extraSecrets[norm]; isExtra {
			if HasNonEmptyValue(v) {
				secretSet[canonical] = struct{}{}
			}
			continue
		}
		targetKey, ok := allowed[norm]
		if !ok {
			continue
		}
		if s, isStr := v.(string); isStr {
			if cleaned, stripped := StripURLCredentials(s); stripped {
				v = cleaned
				secretSet["password"] = struct{}{}
			}
		}
		sanitized[targetKey] = v
	}

	needsSecrets := make([]string, 0, len(secretSet))
	for s := range secretSet {
		needsSecrets = append(needsSecrets, s)
	}
	sort.Strings(needsSecrets)
	return sanitized, needsSecrets
}

// StripURLCredentials removes embedded userinfo (user:pass@) and secret query
// parameters (apikey, token, password, etc.) from an http/https URL string.
// Non-URL strings are returned unchanged with hadSecret=false.
func StripURLCredentials(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return raw, false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return raw, false
	}
	hadSecret := false
	if u.User != nil {
		if _, hasPass := u.User.Password(); hasPass || u.User.Username() != "" {
			hadSecret = true
		}
		u.User = nil
	}
	if u.RawQuery != "" {
		q := u.Query()
		changed := false
		for key, vals := range q {
			if IsSecretField(key) {
				for _, val := range vals {
					if strings.TrimSpace(val) != "" {
						hadSecret = true
					}
				}
				q.Del(key)
				changed = true
			}
		}
		if changed {
			u.RawQuery = q.Encode()
		}
	}
	if !hadSecret {
		return raw, false
	}
	return u.String(), true
}

// notificationNonSecretAllowlist enumerates the exact non-secret config keys
// accepted by each registered ArrGo notification implementation.
var notificationNonSecretAllowlist = map[string][]string{
	"Discord":    {"username", "avatarUrl"},
	"Telegram":   {"chatId", "topicId", "sendSilently"},
	"Ntfy":       {"serverUrl", "topic", "priority"},
	"Pushover":   {"devices", "priority", "sound"},
	"Gotify":     {"serverUrl", "priority"},
	"Apprise":    {"serverUrl", "configKey", "tags"},
	"Webhook":    {"url", "method", "username"},
	"ArrWebhook": {"url", "method", "username"},
	"Jellyfin":   {"host", "updateLibrary", "serverType"},
	"Plex":       {"serverUrl", "updateLibrary"},
}

// NotificationAllowedFields returns the explicit non-secret allowlist for an
// ArrGo notification implementation.
func NotificationAllowedFields(implementation string) []string {
	fields := notificationNonSecretAllowlist[implementation]
	return append([]string(nil), fields...)
}

// SanitizeNotificationConfig extracts only allowlisted non-secret config fields
// for implementation and reports any redacted secret keys in needsSecrets.
func SanitizeNotificationConfig(implementation string, raw map[string]any) (map[string]any, []string) {
	allowed := NotificationAllowedFields(implementation)
	extraSecrets := notifications.SecretKeys(implementation)
	return ExtractNonSecretFieldsWithSecrets(raw, allowed, extraSecrets)
}

// ContainsAnySecret reports whether any non-empty forbidden secret appears in
// data (checked verbatim, JSON-escaped, and URL-query-escaped).
func ContainsAnySecret(data []byte, forbiddenSecrets ...string) bool {
	return findLeakedSecretIndex(data, forbiddenSecrets) >= 0
}

// AssertNoSecrets serializes v to JSON (or inspects []byte/string directly) and
// fails with ErrSecretLeaked if any forbidden secret value appears anywhere in
// the serialized representation. The error never echoes the secret value.
func AssertNoSecrets(v any, forbiddenSecrets ...string) error {
	var data []byte
	switch x := v.(type) {
	case []byte:
		data = x
	case string:
		data = []byte(x)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("marshaling payload for secret audit: %w", err)
		}
		data = b
	}
	if idx := findLeakedSecretIndex(data, forbiddenSecrets); idx >= 0 {
		return fmt.Errorf("%w (forbidden secret #%d detected)", ErrSecretLeaked, idx+1)
	}
	return nil
}

func findLeakedSecretIndex(data []byte, forbiddenSecrets []string) int {
	for i, secret := range forbiddenSecrets {
		if secret == "" {
			continue
		}
		if bytes.Contains(data, []byte(secret)) {
			return i
		}
		if escaped, err := json.Marshal(secret); err == nil && len(escaped) >= 2 {
			inner := escaped[1 : len(escaped)-1]
			if len(inner) > 0 && bytes.Contains(data, inner) {
				return i
			}
		}
		if qEsc := url.QueryEscape(secret); qEsc != "" && qEsc != secret && bytes.Contains(data, []byte(qEsc)) {
			return i
		}
	}
	return -1
}
