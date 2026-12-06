package config

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	content := `
server:
  port: 9999
  host: "localhost"
database:
  path: "test.db"
tmdb:
  api_key: "test_key"
opensubtitles:
  api_key: "os_key"
  username: "u"
  password: "p"
qbittorrent:
  url: "http://q"
  api_key: "qbit-api-key"
media:
  movies_path: "/m"
  shows_path: "/s"
quality:
  preferred: ["1080p"]
indexers:
  bitsearch:
    enabled: true
    base_url: "https://bitsearch.example"
    api_key: "bitsearch-key"
    cookie: "session=bitsearch"
    categories: ["movies", "tv"]
    rate_limit_ms: 200
    timeout_ms: 15000
  torrentdownload:
    enabled: false
  eztv:
    enabled: true
`
	tmpfile, err := os.CreateTemp("", "config*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmpfile.Name())

	if _, err := tmpfile.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := tmpfile.Close(); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(tmpfile.Name())
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if cfg.Server.Port != 9999 {
		t.Errorf("Expected port 9999, got %d", cfg.Server.Port)
	}
	if cfg.Database.Path != "test.db" {
		t.Errorf("Expected path test.db, got %s", cfg.Database.Path)
	}
	if cfg.QBittorrent.APIKey != "qbit-api-key" {
		t.Errorf("Expected qBittorrent API key from api_key, got %q", cfg.QBittorrent.APIKey)
	}
	if !cfg.Indexers.BitSearch.Enabled {
		t.Error("Expected BitSearch enabled")
	}
	if cfg.Indexers.TorrentDownload.Enabled {
		t.Error("Expected TorrentDownload disabled")
	}
	if cfg.Indexers.BitSearch.BaseURL != "https://bitsearch.example" ||
		cfg.Indexers.BitSearch.Cookie != "session=bitsearch" ||
		len(cfg.Indexers.BitSearch.Categories) != 2 ||
		cfg.Indexers.BitSearch.RateLimitMS != 200 || cfg.Indexers.BitSearch.TimeoutMS != 15000 {
		t.Errorf("expected indexer bootstrap fields, got %#v", cfg.Indexers.BitSearch)
	}
}

func TestAttemptHealthConfigProgressMinimumBytes(t *testing.T) {
	cfg := AttemptHealthConfig{ProgressMinBytes: 1024}
	result, err := cfg.HealthDurations()
	if err != nil || result.ProgressMinBytes != 1024 {
		t.Fatalf("progress minimum = %d, err = %v", result.ProgressMinBytes, err)
	}
	if _, err := (AttemptHealthConfig{ProgressMinBytes: -1}).HealthDurations(); err == nil {
		t.Fatal("negative progress minimum accepted")
	}
}

func TestAttemptHealthConfigDefaultsAndOrdering(t *testing.T) {
	result, err := (AttemptHealthConfig{}).HealthDurations()
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if result.Version != 2 || result.MetadataGrace != 10*time.Minute || result.PeerDiscoveryGrace != 10*time.Minute ||
		result.ThroughputWindow != 10*time.Minute || result.NoProgressWindow != 20*time.Minute ||
		result.TargetETA != 45*time.Minute || result.NormalETACap != 2*time.Hour || result.HardETACap != 6*time.Hour ||
		result.NormalETASustain != 15*time.Minute || result.HardETASustain != 10*time.Minute ||
		result.AvailabilitySustain != 15*time.Minute || result.NextEvaluationInterval != time.Minute ||
		result.SwitchMargin != 15 || result.SwitchDwell != 15*time.Minute || result.SwitchCooldown != 30*time.Minute ||
		result.MaxSwitchAttempts != 3 || result.SwitchWindow != 2*time.Hour || result.TrialObservation != 20*time.Minute {
		t.Fatalf("defaults drifted: %#v", result)
	}
	if _, err := (AttemptHealthConfig{HardETASeconds: 7200, NormalETASeconds: 3600}).HealthDurations(); err != nil {
		t.Fatalf("hard >= normal rejected: %v", err)
	}
	if _, err := (AttemptHealthConfig{HardETASeconds: 3600, NormalETASeconds: 7200}).HealthDurations(); err == nil {
		t.Fatal("hard < normal accepted")
	}
	if _, err := (AttemptHealthConfig{NormalETASeconds: 1200, TargetETASeconds: 2700}).HealthDurations(); err == nil {
		t.Fatal("normal < target accepted")
	}
}

