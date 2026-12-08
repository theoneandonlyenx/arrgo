package migration

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"github.com/theoneandonlyenx/arrgo/internal/subtitles"
)

func TestBazarrReadLive(t *testing.T) {
	const sentinelAPIKey = "BAZARR_LIVE_API_KEY_SENTINEL_111"

	var seenMethods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMethods = append(seenMethods, r.Method+" "+r.URL.Path)
		if r.Method != http.MethodGet {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("X-API-KEY") != sentinelAPIKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/system/status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"bazarr_version": "1.4.5",
				},
			})
		case "/api/system/languages/profiles":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"profileId": 1,
					"name":      "English + Spanish HI",
					"cutoff":    1,
					"items": []map[string]any{
						{"id": 1, "language": "eng", "audio_exclude": "True", "hi": "False", "forced": "False"},
						{"id": 2, "language": "en", "audio_exclude": "False", "hi": "False", "forced": "True"},
						{"id": 3, "language": "spa", "audio_exclude": "False", "hi": "True", "forced": "False"},
					},
				},
				{
					"profileId": 2,
					"name":      "Any Cutoff Brazilian",
					"cutoff":    65535,
					"items": []map[string]any{
						{"id": 1, "language": "pb", "audio_exclude": false, "hi": false, "forced": false},
					},
				},
			})
		case "/api/movies":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"tmdbId": "550", "title": "Fight Club", "profileId": 1},
					{"tmdbId": "603", "title": "The Matrix", "profileId": nil},
				},
			})
		case "/api/series":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"tvdbId": 81189, "title": "Breaking Bad", "profileId": 2},
					{"tvdbId": 121361, "title": "Game of Thrones", "profileId": nil},
				},
			})
		case "/api/system/providers":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"name": "opensubtitlescom", "status": "Good"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	reader := NewBazarrReader(srv.Client())
	payload, err := reader.ReadLive(context.Background(), LiveSourceRequest{
		SourceApp: SourceBazarr,
		URL:       srv.URL,
		APIKey:    sentinelAPIKey,
	})
	if err != nil {
		t.Fatalf("ReadLive failed: %v", err)
	}

	for _, m := range seenMethods {
		if !strings.HasPrefix(m, "GET ") {
			t.Fatalf("expected GET-only live requests, saw %q", m)
		}
	}
	if payload.SourceVersion != "1.4.5" {
		t.Errorf("SourceVersion = %q, want 1.4.5", payload.SourceVersion)
	}
	if err := AssertNoSecrets(payload, sentinelAPIKey); err != nil {
		t.Fatalf("Bazarr live payload leaked secret: %v", err)
	}

	if len(payload.SubtitleProfiles) != 2 {
		t.Fatalf("len(SubtitleProfiles) = %d, want 2: %+v", len(payload.SubtitleProfiles), payload.SubtitleProfiles)
	}
	for _, rec := range payload.SubtitleProfiles {
		bazarrTestAssertValidProfile(t, rec)
	}

	p1 := payload.SubtitleProfiles[0]
	if p1.Name != "English + Spanish HI" || p1.CutoffLanguage != "en" || !p1.OriginalAudioAware || !p1.HearingImpaired || !p1.AllowFallback {
		t.Fatalf("unexpected profile 1: %+v", p1)
	}
	if len(p1.Languages) != 2 || p1.Languages[0].Code != "en" || p1.Languages[1].Code != "es" {
		t.Fatalf("unexpected profile 1 languages (expected deduped [en es]): %+v", p1.Languages)
	}
	if !slices.Equal(p1.Kinds, []subtitles.TrackKind{subtitles.TrackFull, subtitles.TrackForced, subtitles.TrackSDH}) {
		t.Fatalf("unexpected profile 1 kinds: %v", p1.Kinds)
	}

	p2 := payload.SubtitleProfiles[1]
	if p2.CutoffLanguage != "" || len(p2.Languages) != 1 || p2.Languages[0].Code != "pt-br" {
		t.Fatalf("unexpected profile 2 (Any cutoff 65535 + pb -> pt-br): %+v", p2)
	}

	if len(payload.SubtitleAssignments) != 2 {
		t.Fatalf("len(SubtitleAssignments) = %d, want 2: %+v", len(payload.SubtitleAssignments), payload.SubtitleAssignments)
	}
	if payload.SubtitleAssignments[0].MediaType != "movie" || payload.SubtitleAssignments[0].TmdbID != 550 || payload.SubtitleAssignments[0].ProfileName != "English + Spanish HI" {
		t.Fatalf("unexpected movie assignment: %+v", payload.SubtitleAssignments[0])
	}
	if payload.SubtitleAssignments[1].MediaType != "show" || payload.SubtitleAssignments[1].TvdbID != 81189 || payload.SubtitleAssignments[1].ProfileName != "Any Cutoff Brazilian" {
		t.Fatalf("unexpected show assignment: %+v", payload.SubtitleAssignments[1])
	}

	if len(payload.SubtitleProviderHints) != 1 || payload.SubtitleProviderHints[0].Kind != "opensubtitles" {
		t.Fatalf("unexpected provider hints: %+v", payload.SubtitleProviderHints)
	}
	if len(payload.NeedsSecrets) != 1 || payload.NeedsSecrets[0].SettingsPath != SettingsPathSubtitles {
		t.Fatalf("unexpected NeedsSecrets: %+v", payload.NeedsSecrets)
	}
}

