package config

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Server            ServerConfig            `yaml:"server"`
	Database          DatabaseConfig          `yaml:"database"`
	TMDB              TMDBConfig              `yaml:"tmdb"`
	OpenSubtitles     OpenSubtitlesConfig     `yaml:"opensubtitles"`
	QBittorrent       QBittorrentConfig       `yaml:"qbittorrent"`
	Media             MediaConfig             `yaml:"media"`
	Indexers          IndexersConfig          `yaml:"indexers"`
	Auth              AuthConfig              `yaml:"auth"`
	AttemptHealth     AttemptHealthConfig     `yaml:"attempt_health"`
	RetryPolicy       RetryPolicyConfig       `yaml:"retry_policy"`
	Verification      VerificationConfig      `yaml:"verification"`
	Import            ImportConfig            `yaml:"import"`
	SourceReliability SourceReliabilityConfig `yaml:"source_reliability"`
	Library           LibraryConfig           `yaml:"library"`
	Seerr             SeerrConfig             `yaml:"seerr"`
	Shows             ShowsConfig             `yaml:"shows"`
}

// ShowsConfig controls the automatic show-desired-state loop: how often the
// metadata refresh cycle runs, how long after a scheduled air date a wanted
// episode may be searched, and how many episodes of one show download at once.
type ShowsConfig struct {
	RefreshIntervalSeconds int64 `yaml:"refresh_interval_seconds"`
	ReleaseDelaySeconds    int64 `yaml:"release_delay_seconds"`
	MaxActiveDownloads     int   `yaml:"max_active_downloads"`
}

// ActiveDownloadLimit is the number of episodes of one show that may download
// at the same time; 0 means the default of 3.
func (c ShowsConfig) ActiveDownloadLimit() (int, error) {
	if c.MaxActiveDownloads < 0 {
		return 0, fmt.Errorf("shows max_active_downloads must be positive")
	}
	if c.MaxActiveDownloads == 0 {
		return 3, nil
	}
	return c.MaxActiveDownloads, nil
}

func (c ShowsConfig) RefreshInterval() (time.Duration, error) {
	if c.RefreshIntervalSeconds == 0 {
		return 6 * time.Hour, nil
	}
	if c.RefreshIntervalSeconds < 0 {
		return 0, fmt.Errorf("shows refresh_interval_seconds must be positive")
	}
	return time.Duration(c.RefreshIntervalSeconds) * time.Second, nil
}

func (c ShowsConfig) ReleaseDelay() (time.Duration, error) {
	if c.ReleaseDelaySeconds < 0 {
		return 0, fmt.Errorf("shows release_delay_seconds must be non-negative")
	}
	return time.Duration(c.ReleaseDelaySeconds) * time.Second, nil
}

// SeerrConfig enables read-only request correlation.
type SeerrConfig struct {
	URL                      string `yaml:"url"`
	APIKey                   string `yaml:"api_key"`
	ServerKey                string `yaml:"server_key"`
	ReconcileIntervalSeconds int64  `yaml:"reconcile_interval_seconds"`
}

func (c SeerrConfig) ReconcileInterval() (time.Duration, error) {
	if c.ReconcileIntervalSeconds == 0 {
		return 15 * time.Minute, nil
	}
	if c.ReconcileIntervalSeconds < 0 {
		return 0, fmt.Errorf("seerr reconcile_interval_seconds must be positive")
	}
	return time.Duration(c.ReconcileIntervalSeconds) * time.Second, nil
}

// LibraryConfig bounds scans to the configured movie root. A disabled probe
// never treats unreadable media as valid; it simply leaves the observation for review.
type LibraryConfig struct {
	ScanIntervalSeconds int64 `yaml:"scan_interval_seconds"`
	ProbeEnabled        bool  `yaml:"probe_enabled"`
}

func (c LibraryConfig) ScanInterval() (time.Duration, error) {
	seconds := c.ScanIntervalSeconds
	if seconds == 0 {
		seconds = 3600
	}
	if seconds <= 0 {
		return 0, fmt.Errorf("library scan_interval_seconds must be positive")
	}
	return time.Duration(seconds) * time.Second, nil
}

