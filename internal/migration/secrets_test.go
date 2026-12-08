package migration

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestIsSecretField(t *testing.T) {
	secrets := []string{
		"apiKey", "api_key", "API-KEY", "ApiKey",
		"password", "Password", "PASSWORD_PBKDF2", "authPassword", "auth_password",
		"cookie", "Cookie", "cookies",
		"webhookUrl", "webhook_url", "WEBHOOK-URL",
		"botToken", "bot_token",
		"appToken", "app_token",
		"apiToken", "api_token",
		"userKey", "user_key",
		"token", "Token",
		"urls", "URLs",
		"accessToken", "access_token",
		"refreshToken", "refresh_token",
		"clientSecret", "client_secret",
		"custom_api_key", "proxy_password", "oauth_token", "webhook_secret",
	}
	for _, field := range secrets {
		if !IsSecretField(field) {
			t.Errorf("IsSecretField(%q) = false, want true", field)
		}
	}

	nonSecrets := []string{
		"host", "port", "baseUrl", "serverUrl", "url", "username", "avatarUrl",
		"topic", "chatId", "topicId", "priority", "categories", "tags",
		"updateLibrary", "method", "devices", "sound", "configKey",
	}
	for _, field := range nonSecrets {
		if IsSecretField(field) {
			t.Errorf("IsSecretField(%q) = true, want false", field)
		}
	}
}

func TestExtractNonSecretFieldsAllowlistAndRedaction(t *testing.T) {
	const (
		sentinelAPIKey   = "SUPER_SECRET_API_KEY_98765"
		sentinelPassword = "SUPER_SECRET_PASSWORD_XYZ"
		sentinelCookie   = "SUPER_SECRET_COOKIE_VALUE"
		sentinelWebhook  = "https://discord.com/api/webhooks/123/SUPER_SECRET_HOOK"
		sentinelUnknown  = "UNALLOWED_EXTRA_FIELD_VALUE"
	)

	raw := map[string]any{
		"BaseUrl":     "https://indexer.example.com",
		"API_KEY":     sentinelAPIKey,
		"password":    sentinelPassword,
		"cookie":      sentinelCookie,
		"webhook_url": sentinelWebhook,
		"categories":  []int{2000, 2040},
		"unknownProp": sentinelUnknown,
		"emptyToken":  "   ",
	}

	// Even if a caller accidentally passes "apiKey" in allowedKeys, it must still be stripped.
	sanitized, needsSecrets := ExtractNonSecretFields(raw, []string{"baseUrl", "categories", "apiKey"})

	if sanitized["baseUrl"] != "https://indexer.example.com" {
		t.Fatalf("baseUrl = %v, want https://indexer.example.com", sanitized["baseUrl"])
	}
	if _, ok := sanitized["unknownProp"]; ok {
		t.Fatalf("non-allowlisted key leaked into sanitized map: %v", sanitized)
	}
	if _, ok := sanitized["apiKey"]; ok {
		t.Fatalf("secret key apiKey leaked into sanitized map")
	}

	wantNeeds := []string{"apiKey", "cookie", "password", "webhookUrl"}
	if !slices.Equal(needsSecrets, wantNeeds) {
		t.Fatalf("needsSecrets = %v, want %v", needsSecrets, wantNeeds)
	}

	if err := AssertNoSecrets(sanitized, sentinelAPIKey, sentinelPassword, sentinelCookie, sentinelWebhook, sentinelUnknown); err != nil {
		t.Fatalf("AssertNoSecrets failed on sanitized output: %v", err)
	}
}

func TestSanitizeNotificationConfig(t *testing.T) {
	const (
		sentinelDiscord = "https://discord.com/api/webhooks/111/DISCORD_SENTINEL_XYZ"
		sentinelApprise = "discord://111/APPRISE_SENTINEL_XYZ"
		sentinelPass    = "WEBHOOK_BASIC_AUTH_SENTINEL"
	)

	t.Run("Discord", func(t *testing.T) {
		raw := map[string]any{
			"webhookUrl": sentinelDiscord,
			"username":   "ArrGoBot",
			"avatarUrl":  "https://example.com/avatar.png",
			"extra":      "dropped",
		}
		cfg, needs := SanitizeNotificationConfig("Discord", raw)
		if cfg["username"] != "ArrGoBot" || cfg["avatarUrl"] != "https://example.com/avatar.png" {
			t.Fatalf("unexpected sanitized Discord config: %v", cfg)
		}
		if len(cfg) != 2 {
			t.Fatalf("expected only 2 allowlisted keys, got %v", cfg)
		}
		if !slices.Equal(needs, []string{"webhookUrl"}) {
			t.Fatalf("needs = %v, want [webhookUrl]", needs)
		}
		if err := AssertNoSecrets(cfg, sentinelDiscord); err != nil {
			t.Fatalf("Discord secret leaked: %v", err)
		}
	})

	t.Run("Apprise", func(t *testing.T) {
		raw := map[string]any{
			"serverUrl": "https://apprise.local",
			"configKey": "arr",
			"urls":      sentinelApprise,
			"tags":      "media",
		}
		cfg, needs := SanitizeNotificationConfig("Apprise", raw)
		if cfg["serverUrl"] != "https://apprise.local" || cfg["configKey"] != "arr" || cfg["tags"] != "media" {
			t.Fatalf("unexpected sanitized Apprise config: %v", cfg)
		}
		if !slices.Equal(needs, []string{"urls"}) {
			t.Fatalf("needs = %v, want [urls]", needs)
		}
		if err := AssertNoSecrets(cfg, sentinelApprise); err != nil {
			t.Fatalf("Apprise secret leaked: %v", err)
		}
	})

	t.Run("Webhook strips embedded URL credentials", func(t *testing.T) {
		raw := map[string]any{
			"url":      "https://admin:" + sentinelPass + "@hooks.local/notify?apikey=" + sentinelPass + "&event=import",
			"method":   "POST",
			"username": "admin",
			"password": sentinelPass,
		}
		cfg, needs := SanitizeNotificationConfig("Webhook", raw)
		gotURL, _ := cfg["url"].(string)
		if gotURL != "https://hooks.local/notify?event=import" {
			t.Fatalf("url = %q, want credentials & apikey stripped", gotURL)
		}
		if !slices.Contains(needs, "password") {
			t.Fatalf("expected password in needsSecrets, got %v", needs)
		}
		if err := AssertNoSecrets(cfg, sentinelPass); err != nil {
			t.Fatalf("Webhook secret leaked: %v", err)
		}
	})
}

func TestAssertNoSecretsDetectsSentinelWithoutEchoing(t *testing.T) {
	const sentinel = "SUPER_SECRET_TOKEN_XYZ_12345"

	payload := SnapshotPayload{
		SourceApp: SourceRadarr,
		Warnings: []Warning{
			{Category: "indexer", Code: "bad", Message: "leaked " + sentinel},
		},
	}

	err := AssertNoSecrets(payload, sentinel)
	if !errors.Is(err, ErrSecretLeaked) {
		t.Fatalf("err = %v, want ErrSecretLeaked", err)
	}
	if strings.Contains(err.Error(), sentinel) {
		t.Fatalf("AssertNoSecrets error must never echo the secret value: %v", err)
	}
}