func TestVerificationConfigDefaultsAndValidation(t *testing.T) {
	version, minimum, extensions, stability, probe, err := (VerificationConfig{}).VerificationSettings()
	if err != nil || version != 1 || minimum <= 0 || len(extensions) == 0 || stability <= 0 || probe {
		t.Fatalf("verification defaults = %d, %d, %v, %s, %t, %v", version, minimum, extensions, stability, probe, err)
	}
	if _, _, _, _, _, err := (VerificationConfig{MinimumBytes: -1}).VerificationSettings(); err == nil {
		t.Fatal("negative verification minimum accepted")
	}
}

func TestImportConfigDefaultsAndValidation(t *testing.T) {
	version, mode, err := (ImportConfig{}).ImportSettings()
	if err != nil || version != 1 || mode != "auto" {
		t.Fatalf("import defaults = %d, %q, %v", version, mode, err)
	}
	if _, _, err := (ImportConfig{Mode: "rename"}).ImportSettings(); err == nil {
		t.Fatal("invalid import mode accepted")
	}
}

func TestSourceReliabilityConfigDefaultsAndValidation(t *testing.T) {
	version, minimum, halfLife, maximum, err := (SourceReliabilityConfig{}).ReliabilitySettings()
	if err != nil || version != 1 || minimum < 1 || halfLife <= 0 || maximum <= 0 {
		t.Fatalf("source reliability defaults = %d, %f, %s, %f, %v", version, minimum, halfLife, maximum, err)
	}
	if _, _, _, _, err := (SourceReliabilityConfig{MinimumSamples: -1}).ReliabilitySettings(); err == nil {
		t.Fatal("negative minimum samples accepted")
	}
}