// SourceReliabilityConfig bounds locally learned scoring evidence. Zero values
// deliberately preserve a sparse, neutral default.
type SourceReliabilityConfig struct {
	Version        int     `yaml:"version"`
	MinimumSamples float64 `yaml:"minimum_samples"`
	HalfLifeHours  int64   `yaml:"half_life_hours"`
	MaxAdjustment  float64 `yaml:"max_adjustment"`
}

func (c SourceReliabilityConfig) ReliabilitySettings() (version int, minimum float64, halfLife time.Duration, maximum float64, err error) {
	version, minimum, maximum = c.Version, c.MinimumSamples, c.MaxAdjustment
	if version == 0 {
		version = 1
	}
	if minimum == 0 {
		minimum = 3
	}
	if c.HalfLifeHours == 0 {
		c.HalfLifeHours = 24 * 30
	}
	if maximum == 0 {
		maximum = 10
	}
	if version < 1 || minimum < 1 || c.HalfLifeHours <= 0 || maximum < 0 || maximum > 100 {
		err = fmt.Errorf("invalid source_reliability configuration")
		return
	}
	halfLife = time.Duration(c.HalfLifeHours) * time.Hour
	return
}

type ImportConfig struct {
	Version int    `yaml:"version"`
	Mode    string `yaml:"mode"`
}

func (c ImportConfig) ImportSettings() (version int, mode string, err error) {
	version, mode = c.Version, c.Mode
	if version == 0 {
		version = 1
	}
	if mode == "" {
		mode = "auto"
	}
	if version < 1 || (mode != "auto" && mode != "hardlink" && mode != "copy" && mode != "move") {
		return 0, "", fmt.Errorf("invalid import configuration")
	}
	return version, mode, nil
}

type VerificationConfig struct {
	Version           int      `yaml:"version"`
	MinimumBytes      int64    `yaml:"minimum_bytes"`
	AllowedExtensions []string `yaml:"allowed_extensions"`
	StabilitySeconds  int64    `yaml:"stability_seconds"`
	ProbeEnabled      bool     `yaml:"probe_enabled"`
}

// VerificationSettings returns validated settings without coupling config to
// the fulfillment package.
func (c VerificationConfig) VerificationSettings() (version int, minimum int64, extensions []string, stability time.Duration, probe bool, err error) {
	version = c.Version
	if version == 0 {
		version = 1
	}
	if version < 1 || c.MinimumBytes < 0 || c.StabilitySeconds < 0 {
		err = fmt.Errorf("invalid verification configuration")
		return
	}
	minimum = c.MinimumBytes
	if minimum == 0 {
		minimum = 10 * 1024 * 1024
	}
	extensions = c.AllowedExtensions
	if len(extensions) == 0 {
		extensions = []string{".mkv", ".mp4", ".avi", ".m4v", ".webm"}
	}
	stability = time.Duration(c.StabilitySeconds) * time.Second
	if stability == 0 {
		stability = time.Minute
	}
	probe = c.ProbeEnabled
	return
}

// RetryPolicyConfig keeps controller delays readable in YAML. Zero values use
// safe defaults; a policy version change is persisted with new decisions.
type RetryPolicyConfig struct {
	Version               int   `yaml:"version"`
	ImmediateSearches     int   `yaml:"immediate_searches"`
	MaxSearches           int   `yaml:"max_searches"`
	InitialBackoffSeconds int64 `yaml:"initial_backoff_seconds"`
	MaxBackoffSeconds     int64 `yaml:"max_backoff_seconds"`
}

func (c RetryPolicyConfig) RetryDurations() (version, immediate, maximum int, initial, cap time.Duration, err error) {
	version, immediate, maximum = c.Version, c.ImmediateSearches, c.MaxSearches
	if version == 0 {
		version = 1
	}
	if immediate == 0 {
		immediate = 2
	}
	if maximum == 0 {
		maximum = 6
	}
	if c.InitialBackoffSeconds == 0 {
		c.InitialBackoffSeconds = 300
	}
	if c.MaxBackoffSeconds == 0 {
		c.MaxBackoffSeconds = 86400
	}
	if version < 1 || immediate < 0 || maximum < 1 || immediate > maximum || c.InitialBackoffSeconds <= 0 || c.MaxBackoffSeconds < c.InitialBackoffSeconds {
		err = fmt.Errorf("invalid retry_policy configuration")
		return
	}
	initial, cap = time.Duration(c.InitialBackoffSeconds)*time.Second, time.Duration(c.MaxBackoffSeconds)*time.Second
	return
}

