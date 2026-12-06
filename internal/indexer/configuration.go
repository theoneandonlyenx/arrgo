package indexer

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
)

type Health string

const (
	HealthUnknown  Health = "unknown"
	HealthHealthy  Health = "healthy"
	HealthDegraded Health = "degraded"
)

// HealthReason is the safe, finite explanation persisted for indexer health.
type HealthReason string

const (
	HealthReasonTimeout              HealthReason = "timeout"
	HealthReasonUnauthorized         HealthReason = "unauthorized"
	HealthReasonRateLimited          HealthReason = "rate_limited"
	HealthReasonUnavailable          HealthReason = "unavailable"
	HealthReasonMalformed            HealthReason = "malformed"
	HealthReasonCancelled            HealthReason = "cancelled"
	HealthReasonInvalidConfiguration HealthReason = "invalid_configuration"
)

// Configuration is the internal, secret-bearing managed indexer record.
type Configuration struct {
	ID            int64
	Revision      int64
	Kind          string
	Name          string
	BaseURL       string
	APIKey        string
	Cookie        string
	Enabled       bool
	Categories    []string
	RateLimit     time.Duration
	Timeout       time.Duration
	Health        Health
	Reason        HealthReason
	LastSuccessAt time.Time
	LastFailureAt time.Time
	UpdatedAt     time.Time
	// Source is "" for indexers made in ArrGo and SourceProwlarr for synced ones.
	Source string
	// ArrApp is the *arr API ("radarr"/"sonarr") a synced indexer came through.
	ArrApp string
	// ArrResource is the secret-free resource state echoed back to that API.
	ArrResource json.RawMessage
}

// SourceProwlarr marks indexers Prowlarr owns; ArrGo's admin API cannot change them.
const SourceProwlarr = "prowlarr"

// KindNewznab is stored for Prowlarr sync but never searched until Usenet exists.
const KindNewznab = "newznab"

// ConfigurationView is the safe projection for all callers outside indexer.
type ConfigurationView struct {
	ID          int64           `json:"id"`
	Kind        string          `json:"kind"`
	Name        string          `json:"name"`
	BaseURL     string          `json:"baseUrl"`
	Enabled     bool            `json:"enabled"`
	Categories  []string        `json:"categories"`
	RateLimitMS int64           `json:"rateLimitMs"`
	TimeoutMS   int64           `json:"timeoutMs"`
	HasAPIKey   bool            `json:"hasApiKey"`
	HasCookie   bool            `json:"hasCookie"`
	Health      Health          `json:"health"`
	Reason      HealthReason    `json:"reason"`
	Source      string          `json:"source"`
	ArrApp      string          `json:"arrApp,omitempty"`
	ArrResource json.RawMessage `json:"-"`
}

// ProjectConfiguration removes credentials while preserving their presence.
func ProjectConfiguration(c Configuration) ConfigurationView {
	categories := append([]string{}, c.Categories...)
	return ConfigurationView{
		ID:          c.ID,
		Kind:        c.Kind,
		Name:        c.Name,
		BaseURL:     projectBaseURL(c.BaseURL),
		Enabled:     c.Enabled,
		Categories:  categories,
		RateLimitMS: c.RateLimit.Milliseconds(),
		TimeoutMS:   c.Timeout.Milliseconds(),
		HasAPIKey:   c.APIKey != "",
		HasCookie:   c.Cookie != "",
		Health:      c.Health,
		Reason:      projectHealthReason(c.Reason),
		Source:      c.Source,
		ArrApp:      c.ArrApp,
		ArrResource: append(json.RawMessage(nil), c.ArrResource...),
	}
}

// ConfigurationsFromYAML turns config.yaml indexer settings into one-time
// bootstrap records; runtime code uses the managed records afterwards.
func ConfigurationsFromYAML(settings config.IndexersConfig) []Configuration {
	configurations := make([]Configuration, 0, 3)
	for _, candidate := range []struct {
		kind, name string
		settings   config.IndexerConfig
	}{
		{"bitsearch", "BitSearch", settings.BitSearch},
		{"torrentdownload", "TorrentDownload", settings.TorrentDownload},
		{"eztv", "EZTV", settings.EZTV},
	} {
		baseURL := strings.TrimSpace(candidate.settings.BaseURL)
		if baseURL == "" {
			if def, ok := DefaultFor(candidate.kind); ok {
				baseURL = def.BaseURL
			}
		}
		if baseURL == "" {
			continue
		}
		configurations = append(configurations, configurationFromYAML(candidate.kind, candidate.name, candidate.settings, baseURL))
	}
	return configurations
}

func configurationFromYAML(kind, name string, settings config.IndexerConfig, baseURL string) Configuration {
	rateLimit := time.Duration(settings.RateLimitMS) * time.Millisecond
	if rateLimit == 0 {
		rateLimit = time.Second
	}
	timeout := time.Duration(settings.TimeoutMS) * time.Millisecond
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	return Configuration{
		Kind:       kind,
		Name:       name,
		BaseURL:    baseURL,
		APIKey:     settings.APIKey,
		Cookie:     settings.Cookie,
		Enabled:    settings.Enabled,
		Categories: append([]string(nil), settings.Categories...),
		RateLimit:  rateLimit,
		Timeout:    timeout,
	}
}