func TestLoadQBittorrentDoesNotFallBackToUsernamePassword(t *testing.T) {
	content := `
qbittorrent:
  url: "http://q"
  username: "admin"
  password: "password"
`
	tmpfile, err := os.CreateTemp("", "config*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmpfile.Name())
	if _, err := tmpfile.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := tmpfile.Close(); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(tmpfile.Name())
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.QBittorrent.APIKey != "" {
		t.Fatalf("username/password must not supply qBittorrent API key, got %q", cfg.QBittorrent.APIKey)
	}
}

func TestLoadIgnoresLegacyJellyseerrConfig(t *testing.T) {
	tmpfile, err := os.CreateTemp("", "config*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmpfile.Name())
	if _, err := tmpfile.WriteString("jellyseerr:\n  url: https://legacy.example\n  api_key: legacy-token\n  server_key: legacy\n"); err != nil {
		t.Fatal(err)
	}
	if err := tmpfile.Close(); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(tmpfile.Name())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Seerr != (SeerrConfig{}) {
		t.Fatalf("legacy jellyseerr config must not supply Seerr: %#v", cfg.Seerr)
	}
}

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	tmpfile, err := os.CreateTemp("", "config*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(tmpfile.Name()) })
	if _, err := tmpfile.WriteString(content); err != nil {
		t.Fatal(err)
	}
	if err := tmpfile.Close(); err != nil {
		t.Fatal(err)
	}
	return tmpfile.Name()
}

// deploymentEnvSet sets the variables a container deployment supplies (see deploy/.env.example).
func deploymentEnvSet(t *testing.T) {
	t.Helper()
	vals := map[string]string{
		"ARRGO__SERVER__PORT":                        "8090",
		"ARRGO__SERVER__HOST":                        "0.0.0.0",
		"ARRGO__DATABASE__PATH":                      "/data/arrgo.db",
		"ARRGO__TMDB__API_KEY":                       "tmdb-key",
		"ARRGO__QBITTORRENT__URL":                    "http://qbittorrent:8080",
		"ARRGO__QBITTORRENT__API_KEY":                "qbit-key",
		"ARRGO__MEDIA__MOVIES_PATH":                  "/media/movies",
		"ARRGO__MEDIA__SHOWS_PATH":                   "/media/tv",
		"ARRGO__AUTH__DEFAULT_ADMIN_USER":            "admin",
		"ARRGO__AUTH__DEFAULT_ADMIN_PASSWORD":        "admin",
		"ARRGO__SEERR__URL":                          "http://jellyseerr:5055",
		"ARRGO__SEERR__API_KEY":                      "seerr-key",
		"ARRGO__SEERR__SERVER_KEY":                   "server-key",
		"ARRGO__OPENSUBTITLES__API_KEY":              "os-key",
		"ARRGO__OPENSUBTITLES__USERNAME":             "os-user",
		"ARRGO__OPENSUBTITLES__PASSWORD":             "os-pass",
		"ARRGO__INDEXERS__BITSEARCH__API_KEY":        "bit-key",
		"ARRGO__INDEXERS__BITSEARCH__BASE_URL":       "https://bitsearch.example",
		"ARRGO__INDEXERS__BITSEARCH__COOKIE":         "session=bits",
		"ARRGO__INDEXERS__TORRENTDOWNLOAD__API_KEY":  "td-key",
		"ARRGO__INDEXERS__TORRENTDOWNLOAD__BASE_URL": "https://td.example",
		"ARRGO__INDEXERS__TORRENTDOWNLOAD__COOKIE":   "session=td",
	}
	for k, v := range vals {
		t.Setenv(k, v)
	}
}

func TestEnvOverridePrecedence(t *testing.T) {
	path := writeTempConfig(t, `
server:
  port: 1111
  host: "file-host"
tmdb:
  api_key: "file-key"
qbittorrent:
  url: "http://file:8080"
media:
  movies_path: "/file/movies"
auth:
  default_admin_user: "file-admin"
`)
	t.Setenv("ARRGO__SERVER__PORT", "2222")
	t.Setenv("ARRGO__TMDB__API_KEY", "env-key")
	t.Setenv("ARRGO__QBITTORRENT__URL", "http://env:8080")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Server.Port != 2222 {
		t.Fatalf("env must win over file for server.port, got %d", cfg.Server.Port)
	}
	if cfg.TMDB.APIKey != "env-key" {
		t.Fatalf("env must win over file for tmdb.api_key, got %q", cfg.TMDB.APIKey)
	}
	if cfg.QBittorrent.URL != "http://env:8080" {
		t.Fatalf("env must win over file for qbittorrent.url, got %q", cfg.QBittorrent.URL)
	}
	if cfg.Server.Host != "file-host" {
		t.Fatalf("file value must remain when env unset, got %q", cfg.Server.Host)
	}
	if cfg.Media.MoviesPath != "/file/movies" {
		t.Fatalf("file value must remain when env unset, got %q", cfg.Media.MoviesPath)
	}
	if cfg.Auth.DefaultAdminUser != "file-admin" {
		t.Fatalf("file value must remain when env unset, got %q", cfg.Auth.DefaultAdminUser)
	}
}

func TestEnvOverrideServerPortInvalid(t *testing.T) {
	path := writeTempConfig(t, "server:\n  port: 8090\n")
	t.Setenv("ARRGO__SERVER__PORT", "not-a-number")
	if _, err := Load(path); err == nil {
		t.Fatal("invalid ARRGO__SERVER__PORT must fail Load")
	}
}

func TestEnvOverrideNestedIndexerFields(t *testing.T) {
	path := writeTempConfig(t, "server:\n  port: 8090\n")
	t.Setenv("ARRGO__INDEXERS__BITSEARCH__API_KEY", "bit-key")
	t.Setenv("ARRGO__INDEXERS__TORRENTDOWNLOAD__COOKIE", "td-cookie")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Indexers.BitSearch.APIKey != "bit-key" {
		t.Fatalf("bitsearch api_key not applied, got %q", cfg.Indexers.BitSearch.APIKey)
	}
	if cfg.Indexers.TorrentDownload.Cookie != "td-cookie" {
		t.Fatalf("torrentdownload cookie not applied, got %q", cfg.Indexers.TorrentDownload.Cookie)
	}
}

func TestLoadAbsentFileWithEnvOnly(t *testing.T) {
	deploymentEnvSet(t)
	missing := t.TempDir() + "/does-not-exist.yaml"

	cfg, err := Load(missing)
	if err != nil {
		t.Fatalf("env-only load with absent file must succeed: %v", err)
	}
	if cfg.Server.Port != 8090 {
		t.Fatalf("server.port not applied, got %d", cfg.Server.Port)
	}
	if cfg.TMDB.APIKey != "tmdb-key" {
		t.Fatalf("tmdb.api_key not applied, got %q", cfg.TMDB.APIKey)
	}
	if cfg.QBittorrent.URL != "http://qbittorrent:8080" {
		t.Fatalf("qbittorrent.url not applied, got %q", cfg.QBittorrent.URL)
	}
	if cfg.Database.Path != "/data/arrgo.db" {
		t.Fatalf("database.path not applied, got %q", cfg.Database.Path)
	}
	if cfg.Indexers.BitSearch.APIKey != "bit-key" {
		t.Fatalf("indexer key not applied, got %q", cfg.Indexers.BitSearch.APIKey)
	}
	// Validation defaults must still resolve for env-only configs.
	if _, _, _, _, _, err := cfg.RetryPolicy.RetryDurations(); err != nil {
		t.Fatalf("retry policy must validate with defaults: %v", err)
	}
}

func TestLoadZeroConfigUsesDefaults(t *testing.T) {
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, envVarPrefix) {
			t.Setenv(name, "")
		}
	}
	cfg, err := Load(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	if err != nil {
		t.Fatalf("zero-config load must succeed: %v", err)
	}
	if cfg.Server.Port != 8090 || cfg.Database.Path != DefaultDatabasePath {
		t.Fatalf("defaults = port %d, db %q", cfg.Server.Port, cfg.Database.Path)
	}
	if cfg.TMDB.APIKey != "" || cfg.Media.MoviesPath != "" {
		t.Fatalf("zero config must not invent a TMDb key or media path: %+v", cfg)
	}
}

func TestSetMediaPathsIsSeenByReaders(t *testing.T) {
	cfg := &Config{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			_ = cfg.MediaPaths()
		}
	}()
	cfg.SetMediaPaths(MediaConfig{MoviesPath: "/m", ShowsPath: "/t"})
	<-done
	if got := cfg.MediaPaths(); got.MoviesPath != "/m" || got.ShowsPath != "/t" {
		t.Fatalf("MediaPaths = %+v", got)
	}
}