// AttemptHealthConfig uses seconds so YAML remains readable and validation is
// independent of Go's duration unmarshalling rules. Zero values select policy
// defaults; configured values must be positive.
type AttemptHealthConfig struct {
	Version                    int   `yaml:"version"`
	MetadataGraceSeconds       int64 `yaml:"metadata_grace_seconds"`
	PeerGraceSeconds           int64 `yaml:"peer_grace_seconds"`
	ThroughputWindowSeconds    int64 `yaml:"throughput_window_seconds"`
	NoProgressSeconds          int64 `yaml:"no_progress_seconds"`
	ProgressMinBytes           int64 `yaml:"progress_min_bytes"`
	TargetETASeconds           int64 `yaml:"target_eta_seconds"`
	NormalETASeconds           int64 `yaml:"normal_eta_seconds"`
	NormalETASustainSeconds    int64 `yaml:"normal_eta_sustain_seconds"`
	HardETASeconds             int64 `yaml:"hard_eta_seconds"`
	HardETASustainSeconds      int64 `yaml:"hard_eta_sustain_seconds"`
	AvailabilitySustainSeconds int64 `yaml:"availability_sustain_seconds"`
	NextEvaluationSeconds      int64 `yaml:"next_evaluation_seconds"`
	SwitchMarginPoints         int64 `yaml:"switch_margin_points"`
	SwitchDwellSeconds         int64 `yaml:"switch_dwell_seconds"`
	SwitchCooldownSeconds      int64 `yaml:"switch_cooldown_seconds"`
	MaxSwitchAttempts          int   `yaml:"max_switch_attempts"`
	SwitchWindowSeconds        int64 `yaml:"switch_window_seconds"`
	TrialObservationSeconds    int64 `yaml:"trial_observation_seconds"`
}

type HealthDurationsResult struct {
	Version                int
	MetadataGrace          time.Duration
	PeerDiscoveryGrace     time.Duration
	ThroughputWindow       time.Duration
	NoProgressWindow       time.Duration
	ProgressMinBytes       int64
	TargetETA              time.Duration
	NormalETACap           time.Duration
	NormalETASustain       time.Duration
	HardETACap             time.Duration
	HardETASustain         time.Duration
	AvailabilitySustain    time.Duration
	NextEvaluationInterval time.Duration
	SwitchMargin           float64
	SwitchDwell            time.Duration
	SwitchCooldown         time.Duration
	MaxSwitchAttempts      int
	SwitchWindow           time.Duration
	TrialObservation       time.Duration
}

