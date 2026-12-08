package scenarios

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/theoneandonlyenx/arrgo/internal/auth"
	"github.com/theoneandonlyenx/arrgo/internal/migration"
	"github.com/theoneandonlyenx/arrgo/internal/naming"
	"github.com/theoneandonlyenx/arrgo/internal/testkit"
)

const (
	migAdminUser     = "migration-admin"
	migAdminPassword = "migration-admin-password"

	migProwlarrAPIKey      = "PARITY_PROWLARR_API_KEY_SENTINEL"
	migProwlarrTorznabKey  = "PARITY_PROWLARR_TORZNAB_KEY_SENTINEL"
	migProwlarrQBITPass    = "PARITY_PROWLARR_QBIT_PASS_SENTINEL"
	migProwlarrDiscordHook = "https://discord.com/api/webhooks/1/PARITY_PROWARR_DISCORD_SENTINEL"
	migBazarrAPIKey        = "PARITY_BAZARR_API_KEY_SENTINEL"
	migQBittorrentPass     = "PARITY_QBIT_PASSWORD_SENTINEL"
	migQBittorrentSID      = "PARITY_QBIT_SID_SENTINEL"
	migQBittorrentPrefPass = "PARITY_QBIT_PREF_PASSWORD_SENTINEL"
	migQBittorrentProxy    = "PARITY_QBIT_PROXY_PASSWORD_SENTINEL"
)

var migFixtureSentinels = []string{
	"SENTINEL_RADARR_CONFIG_XML_KEY",
	"SENTINEL_RADARR_TRAKT_TOKEN",
	"SENTINEL_RADARR_TRAKT_REFRESH",
	"SENTINEL_RADARR_PLEX_TOKEN",
	"SENTINEL_RADARR_TORZNAB_KEY",
	"SENTINEL_RADARR_COOKIE",
	"SENTINEL_RADARR_NZB_KEY",
	"SENTINEL_RADARR_PRIVATE_COOKIE",
	"SENTINEL_RADARR_QBIT_PASS",
	"SENTINEL_RADARR_SAB_KEY",
	"SENTINEL_RADARR_RTORRENT_PASS",
	"SENTINEL_RADARR_DISCORD_HOOK",
	"SENTINEL_RADARR_WEBHOOK_PASS",
	"SENTINEL_RADARR_JELLYFIN_KEY",
	"SENTINEL_RADARR_EMAIL_PASS",
	"SENTINEL_SONARR_CONFIG_XML_KEY",
	"SENTINEL_SONARR_TRAKT_TOKEN",
	"SENTINEL_SONARR_PLEX_TOKEN",
	"SENTINEL_SONARR_PEER_KEY",
	"SENTINEL_SONARR_TORZNAB_KEY",
	"SENTINEL_SONARR_NZB_KEY",
	"SENTINEL_SONARR_QBIT_PASS",
	"SENTINEL_SONARR_DELUGE_PASS",
	"SENTINEL_SONARR_NZBGET_PASS",
	"SENTINEL_SONARR_TG_BOT",
	"SENTINEL_SONARR_NTFY_TOKEN",
	"SENTINEL_SONARR_PO_API",
	"SENTINEL_SONARR_PO_USER",
	"SENTINEL_SONARR_SLACK_HOOK",
	migProwlarrAPIKey,
	migProwlarrTorznabKey,
	migProwlarrQBITPass,
	"PARITY_PROWARR_DISCORD_SENTINEL",
	migBazarrAPIKey,
	migQBittorrentPass,
	migQBittorrentSID,
	migQBittorrentPrefPass,
	migQBittorrentProxy,
}

type migrationFixture struct {
	app      *testkit.App
	http     *migrationHTTP
	movies   string
	shows    string
	prowlarr string
	bazarr   string
	qbit     string
}

type migrationHTTP struct {
	t      *testing.T
	app    *testkit.App
	cookie *http.Cookie
	bodies [][]byte
}

func newMigrationFixture(t *testing.T) *migrationFixture {
	t.Helper()
	app := testkit.NewApp(t, "test-api-key")
	f := &migrationFixture{
		app:    app,
		movies: app.Media.MoviesPath(),
		shows:  filepath.Join(app.Media.Root(), "tv"),
	}
	for _, dir := range []string{f.movies, f.shows} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("create media root %s: %v", dir, err)
		}
	}
	f.http = newMigrationHTTP(t, app)
	f.prowlarr = newProwlarrFixture(t)
	f.bazarr = newBazarrFixture(t)
	f.qbit = newQBittorrentFixture(t)
	return f
}

func newMigrationHTTP(t *testing.T, app *testkit.App) *migrationHTTP {
	t.Helper()
	if _, err := app.Users.CreateUser(migAdminUser, migAdminPassword); err != nil {
		t.Fatalf("create admin user: %v", err)
	}
	user, err := app.Users.Authenticate(migAdminUser, migAdminPassword)
	if err != nil {
		t.Fatalf("authenticate admin user: %v", err)
	}
	sessionID, err := app.Sessions.CreateSession(user)
	if err != nil {
		t.Fatalf("create admin session: %v", err)
	}
	return &migrationHTTP{
		t:      t,
		app:    app,
		cookie: &http.Cookie{Name: auth.SessionCookieName, Value: sessionID},
	}
}

func (h *migrationHTTP) request(method, path string, body []byte, contentType string) (int, []byte) {
	h.t.Helper()
	req, err := http.NewRequest(method, h.app.URL()+path, bytes.NewReader(body))
	if err != nil {
		h.t.Fatalf("%s %s: build request: %v", method, path, err)
	}
	req.AddCookie(h.cookie)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatalf("%s %s: read body: %v", method, path, err)
	}
	h.bodies = append(h.bodies, data)
	return resp.StatusCode, data
}

func (h *migrationHTTP) captureArchive(app migration.SourceApp, filename string, archive []byte) migration.Snapshot {
	h.t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("sourceApp", string(app)); err != nil {
		h.t.Fatal(err)
	}
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := part.Write(archive); err != nil {
		h.t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		h.t.Fatal(err)
	}
	code, body := h.request(http.MethodPost, "/api/admin/migration/snapshots/archive", buf.Bytes(), writer.FormDataContentType())
	if code != http.StatusCreated {
		h.t.Fatalf("capture %s archive status = %d: %s", app, code, body)
	}
	var snapshot migration.Snapshot
	if err := json.Unmarshal(body, &snapshot); err != nil {
		h.t.Fatalf("decode %s snapshot: %v", app, err)
	}
	return snapshot
}