func TestEnvOverrideUnknownVarWarns(t *testing.T) {
	path := writeTempConfig(t, "tmdb:\n  api_key: file-key\n")
	t.Setenv("ARRGO__BOGUS__FIELD", "value")
	t.Setenv("ARRGO__TMDB__API_KEY", "env-key")

	var buf strings.Builder
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.TMDB.APIKey != "env-key" {
		t.Fatalf("known override not applied, got %q", cfg.TMDB.APIKey)
	}
	if !strings.Contains(buf.String(), "ignoring unknown env override ARRGO__BOGUS__FIELD") {
		t.Fatalf("expected unknown-var warning, got log: %q", buf.String())
	}
}

func TestEnvOverrideServerPortOutOfRange(t *testing.T) {
	path := writeTempConfig(t, "server:\n  port: 8090\n")
	for _, bad := range []string{"0", "65536", "-1"} {
		t.Setenv("ARRGO__SERVER__PORT", bad)
		if _, err := Load(path); err == nil {
			t.Fatalf("port %s must fail Load", bad)
		}
	}
}

func TestEnvOverrideEmptyValueKeepsFileValue(t *testing.T) {
	path := writeTempConfig(t, `
seerr:
  url: "http://file-seerr:5055"
  api_key: "file-key"
`)
	// Explicitly empty overrides must NOT blank file values.
	t.Setenv("ARRGO__SEERR__URL", "")
	t.Setenv("ARRGO__SEERR__API_KEY", "")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Seerr.URL != "http://file-seerr:5055" {
		t.Fatalf("empty env must not overwrite file url, got %q", cfg.Seerr.URL)
	}
	if cfg.Seerr.APIKey != "file-key" {
		t.Fatalf("empty env must not overwrite file api key, got %q", cfg.Seerr.APIKey)
	}
}

func TestEnvOnlyConfigDefaultsServerPort(t *testing.T) {
	t.Setenv("ARRGO__TMDB__API_KEY", "env-key")
	cfg, err := Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Server.Port != 8090 {
		t.Fatalf("server.port = %d, want default 8090", cfg.Server.Port)
	}
}

// Old config files may still carry keys that were removed; they must keep loading.
func TestLoadIgnoresRemovedQualityKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "server:\n  port: 9100\nquality:\n  preferred: [\"1080p\"]\n  minimum: \"720p\"\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("config with removed quality keys must load: %v", err)
	}
	if cfg.Server.Port != 9100 {
		t.Errorf("port = %d, want 9100", cfg.Server.Port)
	}
}

func TestShowsActiveDownloadLimit(t *testing.T) {
	for _, test := range []struct {
		name    string
		file    string
		env     string
		want    int
		wantErr bool
	}{
		{"default", "", "", 3, false},
		{"from file", "shows:\n  max_active_downloads: 1\n", "", 1, false},
		{"environment wins", "shows:\n  max_active_downloads: 1\n", "5", 5, false},
		{"negative file value", "shows:\n  max_active_downloads: -1\n", "", 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.env != "" {
				t.Setenv("ARRGO__SHOWS__MAX_ACTIVE_DOWNLOADS", test.env)
			}
			cfg, err := Load(writeTempConfig(t, "server:\n  port: 8090\n"+test.file))
			if err != nil {
				t.Fatal(err)
			}
			got, err := cfg.Shows.ActiveDownloadLimit()
			if (err != nil) != test.wantErr || got != test.want {
				t.Fatalf("ActiveDownloadLimit() = %d, %v; want %d, error %v", got, err, test.want, test.wantErr)
			}
		})
	}
	t.Setenv("ARRGO__SHOWS__MAX_ACTIVE_DOWNLOADS", "-2")
	if _, err := Load(writeTempConfig(t, "server:\n  port: 8090\n")); err == nil {
		t.Fatal("a negative ARRGO__SHOWS__MAX_ACTIVE_DOWNLOADS must fail Load")
	}
}