// HealthDurations validates settings and returns values suitable for the
// fulfillment policy without making config depend on fulfillment internals.
func (c AttemptHealthConfig) HealthDurations() (HealthDurationsResult, error) {
	err := error(nil)
	defaults := []int64{600, 600, 600, 1200, 2700, 900, 600, 900, 60, 900, 1800, 7200, 1200}
	values := []int64{c.MetadataGraceSeconds, c.PeerGraceSeconds, c.ThroughputWindowSeconds, c.NoProgressSeconds,
		c.TargetETASeconds, c.NormalETASustainSeconds, c.HardETASustainSeconds, c.AvailabilitySustainSeconds,
		c.NextEvaluationSeconds, c.SwitchDwellSeconds, c.SwitchCooldownSeconds, c.SwitchWindowSeconds, c.TrialObservationSeconds}
	for i := range values {
		if values[i] == 0 {
			values[i] = defaults[i]
		}
		if values[i] <= 0 {
			err = fmt.Errorf("attempt_health duration values must be positive")
			return HealthDurationsResult{}, err
		}
	}
	if c.ProgressMinBytes < 0 {
		err = fmt.Errorf("attempt_health progress_min_bytes must not be negative")
		return HealthDurationsResult{}, err
	}
	if c.SwitchMarginPoints < 0 {
		err = fmt.Errorf("attempt_health switch_margin_points must not be negative")
		return HealthDurationsResult{}, err
	}
	if c.MaxSwitchAttempts < 0 {
		err = fmt.Errorf("attempt_health max_switch_attempts must not be negative")
		return HealthDurationsResult{}, err
	}
	if c.HardETASeconds < 0 || (c.HardETASeconds != 0 && c.HardETASeconds < c.NormalETASeconds && c.NormalETASeconds != 0) {
		err = fmt.Errorf("attempt_health hard_eta_seconds must not be less than normal_eta_seconds")
		return HealthDurationsResult{}, err
	}
	if c.NormalETASeconds != 0 && c.NormalETASeconds < c.TargetETASeconds {
		err = fmt.Errorf("attempt_health normal_eta_seconds must not be less than target_eta_seconds")
		return HealthDurationsResult{}, err
	}
	progressMinBytes := c.ProgressMinBytes
	if progressMinBytes == 0 {
		progressMinBytes = 1
	}
	targetETA := time.Duration(c.TargetETASeconds) * time.Second
	normalETA := time.Duration(c.NormalETASeconds) * time.Second
	hardETA := time.Duration(c.HardETASeconds) * time.Second
	if c.TargetETASeconds == 0 {
		targetETA = 45 * time.Minute
	}
	if c.NormalETASeconds == 0 {
		normalETA = 2 * time.Hour
	}
	if c.HardETASeconds == 0 {
		hardETA = 6 * time.Hour
	}
	version := c.Version
	if version == 0 {
		version = 2
	}
	if version < 1 {
		err = fmt.Errorf("attempt_health version must be positive")
		return HealthDurationsResult{}, err
	}
	switchMargin := float64(c.SwitchMarginPoints)
	if switchMargin == 0 {
		switchMargin = 15
	}
	maxSwitches := c.MaxSwitchAttempts
	if maxSwitches == 0 {
		maxSwitches = 3
	}
	return HealthDurationsResult{
		Version:                version,
		MetadataGrace:          time.Duration(values[0]) * time.Second,
		PeerDiscoveryGrace:     time.Duration(values[1]) * time.Second,
		ThroughputWindow:       time.Duration(values[2]) * time.Second,
		NoProgressWindow:       time.Duration(values[3]) * time.Second,
		ProgressMinBytes:       progressMinBytes,
		TargetETA:              targetETA,
		NormalETACap:           normalETA,
		NormalETASustain:       time.Duration(values[5]) * time.Second,
		HardETACap:             hardETA,
		HardETASustain:         time.Duration(values[6]) * time.Second,
		AvailabilitySustain:    time.Duration(values[7]) * time.Second,
		NextEvaluationInterval: time.Duration(values[8]) * time.Second,
		SwitchMargin:           switchMargin,
		SwitchDwell:            time.Duration(values[9]) * time.Second,
		SwitchCooldown:         time.Duration(values[10]) * time.Second,
		MaxSwitchAttempts:      maxSwitches,
		SwitchWindow:           time.Duration(values[11]) * time.Second,
		TrialObservation:       time.Duration(values[12]) * time.Second,
	}, nil
}

type ServerConfig struct {
	Port int    `yaml:"port"`
	Host string `yaml:"host"`
}

type DatabaseConfig struct {
	Path string `yaml:"path"`
}

type TMDBConfig struct {
	APIKey string `yaml:"api_key"`
}