func (h *migrationHTTP) captureLive(app migration.SourceApp, url, apiKey, username, password string) migration.Snapshot {
	h.t.Helper()
	payload, err := json.Marshal(migration.LiveSourceRequest{
		SourceApp: app, URL: url, APIKey: apiKey, Username: username, Password: password,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	code, body := h.request(http.MethodPost, "/api/admin/migration/snapshots/live", payload, "application/json")
	if code != http.StatusCreated {
		h.t.Fatalf("capture %s live status = %d: %s", app, code, body)
	}
	var snapshot migration.Snapshot
	if err := json.Unmarshal(body, &snapshot); err != nil {
		h.t.Fatalf("decode %s snapshot: %v", app, err)
	}
	return snapshot
}

func (h *migrationHTTP) preview(snapshotIDs []int64, mappings []migration.RootPathMapping) migration.Preview {
	h.t.Helper()
	payload, err := json.Marshal(struct {
		SnapshotIDs  []int64                     `json:"snapshotIds"`
		RootMappings []migration.RootPathMapping `json:"rootMappings"`
	}{snapshotIDs, mappings})
	if err != nil {
		h.t.Fatal(err)
	}
	code, body := h.request(http.MethodPost, "/api/admin/migration/preview", payload, "application/json")
	if code != http.StatusOK {
		h.t.Fatalf("preview status = %d: %s", code, body)
	}
	var preview migration.Preview
	if err := json.Unmarshal(body, &preview); err != nil {
		h.t.Fatalf("decode preview: %v", err)
	}
	return preview
}

func (h *migrationHTTP) apply(selection migration.Selection) migration.Batch {
	h.t.Helper()
	payload, err := json.Marshal(selection)
	if err != nil {
		h.t.Fatal(err)
	}
	code, body := h.request(http.MethodPost, "/api/admin/migration/apply", payload, "application/json")
	if code != http.StatusAccepted {
		h.t.Fatalf("apply status = %d: %s", code, body)
	}
	var batch migration.Batch
	if err := json.Unmarshal(body, &batch); err != nil {
		h.t.Fatalf("decode batch: %v", err)
	}
	return batch
}

func (h *migrationHTTP) getBatch(id int64) migration.Batch {
	h.t.Helper()
	code, body := h.request(http.MethodGet, fmt.Sprintf("/api/admin/migration/batches/%d", id), nil, "")
	if code != http.StatusOK {
		h.t.Fatalf("get batch %d status = %d: %s", id, code, body)
	}
	var batch migration.Batch
	if err := json.Unmarshal(body, &batch); err != nil {
		h.t.Fatalf("decode batch %d: %v", id, err)
	}
	return batch
}

func (h *migrationHTTP) driveBatch(batchID int64) migration.Batch {
	h.t.Helper()
	for attempt := 0; attempt < 20; attempt++ {
		if _, err := h.app.Work.ProcessDue(context.Background()); err != nil {
			h.t.Fatalf("process work: %v", err)
		}
		batch := h.getBatch(batchID)
		switch batch.State {
		case migration.BatchStateCompleted, migration.BatchStateCompletedWithErrors, migration.BatchStateFailed:
			return batch
		}
		h.app.Clock.Advance(5 * time.Minute)
	}
	batch := h.getBatch(batchID)
	h.t.Fatalf("batch %d did not finish (state %q)", batchID, batch.State)
	return batch
}

func (h *migrationHTTP) undo(batchID int64) migration.UndoReport {
	h.t.Helper()
	code, body := h.request(http.MethodPost, fmt.Sprintf("/api/admin/migration/batches/%d/undo", batchID), []byte("{}"), "application/json")
	if code != http.StatusOK {
		h.t.Fatalf("undo batch %d status = %d: %s", batchID, code, body)
	}
	var report migration.UndoReport
	if err := json.Unmarshal(body, &report); err != nil {
		h.t.Fatalf("decode undo report: %v", err)
	}
	return report
}

func (f *migrationFixture) captureAll(t *testing.T) map[migration.SourceApp]migration.Snapshot {
	t.Helper()
	snapshots := map[migration.SourceApp]migration.Snapshot{
		migration.SourceRadarr:      f.http.captureArchive(migration.SourceRadarr, "radarr.zip", radarrArchive(t)),
		migration.SourceSonarr:      f.http.captureArchive(migration.SourceSonarr, "sonarr.zip", sonarrArchive(t)),
		migration.SourceProwlarr:    f.http.captureLive(migration.SourceProwlarr, f.prowlarr, migProwlarrAPIKey, "", ""),
		migration.SourceBazarr:      f.http.captureLive(migration.SourceBazarr, f.bazarr, migBazarrAPIKey, "", ""),
		migration.SourceQBittorrent: f.http.captureLive(migration.SourceQBittorrent, f.qbit, "", "admin", migQBittorrentPass),
	}
	return snapshots
}

func migrationSnapshotIDs(snapshots map[migration.SourceApp]migration.Snapshot) []int64 {
	return []int64{
		snapshots[migration.SourceRadarr].ID,
		snapshots[migration.SourceSonarr].ID,
		snapshots[migration.SourceProwlarr].ID,
		snapshots[migration.SourceBazarr].ID,
		snapshots[migration.SourceQBittorrent].ID,
	}
}

func (f *migrationFixture) mappings() []migration.RootPathMapping {
	return []migration.RootPathMapping{
		{OldRoot: "/media/movies", NewRoot: f.movies},
		{OldRoot: "/media/tv", NewRoot: f.shows},
	}
}

func migrationFullSelection(snapshotIDs []int64, mappings []migration.RootPathMapping, clientKey string) migration.Selection {
	return migration.Selection{
		SnapshotIDs:               snapshotIDs,
		RootMappings:              mappings,
		IncludeCustomFormats:      true,
		IncludeQualityProfiles:    true,
		IncludeRootFolders:        true,
		IncludeNaming:             true,
		IncludeExclusions:         true,
		IncludeBlocklist:          true,
		IncludeImportLists:        true,
		IncludeIndexers:           true,
		IncludeRemotePathMappings: true,
		IncludeNotifications:      true,
		IncludeSubtitleProfiles:   true,
		IncludeMovies:             true,
		IncludeShows:              true,
		SelectedDownloadClientKey: clientKey,
	}
}

func migrationQBittorrentKey(t *testing.T, preview migration.Preview) string {
	t.Helper()
	for _, candidate := range preview.DownloadClients.Candidates {
		if candidate.ClientType == "qbittorrent" && strings.Contains(candidate.Host, "qbittorrent") {
			return candidate.Key
		}
	}
	t.Fatalf("preview has no qBittorrent candidate derived from the *arr snapshots: %+v", preview.DownloadClients)
	return ""
}

func radarrArchive(t *testing.T) []byte {
	t.Helper()
	return migrationSQLiteArchive(t, "../../internal/migration/testdata/radarr_v5.sql", "radarr.db", map[string][]byte{
		"config.xml": []byte("<Config><ApiKey>SENTINEL_RADARR_CONFIG_XML_KEY</ApiKey></Config>"),
	})
}

func sonarrArchive(t *testing.T) []byte {
	t.Helper()
	return migrationSQLiteArchive(t, "../../internal/migration/testdata/sonarr_v4.sql", "sonarr.db", map[string][]byte{
		"config.xml": []byte("<Config><ApiKey>SENTINEL_SONARR_CONFIG_XML_KEY</ApiKey></Config>"),
	})
}

func migrationSQLiteArchive(t *testing.T, fixturePath, dbName string, extra map[string][]byte) []byte {
	t.Helper()
	sqlBytes, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read fixture %s: %v", fixturePath, err)
	}
	dbPath := filepath.Join(t.TempDir(), dbName)
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("open fixture SQLite: %v", err)
	}
	if _, err := db.Exec(string(sqlBytes)); err != nil {
		_ = db.Close()
		t.Fatalf("exec fixture SQL %s: %v", fixturePath, err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close fixture SQLite: %v", err)
	}
	dbBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read fixture SQLite: %v", err)
	}
	files := map[string][]byte{dbName: dbBytes}
	for name, content := range extra {
		files[name] = content
	}
	return migrationZip(t, files)
}

func migrationZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for name, content := range files {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
		if _, err := entry.Write(content); err != nil {
			t.Fatalf("write zip entry %s: %v", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func migrationCount(t *testing.T, app *testkit.App, query string, args ...any) int {
	t.Helper()
	var n int
	if err := app.DB.DB.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return n
}

func migrationString(t *testing.T, app *testkit.App, query string, args ...any) string {
	t.Helper()
	var value string
	if err := app.DB.DB.QueryRow(query, args...).Scan(&value); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return value
}

func migrationID(t *testing.T, app *testkit.App, query string, args ...any) int {
	t.Helper()
	var value int
	if err := app.DB.DB.QueryRow(query, args...).Scan(&value); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return value
}

type migrationCounts map[string]int

func migrationFamilyCounts(t *testing.T, app *testkit.App) migrationCounts {
	t.Helper()
	tables := []string{
		"custom_formats", "quality_profiles", "root_folders", "import_exclusions", "import_lists",
		"indexer_configurations", "qbittorrent_connection", "remote_path_mappings", "notifications",
		"subtitle_profiles", "subtitle_profile_assignments", "movies", "shows", "seasons", "episodes",
		"fulfillment_intents", "fulfillment_verified_media_files", "movie_quality_versions",
		"episode_quality_versions", "fulfillment_release_blacklists",
	}
	counts := migrationCounts{}
	for _, table := range tables {
		counts[table] = migrationCount(t, app, "SELECT COUNT(*) FROM "+table)
	}
	return counts
}

func migrationAssertCountsEqual(t *testing.T, got, want migrationCounts, context string) {
	t.Helper()
	for table, expected := range want {
		if got[table] != expected {
			t.Fatalf("%s: %s = %d, want %d", context, table, got[table], expected)
		}
	}
}

func migrationWriteMedia(t *testing.T, f *migrationFixture) map[string]string {
	t.Helper()
	files := map[string]string{
		filepath.Join(f.movies, "The Matrix (1999)", "The.Matrix.1999.1080p.Remux.mkv"):                      "matrix-bytes",
		filepath.Join(f.movies, "Interstellar (2014)", "Interstellar.2014.IMAX.2160p.Remux.mkv"):             "interstellar-bytes",
		filepath.Join(f.shows, "Breaking Bad (2008)", "Season 01", "Breaking.Bad.S01E01E02.1080p.Remux.mkv"): "bb-multi",
		filepath.Join(f.shows, "Breaking Bad (2008)", "Season 01", "Breaking.Bad.S01E03.2160p.Remux.mkv"):    "bb-e03",
		filepath.Join(f.shows, "TVDB Only Anime (2021)", "Season 01", "Anime.S01E01.1080p.WEB-DL.mkv"):       "anime",
	}
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("create media dir: %v", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write media file %s: %v", path, err)
		}
	}
	return files
}

func migrationAssertFilesUnchanged(t *testing.T, files map[string]string) {
	t.Helper()
	for path, content := range files {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("media file %s missing after migration: %v", path, err)
		}
		if string(got) != content {
			t.Fatalf("media file %s changed: got %q want %q", path, got, content)
		}
	}
}

func migrationAssertNoSecrets(t *testing.T, app *testkit.App, bodies [][]byte) {
	t.Helper()
	checks := []string{
		`SELECT COUNT(*) FROM migration_snapshots WHERE payload LIKE ? OR summary LIKE ? OR source_label LIKE ? OR source_version LIKE ?`,
		`SELECT COUNT(*) FROM migration_batches WHERE selection LIKE ? OR summary LIKE ? OR error LIKE ?`,
		`SELECT COUNT(*) FROM migration_batch_items WHERE payload LIKE ? OR reason LIKE ?`,
		`SELECT COUNT(*) FROM migration_batch_rows WHERE previous_state LIKE ? OR created_fingerprint LIKE ?`,
		`SELECT COUNT(*) FROM system_logs WHERE message LIKE ? OR COALESCE(details, '') LIKE ?`,
	}
	for _, sentinel := range migFixtureSentinels {
		like := "%" + sentinel + "%"
		for _, query := range checks {
			args := []any{}
			for i := 0; i < strings.Count(query, "?"); i++ {
				args = append(args, like)
			}
			if n := migrationCount(t, app, query, args...); n != 0 {
				t.Fatalf("sentinel %q found in storage by query %s", sentinel, query)
			}
		}
		for i, body := range bodies {
			if strings.Contains(string(body), sentinel) {
				t.Fatalf("sentinel %q leaked in HTTP response body %d", sentinel, i)
			}
		}
	}
}

func newProwlarrFixture(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("X-Api-Key") != migProwlarrAPIKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/system/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "1.24.3.4754"})
		case "/api/v1/indexer":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id": 1, "name": "1337x (Prowlarr)", "implementation": "Torznab",
					"configContract": "TorznabSettings", "protocol": "torrent", "enable": true,
					"fields": []map[string]any{
						{"name": "baseUrl", "value": "http://prowlarr:9696/1/"},
						{"name": "apiPath", "value": "/api"},
						{"name": "apiKey", "value": migProwlarrTorznabKey},
						{"name": "categories", "value": []int{2000, 5000}},
					},
				},
				{
					"id": 2, "name": "BitSearch", "implementation": "Cardigann",
					"definitionName": "bitsearch", "protocol": "torrent", "enable": true,
					"fields": []map[string]any{{"name": "baseUrl", "value": "https://bitsearch.eu/"}},
				},
				{
					"id": 3, "name": "NZBgeek", "implementation": "Newznab",
					"configContract": "NewznabSettings", "protocol": "usenet", "enable": true,
					"fields": []map[string]any{{"name": "baseUrl", "value": "https://api.nzbgeek.info"}},
				},
			})
		case "/api/v1/downloadclient":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id": 10, "name": "qBittorrent", "implementation": "QBittorrent", "protocol": "torrent", "enable": true,
					"fields": []map[string]any{
						{"name": "host", "value": "qbittorrent"},
						{"name": "port", "value": 8080},
						{"name": "username", "value": "admin"},
						{"name": "password", "value": migProwlarrQBITPass},
						{"name": "category", "value": "movies"},
					},
				},
				{
					"id": 11, "name": "SABnzbd", "implementation": "Sabnzbd", "protocol": "usenet", "enable": true,
					"fields": []map[string]any{{"name": "host", "value": "sab"}, {"name": "apiKey", "value": migProwlarrQBITPass}},
				},
			})
		case "/api/v1/notification":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id": 20, "name": "Ops Discord", "implementation": "Discord",
					"onGrab": true, "onHealthIssue": true, "includeHealthWarnings": true,
					"fields": []map[string]any{
						{"name": "webHookUrl", "value": migProwlarrDiscordHook},
						{"name": "username", "value": "ProwlarrBot"},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func newBazarrFixture(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("X-API-KEY") != migBazarrAPIKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/system/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"bazarr_version": "1.4.5"}})
		case "/api/system/languages/profiles":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"profileId": 1, "name": "English + Spanish HI", "cutoff": 1,
					"items": []map[string]any{
						{"id": 1, "language": "eng", "audio_exclude": "True", "hi": "False", "forced": "False"},
						{"id": 2, "language": "en", "audio_exclude": "False", "hi": "False", "forced": "True"},
						{"id": 3, "language": "spa", "audio_exclude": "False", "hi": "True", "forced": "False"},
					},
				},
				{
					"profileId": 2, "name": "Any Cutoff Brazilian", "cutoff": 65535,
					"items": []map[string]any{{"id": 1, "language": "pb", "audio_exclude": false, "hi": false, "forced": false}},
				},
			})
		case "/api/movies":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
				{"tmdbId": "603", "title": "The Matrix", "profileId": 1},
			}})
		case "/api/series":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
				{"tvdbId": 81189, "title": "Breaking Bad", "profileId": 2},
			}})
		case "/api/system/providers":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
				{"name": "opensubtitlescom", "status": "Good"},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func newQBittorrentFixture(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/login":
			if r.Method != http.MethodPost {
				http.Error(w, "POST expected", http.StatusMethodNotAllowed)
				return
			}
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			if r.FormValue("username") != "admin" || r.FormValue("password") != migQBittorrentPass {
				_, _ = w.Write([]byte("Fails."))
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: migQBittorrentSID, Path: "/"})
			_, _ = w.Write([]byte("Ok."))
		case "/api/v2/app/version":
			if r.Method != http.MethodGet || migrationCookieValue(r, "SID") != migQBittorrentSID {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte("v4.6.5"))
		case "/api/v2/app/preferences":
			if r.Method != http.MethodGet || migrationCookieValue(r, "SID") != migQBittorrentSID {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"save_path":       "/downloads/complete",
				"web_ui_username": "admin",
				"web_ui_password": migQBittorrentPrefPass,
				"proxy_password":  migQBittorrentProxy,
			})
		case "/api/v2/torrents/categories":
			if r.Method != http.MethodGet || migrationCookieValue(r, "SID") != migQBittorrentSID {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"movies": map[string]any{"name": "movies", "savePath": "/downloads/movies"},
				"tv":     map[string]any{"name": "tv", "savePath": "/downloads/tv"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func migrationCookieValue(r *http.Request, name string) string {
	cookie, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return cookie.Value
}

func TestMigrationFullMultiAppAcceptance(t *testing.T) {
	f := newMigrationFixture(t)
	snapshots := f.captureAll(t)
	ids := migrationSnapshotIDs(snapshots)

	for app, snapshot := range snapshots {
		if snapshot.ID <= 0 || snapshot.SourceApp != app {
			t.Fatalf("snapshot %s = %+v", app, snapshot)
		}
	}
	if snapshots[migration.SourceRadarr].Summary.Movies != 3 || snapshots[migration.SourceRadarr].Summary.MovieFiles != 2 {
		t.Fatalf("Radarr snapshot summary = %+v", snapshots[migration.SourceRadarr].Summary)
	}
	if snapshots[migration.SourceSonarr].Summary.Shows != 2 || snapshots[migration.SourceSonarr].Summary.Episodes != 5 {
		t.Fatalf("Sonarr snapshot summary = %+v", snapshots[migration.SourceSonarr].Summary)
	}
	if snapshots[migration.SourceProwlarr].Summary.Indexers == 0 {
		t.Fatal("Prowlarr snapshot captured no indexers")
	}
	if snapshots[migration.SourceBazarr].Summary.SubtitleProfiles != 2 {
		t.Fatalf("Bazarr snapshot profiles = %+v", snapshots[migration.SourceBazarr].Summary)
	}

	// Missing-root warning: a preview with a bogus remap must disclose it.
	bogus := f.http.preview(ids, []migration.RootPathMapping{
		{OldRoot: "/media/movies", NewRoot: filepath.Join(t.TempDir(), "absent-movies")},
		{OldRoot: "/media/tv", NewRoot: filepath.Join(t.TempDir(), "absent-tv")},
	})
	foundMissingRoot := false
	for _, warning := range bogus.Warnings {
		if warning.Category == "root_folders" && warning.Code == "missing_path" {
			foundMissingRoot = true
		}
	}
	if !foundMissingRoot {
		t.Fatalf("preview did not warn about missing remapped roots: %+v", bogus.Warnings)
	}
	for _, root := range bogus.RootFolders {
		if root.Exists {
			t.Fatalf("bogus remapped root %q unexpectedly exists", root.TargetPath)
		}
	}

	preview := f.http.preview(ids, f.mappings())
	if len(preview.Indexers) == 0 || len(preview.SkippedIndexers) == 0 {
		t.Fatalf("preview indexers = %d skipped = %d", len(preview.Indexers), len(preview.SkippedIndexers))
	}
	seenKeys := map[string]bool{}
	mergedAcrossApps := false
	for _, indexer := range preview.Indexers {
		if seenKeys[indexer.Key] {
			t.Fatalf("preview duplicated indexer key %q", indexer.Key)
		}
		seenKeys[indexer.Key] = true
		if strings.Contains(strings.ToLower(indexer.Name), "1337x") && len(indexer.MergedFrom) >= 2 {
			mergedAcrossApps = true
		}
	}
	if !mergedAcrossApps {
		t.Fatalf("cross-app indexer deduplication did not report mergedFrom: %+v", preview.Indexers)
	}
	if len(preview.DownloadClients.Candidates) < 2 || len(preview.DownloadClients.Skipped) == 0 {
		t.Fatalf("download clients candidates=%+v skipped=%+v", preview.DownloadClients.Candidates, preview.DownloadClients.Skipped)
	}
	foundMappedRoot := false
	for _, root := range preview.RootFolders {
		if (root.TargetPath == f.movies || root.TargetPath == f.shows) && root.Exists {
			foundMappedRoot = true
		}
	}
	if !foundMappedRoot {
		t.Fatalf("preview did not remap roots to existing directories: %+v", preview.RootFolders)
	}
	if len(preview.OmittedItems) == 0 {
		t.Fatal("preview must disclose omitted items")
	}
	if len(preview.NeedsSecrets) == 0 {
		t.Fatal("preview must disclose secrets that need re-entry")
	}

	media := migrationWriteMedia(t, f)
	selection := migrationFullSelection(ids, f.mappings(), migrationQBittorrentKey(t, preview))
	batch := f.http.apply(selection)
	if batch.State != migration.BatchStateApplying {
		t.Fatalf("batch state after Phase 2A = %q, want applying", batch.State)
	}
	finished := f.http.driveBatch(batch.ID)
	if finished.State != migration.BatchStateCompleted {
		t.Fatalf("batch state = %q, want completed (summary %+v, items %+v)", finished.State, finished.Summary, finished.Items)
	}
	if len(finished.Items) != 5 {
		t.Fatalf("batch items = %d, want 5", len(finished.Items))
	}

	migrationAssertFilesUnchanged(t, media)

	// Titles registered in place, with Radarr/Sonarr quality and release group evidence.
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM movies WHERE has_file = 1`); n != 2 {
		t.Fatalf("movies with verified file = %d, want 2", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM movies WHERE tmdb_id = 693134 AND has_file = 0`); n != 1 {
		t.Fatalf("Dune must be imported without a file")
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM movies WHERE tmdb_id = 0`); n != 0 {
		t.Fatal("movie without TMDb ID must be omitted, never imported")
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM fulfillment_verified_media_files`); n != 6 {
		t.Fatalf("verified media files = %d, want 6", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM movie_quality_versions WHERE quality_id IN (11, 15) AND parsed_evidence LIKE '%FraMeSToR%'`); n != 1 {
		t.Fatal("Matrix Radarr v5 quality/release group was not persisted")
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM movie_quality_versions WHERE quality_id IN (11, 15) AND parsed_evidence LIKE '%EPSiLON%'`); n != 1 {
		t.Fatal("Interstellar Radarr v5 quality/release group was not persisted")
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM episode_quality_versions`); n != 4 {
		t.Fatalf("episode quality versions = %d, want 4", n)
	}
	for _, qualityID := range []int{9, 11, 15} {
		if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM episode_quality_versions WHERE quality_id = ?`, qualityID); n == 0 {
			t.Fatalf("missing Sonarr v4 episode quality id %d", qualityID)
		}
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM movies m JOIN fulfillment_intents i ON m.fulfillment_intent_id = i.id WHERE i.media_type = 'movie'`); n != 2 {
		t.Fatalf("movies linked to movie intents = %d, want 2", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM shows s JOIN fulfillment_intents i ON s.fulfillment_intent_id = i.id WHERE i.media_type = 'show'`); n != 0 {
		t.Fatalf("shows unexpectedly linked to intents = %d", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM fulfillment_intents WHERE media_type IN ('movie', 'show')`); n != 3 {
		t.Fatalf("migration intents = %d, want 3", n)
	}

	// Monitored movie/show/season/episode state.
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM movies WHERE tmdb_id IN (603, 157336, 693134) AND monitored = 1`); n != 3 {
		t.Fatalf("monitored movies = %d, want 3", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM shows WHERE tmdb_id IN (1396, 999001) AND monitored = 1`); n != 2 {
		t.Fatalf("monitored shows = %d, want 2", n)
	}
	if n := migrationCount(t, f.app, `
		SELECT COUNT(*) FROM seasons s JOIN shows sh ON s.show_id = sh.id
		WHERE sh.tmdb_id = 1396 AND s.season_number = 1 AND s.monitored = 1`); n != 1 {
		t.Fatal("Sonarr season 1 monitored flag was not preserved")
	}
	if n := migrationCount(t, f.app, `
		SELECT COUNT(*) FROM seasons s JOIN shows sh ON s.show_id = sh.id
		WHERE sh.tmdb_id = 1396 AND s.season_number = 2 AND s.monitored = 0`); n != 1 {
		t.Fatal("Sonarr season 2 unmonitored flag was not preserved")
	}
	if n := migrationCount(t, f.app, `
		SELECT COUNT(*) FROM episodes e JOIN shows sh ON e.show_id = sh.id
		WHERE sh.tmdb_id = 1396 AND e.season_number = 1 AND e.episode_number IN (1, 3) AND e.monitored = 1`); n != 2 {
		t.Fatal("Sonarr monitored episode flags were not preserved")
	}
	if n := migrationCount(t, f.app, `
		SELECT COUNT(*) FROM episodes e JOIN shows sh ON e.show_id = sh.id
		WHERE sh.tmdb_id = 1396 AND e.season_number = 1 AND e.episode_number = 2 AND e.monitored = 0`); n != 1 {
		t.Fatal("Sonarr unmonitored episode flag was not preserved")
	}

	// Config rows created accurately.
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM root_folders WHERE path IN (?, ?)`, f.movies, f.shows); n != 2 {
		t.Fatalf("root folders = %d, want 2", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM custom_formats WHERE name IN ('Remux Tier 01', 'HDR10', 'Season Pack Bonus', 'NTb Group')`); n != 4 {
		t.Fatalf("migrated custom formats = %d, want 4", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM quality_profiles WHERE name IN ('Remux-2160p', 'Remux TV')`); n != 2 {
		t.Fatalf("migrated quality profiles = %d, want 2", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM quality_profiles WHERE name = 'Remux-2160p' AND min_format_score = 100 AND format_items LIKE '%Remux Tier 01%'`); n != 1 {
		t.Fatal("Radarr quality profile custom-format scores were not persisted")
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM quality_profiles WHERE name = 'Remux TV' AND format_items LIKE '%NTb Group%'`); n != 1 {
		t.Fatal("Sonarr quality profile custom-format scores were not persisted")
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM import_exclusions`); n != 2 {
		t.Fatalf("import exclusions = %d, want 2", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM import_lists`); n == 0 {
		t.Fatal("import lists were not migrated")
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM fulfillment_release_blacklists WHERE originating_attempt_id IS NULL`); n != 2 {
		t.Fatalf("migrated torrent blocklist rows with NULL attempt = %d, want 2", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM remote_path_mappings`); n != 2 {
		t.Fatalf("remote path mappings = %d, want 2", n)
	}

	// Indexers are deduplicated across apps, added paused and credential-free.
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM indexer_configurations WHERE name LIKE '1337x%'`); n != 1 {
		t.Fatalf("1337x indexers = %d, want 1 after cross-app dedup", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM indexer_configurations WHERE enabled = 0 AND api_key = '' AND cookie = ''`); n < 4 {
		t.Fatalf("paused credential-free indexers = %d, want >= 4", n)
	}
	// Exactly one download client is configured, always paused.
	var clientType, clientHost string
	var clientEnabled bool
	if err := f.app.DB.DB.QueryRow(`SELECT client_type, host, enabled FROM qbittorrent_connection WHERE id = 1`).Scan(&clientType, &clientHost, &clientEnabled); err != nil {
		t.Fatalf("read download client: %v", err)
	}
	if clientType != "qbittorrent" || !strings.Contains(clientHost, "qbittorrent") || clientEnabled {
		t.Fatalf("download client = %q %q enabled=%v, want paused qbittorrent", clientType, clientHost, clientEnabled)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM qbittorrent_connection`); n != 1 {
		t.Fatalf("download clients = %d, want 1", n)
	}

	// Notifications are stored disabled with their event flags intact.
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM notifications WHERE enabled = 0`); n == 0 {
		t.Fatal("migrated notifications must be added disabled")
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM notifications WHERE enabled = 0 AND on_grab = 1 AND on_import = 1`); n == 0 {
		t.Fatal("notification event toggles were not preserved")
	}

	// Bazarr subtitle profiles and per-title assignments.
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM subtitle_profiles WHERE name IN ('English + Spanish HI', 'Any Cutoff Brazilian')`); n != 2 {
		t.Fatalf("subtitle profiles = %d, want 2", n)
	}
	if n := migrationCount(t, f.app, `
		SELECT COUNT(*) FROM subtitle_profile_assignments a
		JOIN movies m ON a.owner_kind = 'movie' AND a.owner_id = m.id
		WHERE m.tmdb_id = 603`); n != 1 {
		t.Fatal("Bazarr movie subtitle assignment was not attached")
	}
	if n := migrationCount(t, f.app, `
		SELECT COUNT(*) FROM subtitle_profile_assignments a
		JOIN shows s ON a.owner_kind = 'show' AND a.owner_id = s.id
		WHERE s.tmdb_id = 1396`); n != 1 {
		t.Fatal("Bazarr show subtitle assignment was not attached")
	}

	// Naming is normalized to a valid ArrGo config with release-group tokens kept.
	var namingJSON string
	if err := f.app.DB.DB.QueryRow(`SELECT value FROM settings WHERE key = ?`, naming.SettingsKey).Scan(&namingJSON); err != nil {
		t.Fatalf("read naming config: %v", err)
	}
	var config naming.Config
	if err := json.Unmarshal([]byte(namingJSON), &config); err != nil {
		t.Fatalf("decode naming config: %v", err)
	}
	if errs := config.Validate(); errs != nil {
		t.Fatalf("normalized naming config is invalid: %v", errs)
	}
	if !strings.Contains(config.MovieFile, "Release Group") || !strings.Contains(config.StandardEpisode, "Release Group") {
		t.Fatalf("release group token was lost from naming config: %+v", config)
	}
	if strings.Contains(config.MovieFile, "Custom Formats") || strings.Contains(config.StandardEpisode, "Custom Formats") {
		t.Fatalf("unsupported custom-format token was not stripped: %+v", config)
	}

	migrationAssertNoSecrets(t, f.app, f.http.bodies)
}

func TestMigrationIdempotentReapply(t *testing.T) {
	f := newMigrationFixture(t)
	snapshots := f.captureAll(t)
	ids := migrationSnapshotIDs(snapshots)
	preview := f.http.preview(ids, f.mappings())
	selection := migrationFullSelection(ids, f.mappings(), migrationQBittorrentKey(t, preview))

	first := f.http.driveBatch(f.http.apply(selection).ID)
	if first.State != migration.BatchStateCompleted {
		t.Fatalf("first batch state = %q", first.State)
	}
	afterFirst := migrationFamilyCounts(t, f.app)

	second := f.http.driveBatch(f.http.apply(selection).ID)
	if second.State != migration.BatchStateCompleted {
		t.Fatalf("second batch state = %q", second.State)
	}
	migrationAssertCountsEqual(t, migrationFamilyCounts(t, f.app), afterFirst, "re-applying the same snapshot")

	fresh := f.captureAll(t)
	freshIDs := migrationSnapshotIDs(fresh)
	freshPreview := f.http.preview(freshIDs, f.mappings())
	freshSelection := migrationFullSelection(freshIDs, f.mappings(), migrationQBittorrentKey(t, freshPreview))
	third := f.http.driveBatch(f.http.apply(freshSelection).ID)
	if third.State != migration.BatchStateCompleted {
		t.Fatalf("third batch state = %q", third.State)
	}
	migrationAssertCountsEqual(t, migrationFamilyCounts(t, f.app), afterFirst, "applying a fresh re-capture")

	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM movies`); n != 3 {
		t.Fatalf("movies after re-runs = %d, want 3", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM shows`); n != 2 {
		t.Fatalf("shows after re-runs = %d, want 2", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM migration_batches`); n != 3 {
		t.Fatalf("batches = %d, want 3", n)
	}
}

func TestMigrationUndoRestoresCleanBatch(t *testing.T) {
	f := newMigrationFixture(t)
	snapshots := f.captureAll(t)
	ids := migrationSnapshotIDs(snapshots)
	preview := f.http.preview(ids, f.mappings())
	// Pre-seed the singletons so undo must restore their previous values rather
	// than merely delete rows the batch created.
	previousNaming, err := json.Marshal(naming.Default())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.DB.DB.Exec(
		`INSERT INTO settings (key, value, created_at, updated_at) VALUES (?, ?, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		naming.SettingsKey, string(previousNaming)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.DB.DB.Exec(
		`INSERT INTO qbittorrent_connection (id, client_type, host, username, enabled, updated_at)
		 VALUES (1, 'transmission', '', '', 0, '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	before := migrationFamilyCounts(t, f.app)

	batch := f.http.driveBatch(f.http.apply(migrationFullSelection(ids, f.mappings(), migrationQBittorrentKey(t, preview))).ID)
	if batch.State != migration.BatchStateCompleted {
		t.Fatalf("batch state = %q", batch.State)
	}
	if migrationCount(t, f.app, `SELECT COUNT(*) FROM movies`) == before["movies"] {
		t.Fatal("apply did not import titles")
	}

	report := f.http.undo(batch.ID)
	if report.TotalRemoved == 0 || report.TotalRestored < 2 {
		t.Fatalf("clean undo report = %+v, want removals and singleton restores", report)
	}
	// Migration intents are durable domain records shared with later imports;
	// undo intentionally leaves them in place.
	after := migrationFamilyCounts(t, f.app)
	delete(before, "fulfillment_intents")
	delete(after, "fulfillment_intents")
	migrationAssertCountsEqual(t, after, before, "clean undo")
	if got := migrationString(t, f.app, `SELECT value FROM settings WHERE key = ?`, naming.SettingsKey); got != string(previousNaming) {
		t.Fatalf("undo did not restore the previous naming config: %s", got)
	}
	var clientType, clientHost string
	var clientEnabled bool
	if err := f.app.DB.DB.QueryRow(`SELECT client_type, host, enabled FROM qbittorrent_connection WHERE id = 1`).
		Scan(&clientType, &clientHost, &clientEnabled); err != nil {
		t.Fatalf("read restored download client: %v", err)
	}
	if clientType != "transmission" || clientHost != "" || clientEnabled {
		t.Fatalf("undo did not restore the previous download client: %q %q enabled=%v", clientType, clientHost, clientEnabled)
	}
	undone := f.http.getBatch(batch.ID)
	if undone.State != migration.BatchStateUndone || undone.CanUndo {
		t.Fatalf("undone batch = %+v", undone)
	}
}

func TestMigrationUndoKeepsEditedRows(t *testing.T) {
	f := newMigrationFixture(t)
	snapshots := f.captureAll(t)
	ids := migrationSnapshotIDs(snapshots)
	preview := f.http.preview(ids, f.mappings())
	batch := f.http.driveBatch(f.http.apply(migrationFullSelection(ids, f.mappings(), migrationQBittorrentKey(t, preview))).ID)

	profileID := migrationID(t, f.app, `SELECT id FROM quality_profiles WHERE name = 'Remux TV'`)
	indexerID := migrationID(t, f.app, `SELECT id FROM indexer_configurations WHERE name = 'Nyaa Direct'`)
	if _, err := f.app.DB.DB.Exec(`UPDATE quality_profiles SET cutoff = cutoff + 1 WHERE id = ?`, profileID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.DB.DB.Exec(`UPDATE indexer_configurations SET name = 'Nyaa Direct (edited)' WHERE id = ?`, indexerID); err != nil {
		t.Fatal(err)
	}
	indexersBefore := migrationCount(t, f.app, `SELECT COUNT(*) FROM indexer_configurations`)

	report := f.http.undo(batch.ID)
	if report.TotalKeptModified < 2 {
		t.Fatalf("undo report keptModified = %d, want >= 2: %+v", report.TotalKeptModified, report.ByEntity)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM quality_profiles WHERE id = ?`, profileID); n != 1 {
		t.Fatal("undo deleted a quality profile modified after import")
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM indexer_configurations WHERE id = ? AND name = 'Nyaa Direct (edited)'`, indexerID); n != 1 {
		t.Fatal("undo deleted an indexer modified after import")
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM indexer_configurations`); n >= indexersBefore {
		t.Fatalf("undo did not remove untouched indexers: before=%d after=%d", indexersBefore, n)
	}
}

func TestMigrationUndoProtectsVerifiedMedia(t *testing.T) {
	f := newMigrationFixture(t)
	snapshots := f.captureAll(t)
	ids := migrationSnapshotIDs(snapshots)
	preview := f.http.preview(ids, f.mappings())
	media := migrationWriteMedia(t, f)
	batch := f.http.driveBatch(f.http.apply(migrationFullSelection(ids, f.mappings(), migrationQBittorrentKey(t, preview))).ID)
	if batch.State != migration.BatchStateCompleted {
		t.Fatalf("batch state = %q", batch.State)
	}
	verifiedBefore := migrationCount(t, f.app, `SELECT COUNT(*) FROM fulfillment_verified_media_files`)

	report := f.http.undo(batch.ID)
	if report.TotalKeptProtected < 4 {
		t.Fatalf("undo kept protected media = %d, want >= 4: %+v", report.TotalKeptProtected, report.ByEntity)
	}
	if report.TotalKeptInUse == 0 {
		t.Fatalf("undo must keep profiles/roots/formats referenced by protected titles: %+v", report.ByEntity)
	}
	migrationAssertFilesUnchanged(t, media)
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM fulfillment_verified_media_files`); n != verifiedBefore {
		t.Fatalf("verified media files changed by undo: %d -> %d", verifiedBefore, n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM movies WHERE has_file = 1`); n != 2 {
		t.Fatalf("movies owning verified files after undo = %d, want 2", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM shows`); n != 2 {
		t.Fatalf("shows owning verified files after undo = %d, want 2", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM movies`); n != 2 {
		t.Fatalf("movies after undo = %d, want the 2 with verified media (Dune removed)", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM quality_profiles WHERE name IN ('Remux-2160p', 'Remux TV')`); n != 2 {
		t.Fatal("undo removed quality profiles still in use by protected media")
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM custom_formats WHERE name IN ('Remux Tier 01', 'NTb Group')`); n != 2 {
		t.Fatal("undo removed custom formats still referenced by kept quality profiles")
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM root_folders WHERE path IN (?, ?)`, f.movies, f.shows); n != 2 {
		t.Fatal("undo removed root folders still in use by protected media")
	}
	undone := f.http.getBatch(batch.ID)
	if undone.State != migration.BatchStateUndone {
		t.Fatalf("batch state after protected undo = %q", undone.State)
	}
}

func TestMigrationPhase2AFailureIsAtomic(t *testing.T) {
	f := newMigrationFixture(t)
	snapshots := f.captureAll(t)
	ids := migrationSnapshotIDs(snapshots)
	preview := f.http.preview(ids, f.mappings())
	before := migrationFamilyCounts(t, f.app)
	selection := migrationFullSelection(ids, f.mappings(), migrationQBittorrentKey(t, preview))

	if _, err := f.app.DB.DB.Exec(`
		CREATE TRIGGER migration_fail_notifications
		BEFORE INSERT ON notifications
		BEGIN SELECT RAISE(ABORT, 'injected mid-Phase-2A failure'); END`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	payload, err := json.Marshal(selection)
	if err != nil {
		t.Fatal(err)
	}
	code, body := f.http.request(http.MethodPost, "/api/admin/migration/apply", payload, "application/json")
	if code == http.StatusAccepted {
		t.Fatalf("apply unexpectedly succeeded during injected Phase 2A failure: %s", body)
	}
	if code != http.StatusInternalServerError {
		t.Fatalf("apply failure status = %d, want 500: %s", code, body)
	}
	if _, err := f.app.DB.DB.Exec(`DROP TRIGGER migration_fail_notifications`); err != nil {
		t.Fatalf("drop failure trigger: %v", err)
	}

	migrationAssertCountsEqual(t, migrationFamilyCounts(t, f.app), before, "rolled back Phase 2A")
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM migration_batches`); n != 0 {
		t.Fatalf("rolled back batch rows = %d, want 0", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM custom_formats WHERE name IN ('Remux Tier 01', 'HDR10', 'Season Pack Bonus', 'NTb Group')`); n != 0 {
		t.Fatalf("half-imported custom formats = %d, want 0", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM quality_profiles WHERE name IN ('Remux-2160p', 'Remux TV')`); n != 0 {
		t.Fatalf("half-imported quality profiles = %d, want 0", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM fulfillment_work_items WHERE kind = ?`, "migration.apply"); n != 0 {
		t.Fatalf("orphaned migration work items = %d, want 0", n)
	}
}

func TestMigrationPhase2BRestartResumesWithoutDuplicates(t *testing.T) {
	f := newMigrationFixture(t)
	snapshots := f.captureAll(t)
	ids := migrationSnapshotIDs(snapshots)
	preview := f.http.preview(ids, f.mappings())
	batch := f.http.apply(migrationFullSelection(ids, f.mappings(), migrationQBittorrentKey(t, preview)))

	if _, err := f.app.DB.DB.Exec(`
		CREATE TRIGGER migration_fail_second_item
		BEFORE UPDATE ON migration_batch_items
		WHEN NEW.item_key = 'tmdb:157336'
		BEGIN SELECT RAISE(ABORT, 'injected partial Phase 2B failure'); END`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	if _, err := f.app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatalf("first phase 2B pass: %v", err)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM migration_batch_items WHERE batch_id = ? AND state = 'imported'`, batch.ID); n < 1 {
		t.Fatalf("expected partial Phase 2B progress, imported items = %d", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM migration_batch_items WHERE batch_id = ? AND state = 'pending'`, batch.ID); n == 0 {
		t.Fatal("expected pending items before restart")
	}
	if state := migrationString(t, f.app, `SELECT state FROM migration_batches WHERE id = ?`, batch.ID); state != "applying" {
		t.Fatalf("batch state after interrupted Phase 2B = %q, want applying", state)
	}
	if _, err := f.app.DB.DB.Exec(`DROP TRIGGER migration_fail_second_item`); err != nil {
		t.Fatalf("drop failure trigger: %v", err)
	}

	f.app.Restart(t)
	f.app.Clock.Advance(10 * time.Minute)
	resumed := f.http.driveBatch(batch.ID)
	if resumed.State != migration.BatchStateCompleted {
		t.Fatalf("resumed batch state = %q, want completed (items %+v)", resumed.State, resumed.Items)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM movies`); n != 3 {
		t.Fatalf("movies after resume = %d, want 3", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM shows`); n != 2 {
		t.Fatalf("shows after resume = %d, want 2", n)
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM migration_batch_items WHERE batch_id = ? AND state = 'pending'`, batch.ID); n != 0 {
		t.Fatalf("pending items after resume = %d, want 0", n)
	}
}

func TestMigrationZipSecurityAndSecretRedaction(t *testing.T) {
	f := newMigrationFixture(t)

	sqliteBytes := migrationSQLiteFixtureBytes(t, "../../internal/migration/testdata/radarr_v5.sql")

	traversal := migrationZip(t, map[string][]byte{"../evil.db": sqliteBytes})
	symlink := migrationSymlinkZip(t, "radarr.db", sqliteBytes)
	bomb := migrationZip(t, map[string][]byte{"radarr.db": make([]byte, 20<<20)})
	corrupt := migrationZip(t, map[string][]byte{"radarr.db": []byte("this is not a SQLite database")})

	cases := []struct {
		name    string
		archive []byte
	}{
		{"traversal", traversal},
		{"symlink", symlink},
		{"zip bomb", bomb},
		{"corrupt SQLite", corrupt},
	}
	for _, tc := range cases {
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)
		if err := writer.WriteField("sourceApp", "radarr"); err != nil {
			t.Fatal(err)
		}
		part, err := writer.CreateFormFile("file", "backup.zip")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(tc.archive); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		code, body := f.http.request(http.MethodPost, "/api/admin/migration/snapshots/archive", buf.Bytes(), writer.FormDataContentType())
		if code != http.StatusBadRequest {
			t.Fatalf("%s upload status = %d, want 400: %s", tc.name, code, body)
		}
	}
	if n := migrationCount(t, f.app, `SELECT COUNT(*) FROM migration_snapshots`); n != 0 {
		t.Fatalf("rejected archives created %d snapshots", n)
	}

	// The full capture path still stores zero secrets, including live credentials.
	f.captureAll(t)
	migrationAssertNoSecrets(t, f.app, f.http.bodies)
}

func migrationSQLiteFixtureBytes(t *testing.T, fixturePath string) []byte {
	t.Helper()
	sqlBytes, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read fixture %s: %v", fixturePath, err)
	}
	dbPath := filepath.Join(t.TempDir(), "fixture.db")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("open fixture SQLite: %v", err)
	}
	if _, err := db.Exec(string(sqlBytes)); err != nil {
		_ = db.Close()
		t.Fatalf("exec fixture SQL: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close fixture SQLite: %v", err)
	}
	data, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read fixture SQLite: %v", err)
	}
	return data
}

func migrationSymlinkZip(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	header := &zip.FileHeader{Name: name, Method: zip.Store}
	header.SetMode(os.ModeSymlink | 0o777)
	entry, err := writer.CreateHeader(header)
	if err != nil {
		t.Fatalf("create symlink zip entry: %v", err)
	}
	if _, err := entry.Write(content); err != nil {
		t.Fatalf("write symlink zip entry: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close symlink zip: %v", err)
	}
	return buf.Bytes()
}

func TestMigrationOmittedItemsDisclosure(t *testing.T) {
	f := newMigrationFixture(t)
	snapshots := f.captureAll(t)
	preview := f.http.preview(migrationSnapshotIDs(snapshots), f.mappings())

	categories := map[string]int{}
	for _, item := range preview.OmittedItems {
		categories[strings.ToLower(item.Category)] += item.Count
	}
	for _, want := range []string{"tags", "delay", "release", "history"} {
		found := false
		for category := range categories {
			if strings.Contains(category, want) {
				found = true
			}
		}
		if !found {
			t.Fatalf("omitted items do not disclose %q: %+v", want, preview.OmittedItems)
		}
	}
}