func TestBazarrReadArchiveWithConfigYAMLAndSecretRedaction(t *testing.T) {
	const (
		sentinelOpenSubPass = "OPENSUB_PASSWORD_SENTINEL_XYZ_999"
		sentinelOpenSubKey  = "OPENSUB_API_KEY_SENTINEL_888"
		sentinelAuthKey     = "BAZARR_YAML_AUTH_KEY_SENTINEL_777"
		sentinelRadarrKey   = "BAZARR_RADARR_KEY_SENTINEL_666"
	)

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "bazarr.db")
	bazarrTestBuildDB(t, dbPath)

	configYAML := `
auth:
  apikey: ` + sentinelAuthKey + `
  password: ` + sentinelOpenSubPass + `
general:
  use_embedded_subs: false
  movie_default_profile: 1
  serie_default_profile: 2
  enabled_providers:
    - opensubtitlescom
    - podnapisi
opensubtitlescom:
  username: myuser
  password: ` + sentinelOpenSubPass + `
  apikey: ` + sentinelOpenSubKey + `
radarr:
  apikey: ` + sentinelRadarrKey + `
`

	zipBuf := bazarrTestBuildZip(t, map[string][]byte{
		"bazarr.db":   bazarrTestMustReadFile(t, dbPath),
		"config.yaml": []byte(configYAML),
	})

	extracted, err := ExtractSafeArchive(tmpDir, bytes.NewReader(zipBuf))
	if err != nil {
		t.Fatalf("ExtractSafeArchive failed: %v", err)
	}
	defer extracted.Cleanup()

	reader := NewBazarrReader(nil)
	payload, err := reader.ReadArchive(context.Background(), extracted.Dir)
	if err != nil {
		t.Fatalf("ReadArchive failed: %v", err)
	}

	sentinels := []string{sentinelOpenSubPass, sentinelOpenSubKey, sentinelAuthKey, sentinelRadarrKey}
	if err := AssertNoSecrets(payload, sentinels...); err != nil {
		t.Fatalf("Bazarr archive payload leaked secret: %v", err)
	}
	if err := AssertNoSecrets(payload.Summarize(), sentinels...); err != nil {
		t.Fatalf("Bazarr archive summary leaked secret: %v", err)
	}

	// Only 2 valid profiles emitted; profile 3 with only invalid language must produce a warning and be skipped.
	if len(payload.SubtitleProfiles) != 2 {
		t.Fatalf("len(SubtitleProfiles) = %d, want 2: %+v", len(payload.SubtitleProfiles), payload.SubtitleProfiles)
	}
	for _, rec := range payload.SubtitleProfiles {
		bazarrTestAssertValidProfile(t, rec)
		if rec.EmbeddedPolicy != subtitles.ExternalRequired {
			t.Errorf("expected EmbeddedPolicy=external_required from config.yaml use_embedded_subs=false, got %q", rec.EmbeddedPolicy)
		}
		if !rec.IsDefault {
			t.Errorf("expected profile %q marked IsDefault from config.yaml", rec.Name)
		}
	}

	if len(payload.Warnings) == 0 {
		t.Fatal("expected warning for invalid language profile")
	}

	if len(payload.SubtitleAssignments) != 2 {
		t.Fatalf("len(SubtitleAssignments) = %d, want 2: %+v", len(payload.SubtitleAssignments), payload.SubtitleAssignments)
	}

	if len(payload.SubtitleProviderHints) != 2 {
		t.Fatalf("len(SubtitleProviderHints) = %d, want 2: %+v", len(payload.SubtitleProviderHints), payload.SubtitleProviderHints)
	}
	var foundOpenSub bool
	for _, h := range payload.SubtitleProviderHints {
		if h.Kind == "opensubtitles" && h.Name == "OpenSubtitles" && h.Enabled && len(h.NeedsSecrets) > 0 {
			foundOpenSub = true
		}
	}
	if !foundOpenSub {
		t.Fatalf("expected OpenSubtitles provider hint with NeedsSecrets: %+v", payload.SubtitleProviderHints)
	}

	var foundSubHint bool
	for _, s := range payload.NeedsSecrets {
		if s.SettingsPath == SettingsPathSubtitles && s.Implementation == "opensubtitles" {
			foundSubHint = true
		}
	}
	if !foundSubHint {
		t.Fatalf("expected SecretHint with SettingsPathSubtitles for opensubtitles: %+v", payload.NeedsSecrets)
	}

	if len(payload.OmittedItems) != 1 || payload.OmittedItems[0].Category != "History" || payload.OmittedItems[0].Count != 2 {
		t.Fatalf("expected omitted History count=2, got %+v", payload.OmittedItems)
	}
}