type OpenSubtitlesConfig struct {
	APIKey   string `yaml:"api_key"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
}

type QBittorrentConfig struct {
	URL    string `yaml:"url"`
	APIKey string `yaml:"api_key"`
}

type MediaConfig struct {
	MoviesPath string `yaml:"movies_path"`
	ShowsPath  string `yaml:"shows_path"`
}

type IndexersConfig struct {
	BitSearch       IndexerConfig `yaml:"bitsearch"`
	TorrentDownload IndexerConfig `yaml:"torrentdownload"`
	EZTV            IndexerConfig `yaml:"eztv"`
}

type AuthConfig struct {
	DefaultAdminUser     string `yaml:"default_admin_user"`
	DefaultAdminPassword string `yaml:"default_admin_password"`
}

type IndexerConfig struct {
	Enabled     bool     `yaml:"enabled"`
	BaseURL     string   `yaml:"base_url"`
	APIKey      string   `yaml:"api_key"`
	Cookie      string   `yaml:"cookie"`
	Categories  []string `yaml:"categories"`
	RateLimitMS int      `yaml:"rate_limit_ms"`
	TimeoutMS   int      `yaml:"timeout_ms"`
}

// envVarPrefix prefixes environment-variable config overrides. The convention
// is ARRGO__SECTION__FIELD, mapping to the YAML path in uppercase with double
// underscores as separators (e.g. ARRGO__TMDB__API_KEY -> tmdb.api_key).
// Environment values take precedence over the config file.
const envVarPrefix = "ARRGO__"

// envSetters is the explicit whitelist of supported override variables. It is
// deliberately a curated mapping (no reflection) so the deployment surface is
// auditable and testable. Only fields a deployment needs are exposed: secrets,
// paths, ports, and per-indexer keys/cookies/base URLs.
var envSetters = map[string]func(*Config, string) error{
	"ARRGO__SERVER__PORT": func(c *Config, v string) error {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("ARRGO__SERVER__PORT: invalid port %q (must be 1-65535)", v)
		}
		c.Server.Port = n
		return nil
	},
	"ARRGO__SERVER__HOST": func(c *Config, v string) error { c.Server.Host = v; return nil },
	"ARRGO__DATABASE__PATH": func(c *Config, v string) error {
		c.Database.Path = v
		return nil
	},
	"ARRGO__TMDB__API_KEY": func(c *Config, v string) error { c.TMDB.APIKey = v; return nil },
	"ARRGO__QBITTORRENT__URL": func(c *Config, v string) error {
		c.QBittorrent.URL = v
		return nil
	},
	"ARRGO__QBITTORRENT__API_KEY": func(c *Config, v string) error {
		c.QBittorrent.APIKey = v
		return nil
	},
	"ARRGO__MEDIA__MOVIES_PATH": func(c *Config, v string) error {
		c.Media.MoviesPath = v
		return nil
	},
	"ARRGO__MEDIA__SHOWS_PATH": func(c *Config, v string) error {
		c.Media.ShowsPath = v
		return nil
	},
	"ARRGO__SHOWS__REFRESH_INTERVAL_SECONDS": func(c *Config, v string) error {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return fmt.Errorf("ARRGO__SHOWS__REFRESH_INTERVAL_SECONDS: invalid value %q", v)
		}
		c.Shows.RefreshIntervalSeconds = n
		return nil
	},
	"ARRGO__SHOWS__RELEASE_DELAY_SECONDS": func(c *Config, v string) error {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return fmt.Errorf("ARRGO__SHOWS__RELEASE_DELAY_SECONDS: invalid value %q", v)
		}
		c.Shows.ReleaseDelaySeconds = n
		return nil
	},
	"ARRGO__SHOWS__MAX_ACTIVE_DOWNLOADS": func(c *Config, v string) error {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("ARRGO__SHOWS__MAX_ACTIVE_DOWNLOADS: invalid value %q", v)
		}
		c.Shows.MaxActiveDownloads = n
		return nil
	},
	"ARRGO__AUTH__DEFAULT_ADMIN_USER": func(c *Config, v string) error {
		c.Auth.DefaultAdminUser = v
		return nil
	},
	"ARRGO__AUTH__DEFAULT_ADMIN_PASSWORD": func(c *Config, v string) error {
		c.Auth.DefaultAdminPassword = v
		return nil
	},
	"ARRGO__SEERR__URL": func(c *Config, v string) error { c.Seerr.URL = v; return nil },
	"ARRGO__SEERR__API_KEY": func(c *Config, v string) error {
		c.Seerr.APIKey = v
		return nil
	},
	"ARRGO__SEERR__SERVER_KEY": func(c *Config, v string) error {
		c.Seerr.ServerKey = v
		return nil
	},
	"ARRGO__OPENSUBTITLES__API_KEY": func(c *Config, v string) error {
		c.OpenSubtitles.APIKey = v
		return nil
	},
	"ARRGO__OPENSUBTITLES__USERNAME": func(c *Config, v string) error {
		c.OpenSubtitles.Username = v
		return nil
	},
	"ARRGO__OPENSUBTITLES__PASSWORD": func(c *Config, v string) error {
		c.OpenSubtitles.Password = v
		return nil
	},
	"ARRGO__INDEXERS__BITSEARCH__API_KEY": func(c *Config, v string) error {
		c.Indexers.BitSearch.APIKey = v
		return nil
	},
	"ARRGO__INDEXERS__BITSEARCH__BASE_URL": func(c *Config, v string) error {
		c.Indexers.BitSearch.BaseURL = v
		return nil
	},
	"ARRGO__INDEXERS__BITSEARCH__COOKIE": func(c *Config, v string) error {
		c.Indexers.BitSearch.Cookie = v
		return nil
	},
	"ARRGO__INDEXERS__TORRENTDOWNLOAD__API_KEY": func(c *Config, v string) error {
		c.Indexers.TorrentDownload.APIKey = v
		return nil
	},
	"ARRGO__INDEXERS__TORRENTDOWNLOAD__BASE_URL": func(c *Config, v string) error {
		c.Indexers.TorrentDownload.BaseURL = v
		return nil
	},
	"ARRGO__INDEXERS__TORRENTDOWNLOAD__COOKIE": func(c *Config, v string) error {
		c.Indexers.TorrentDownload.Cookie = v
		return nil
	},
}

// applyEnvOverrides applies every supported ARRGO__* variable on top of cfg.
// Empty values are treated as unset (they never overwrite a file value).
// Unknown ARRGO__* variables are ignored with a warning.
func applyEnvOverrides(cfg *Config) error {
	for _, kv := range os.Environ() {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || !strings.HasPrefix(name, envVarPrefix) {
			continue
		}
		setter, known := envSetters[name]
		if !known {
			log.Printf("config: ignoring unknown env override %s", name)
			continue
		}
		if value == "" {
			// An empty override keeps the file value.
			continue
		}
		if err := setter(cfg, value); err != nil {
			return err
		}
	}
	return nil
}

// DefaultDatabasePath is used when neither the file nor the environment names a database.
const DefaultDatabasePath = "arrgo.db"

var mediaMu sync.RWMutex

// MediaPaths returns the media folders; Settings can change them while ArrGo runs.
func (c *Config) MediaPaths() MediaConfig {
	mediaMu.RLock()
	defer mediaMu.RUnlock()
	return c.Media
}

func (c *Config) SetMediaPaths(media MediaConfig) {
	mediaMu.Lock()
	defer mediaMu.Unlock()
	c.Media = media
}

// Load reads the optional config file at path and applies ARRGO__* env
// overrides on top (env wins). Both are optional: a missing file and an empty
// environment give built-in defaults, and the web UI collects the rest.
func Load(path string) (*Config, error) {
	var cfg Config
	file, err := os.Open(path)
	switch {
	case err == nil:
		defer file.Close()
		if derr := yaml.NewDecoder(file).Decode(&cfg); derr != nil {
			return nil, fmt.Errorf("failed to decode config file: %w", derr)
		}
	case os.IsNotExist(err):
	default:
		return nil, fmt.Errorf("failed to open config file: %w", err)
	}
	if err := applyEnvOverrides(&cfg); err != nil {
		return nil, err
	}
	if cfg.Server.Port == 0 {
		cfg.Server.Port = 8090
	}
	if cfg.Database.Path == "" {
		cfg.Database.Path = DefaultDatabasePath
	}
	if _, err := cfg.AttemptHealth.HealthDurations(); err != nil {
		return nil, err
	}
	if _, _, _, _, _, err := cfg.RetryPolicy.RetryDurations(); err != nil {
		return nil, err
	}
	if _, _, _, _, _, err := cfg.Verification.VerificationSettings(); err != nil {
		return nil, err
	}
	if _, _, err := cfg.Import.ImportSettings(); err != nil {
		return nil, err
	}
	if _, _, _, _, err := cfg.SourceReliability.ReliabilitySettings(); err != nil {
		return nil, err
	}
	if _, err := cfg.Library.ScanInterval(); err != nil {
		return nil, err
	}
	if _, err := cfg.Shows.RefreshInterval(); err != nil {
		return nil, err
	}
	if _, err := cfg.Shows.ReleaseDelay(); err != nil {
		return nil, err
	}

	return &cfg, nil
}