func TestBazarrReadLiveValidationErrors(t *testing.T) {
	reader := NewBazarrReader(nil)
	if _, err := reader.ReadLive(context.Background(), LiveSourceRequest{URL: "bad-url", APIKey: "k"}); err == nil {
		t.Fatal("expected error for invalid URL")
	}
	if _, err := reader.ReadLive(context.Background(), LiveSourceRequest{URL: "http://localhost:6767"}); err == nil {
		t.Fatal("expected error for missing API key")
	}
}

func bazarrTestAssertValidProfile(t *testing.T, rec SubtitleProfileRecord) {
	t.Helper()
	err := subtitles.ValidateProfile(subtitles.SubtitleProfile{
		Name:               rec.Name,
		Enabled:            true,
		Languages:          append([]subtitles.Language(nil), rec.Languages...),
		Kinds:              append([]subtitles.TrackKind(nil), rec.Kinds...),
		HearingImpaired:    rec.HearingImpaired,
		OriginalAudioAware: rec.OriginalAudioAware,
		AllowFallback:      rec.AllowFallback,
		CutoffLanguage:     rec.CutoffLanguage,
		EmbeddedPolicy:     rec.EmbeddedPolicy,
		Monitored:          true,
		IsDefault:          rec.IsDefault,
	})
	if err != nil {
		t.Fatalf("emitted Bazarr profile %q failed subtitles.ValidateProfile: %v (%+v)", rec.Name, err, rec)
	}
}

func bazarrTestBuildDB(t *testing.T, dbPath string) {
	t.Helper()
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()

	schema := `
CREATE TABLE table_languages_profiles (
	profileId INTEGER PRIMARY KEY,
	name TEXT,
	cutoff INTEGER,
	items TEXT
);
CREATE TABLE table_movies (
	radarrId INTEGER PRIMARY KEY,
	tmdbId TEXT,
	title TEXT,
	profileId INTEGER
);
CREATE TABLE table_shows (
	sonarrSeriesId INTEGER PRIMARY KEY,
	tvdbId INTEGER,
	title TEXT,
	profileId INTEGER
);
CREATE TABLE table_history_movie (id INTEGER PRIMARY KEY);
CREATE TABLE table_history_episode (id INTEGER PRIMARY KEY);
`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("create bazarr schema: %v", err)
	}

	_, err = db.Exec(`INSERT INTO table_languages_profiles (profileId, name, cutoff, items) VALUES
		(1, 'Movies EN/FR', 1, '[{"id":1,"language":"en","audio_exclude":"True","hi":"False","forced":"False"},{"id":2,"language":"fre","audio_exclude":"False","hi":"True","forced":"False"}]'),
		(2, 'Anime JA Forced', NULL, '[{"id":1,"language":"jpn","audio_exclude":"False","hi":"False","forced":"True"}]'),
		(3, 'Broken Profile', NULL, '[{"id":1,"language":"!!!invalid!!!","audio_exclude":"False","hi":"False","forced":"False"}]')`)
	if err != nil {
		t.Fatalf("insert profiles: %v", err)
	}
	_, err = db.Exec(`INSERT INTO table_movies (radarrId, tmdbId, title, profileId) VALUES
		(1, '27205', 'Inception', 1),
		(2, '157336', 'Interstellar', NULL)`)
	if err != nil {
		t.Fatalf("insert movies: %v", err)
	}
	_, err = db.Exec(`INSERT INTO table_shows (sonarrSeriesId, tvdbId, title, profileId) VALUES
		(1, 267440, 'Attack on Titan', 2)`)
	if err != nil {
		t.Fatalf("insert shows: %v", err)
	}
	_, err = db.Exec(`INSERT INTO table_history_movie (id) VALUES (1)`)
	if err != nil {
		t.Fatalf("insert movie history: %v", err)
	}
	_, err = db.Exec(`INSERT INTO table_history_episode (id) VALUES (1)`)
	if err != nil {
		t.Fatalf("insert episode history: %v", err)
	}
}

func bazarrTestBuildZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func bazarrTestMustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return b
}
