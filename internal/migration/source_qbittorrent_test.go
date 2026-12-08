package migration

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestQBittorrentReadLiveEphemeralCookieAndNoWrites(t *testing.T) {
	const (
		sentinelLoginPass  = "QBIT_LIVE_LOGIN_PASS_SENTINEL_111"
		sentinelSIDCookie  = "QBIT_EPHEMERAL_SID_COOKIE_SENTINEL_222"
		sentinelProxyPass  = "QBIT_PROXY_PASSWORD_SENTINEL_333"
		sentinelPBKDF2Hash = "@ByteArray(SALT_SENTINEL:HASH_SENTINEL_444)"
	)

	var seenRequests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenRequests = append(seenRequests, r.Method+" "+r.URL.Path)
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
			if r.FormValue("username") != "admin" || r.FormValue("password") != sentinelLoginPass {
				_, _ = w.Write([]byte("Fails."))
				return
			}
			http.SetCookie(w, &http.Cookie{
				Name:  "SID",
				Value: sentinelSIDCookie,
				Path:  "/",
			})
			_, _ = w.Write([]byte("Ok."))
		case "/api/v2/app/version":
			if r.Method != http.MethodGet || qbitTestCookieValue(r, "SID") != sentinelSIDCookie {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte("v4.6.5"))
		case "/api/v2/app/preferences":
			if r.Method != http.MethodGet || qbitTestCookieValue(r, "SID") != sentinelSIDCookie {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"save_path":       "/downloads/complete",
				"web_ui_username": "admin",
				"web_ui_password": sentinelPBKDF2Hash,
				"proxy_password":  sentinelProxyPass,
			})
		case "/api/v2/torrents/categories":
			if r.Method != http.MethodGet || qbitTestCookieValue(r, "SID") != sentinelSIDCookie {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tv":     map[string]any{"name": "tv", "savePath": "/downloads/tv"},
				"movies": map[string]any{"name": "movies", "savePath": "/downloads/movies"},
			})
		default:
			http.Error(w, "unexpected endpoint "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	baseClient := srv.Client()
	if baseClient.Jar != nil {
		t.Fatal("expected test client jar to start nil")
	}

	reader := NewQBittorrentReader(baseClient)
	payload, err := reader.ReadLive(context.Background(), LiveSourceRequest{
		SourceApp: SourceQBittorrent,
		URL:       srv.URL,
		Username:  "admin",
		Password:  sentinelLoginPass,
	})
	if err != nil {
		t.Fatalf("ReadLive failed: %v", err)
	}

	// Verify caller http.Client was never mutated with a cookie jar.
	if baseClient.Jar != nil {
		t.Fatal("ReadLive must not attach an ephemeral cookie jar to the shared http.Client")
	}

	// Verify exact endpoints called and zero write endpoints.
	wantReqs := []string{
		"POST /api/v2/auth/login",
		"GET /api/v2/app/version",
		"GET /api/v2/app/preferences",
		"GET /api/v2/torrents/categories",
	}
	if !slices.Equal(seenRequests, wantReqs) {
		t.Fatalf("requests = %v, want %v", seenRequests, wantReqs)
	}

	// Verify subsequent call with wrong password fails (no leftover cookie reuse).
	_, err = reader.ReadLive(context.Background(), LiveSourceRequest{
		SourceApp: SourceQBittorrent,
		URL:       srv.URL,
		Username:  "admin",
		Password:  "WRONG_PASSWORD_SENTINEL",
	})
	if err == nil {
		t.Fatal("expected login failure on wrong password")
	}
	if strings.Contains(err.Error(), "WRONG_PASSWORD_SENTINEL") {
		t.Fatalf("error echoed password: %v", err)
	}

	// Verify zero sentinel secrets anywhere in payload or summary.
	sentinels := []string{sentinelLoginPass, sentinelSIDCookie, sentinelProxyPass, sentinelPBKDF2Hash}
	if err := AssertNoSecrets(payload, sentinels...); err != nil {
		t.Fatalf("qBittorrent live payload leaked secret: %v", err)
	}
	if err := AssertNoSecrets(payload.Summarize(), sentinels...); err != nil {
		t.Fatalf("qBittorrent live summary leaked secret: %v", err)
	}

	if payload.SourceApp != SourceQBittorrent || payload.SourceVersion != "v4.6.5" {
		t.Fatalf("unexpected source metadata: app=%q version=%q", payload.SourceApp, payload.SourceVersion)
	}
	if len(payload.DownloadClients) != 1 {
		t.Fatalf("len(DownloadClients) = %d, want 1", len(payload.DownloadClients))
	}
	dc := payload.DownloadClients[0]
	if dc.ClientType != "qbittorrent" || dc.Enabled || dc.Username != "admin" || dc.SavePath != "/downloads/complete" || dc.Category != "movies" {
		t.Fatalf("unexpected download client record: %+v", dc)
	}
	if !slices.Equal(dc.NeedsSecrets, []string{"password"}) {
		t.Errorf("NeedsSecrets = %v, want [password]", dc.NeedsSecrets)
	}
	if len(payload.NeedsSecrets) != 1 || payload.NeedsSecrets[0].SettingsPath != SettingsPathConnections {
		t.Fatalf("unexpected SecretHints: %+v", payload.NeedsSecrets)
	}
}

func TestQBittorrentReadArchiveAndDedup(t *testing.T) {
	const (
		sentinelPBKDF2    = "@ByteArray(PBKDF2_SALT_SENTINEL:PBKDF2_HASH_SENTINEL_999)"
		sentinelCookie    = "QBIT_ARCHIVE_COOKIE_SENTINEL_888"
		sentinelProxyPass = "QBIT_ARCHIVE_PROXY_PASS_SENTINEL_777"
		sentinelRSSCookie = "QBIT_RSS_COOKIE_SENTINEL_666"
	)

	confINI := `
[LegalNotice]
Accepted=true

[Preferences]
Downloads\SavePath=/mnt/downloads
WebUI\Address=qbit.internal
WebUI\Port=8443
WebUI\HTTPS\Enabled=true
WebUI\Username=qbitadmin
WebUI\Password_PBKDF2="` + sentinelPBKDF2 + `"
WebUI\AuthSubnetWhitelistEnabled=false
Connection\Proxy\Password=` + sentinelProxyPass + `
WebUI\Cookie=` + sentinelCookie + `
RSS\Cookie=` + sentinelRSSCookie + `
`

	catsJSON := `{
  "movies": {"save_path": "/mnt/downloads/movies"},
  "tv": {"save_path": "/mnt/downloads/tv"}
}`

	zipBuf := qbitTestBuildZip(t, map[string][]byte{
		"qBittorrent/qBittorrent.conf": []byte(confINI),
		"qBittorrent/categories.json":  []byte(catsJSON),
	})

	extracted, err := ExtractSafeArchive(t.TempDir(), bytes.NewReader(zipBuf))
	if err != nil {
		t.Fatalf("ExtractSafeArchive failed: %v", err)
	}
	defer extracted.Cleanup()

	reader := NewQBittorrentReader(nil)
	payload, err := reader.ReadArchive(context.Background(), extracted.Dir)
	if err != nil {
		t.Fatalf("ReadArchive failed: %v", err)
	}

	sentinels := []string{sentinelPBKDF2, sentinelCookie, sentinelProxyPass, sentinelRSSCookie}
	if err := AssertNoSecrets(payload, sentinels...); err != nil {
		t.Fatalf("qBittorrent archive payload leaked secret: %v", err)
	}
	if err := AssertNoSecrets(payload.Summarize(), sentinels...); err != nil {
		t.Fatalf("qBittorrent archive summary leaked secret: %v", err)
	}

	if len(payload.DownloadClients) != 1 {
		t.Fatalf("len(DownloadClients) = %d, want 1", len(payload.DownloadClients))
	}
	dc := payload.DownloadClients[0]
	if dc.Host != "https://qbit.internal:8443" || dc.Username != "qbitadmin" || dc.SavePath != "/mnt/downloads" || dc.Category != "movies" || dc.Enabled {
		t.Fatalf("unexpected archive download client: %+v", dc)
	}
	if !slices.Equal(dc.NeedsSecrets, []string{"password"}) {
		t.Errorf("NeedsSecrets = %v, want [password]", dc.NeedsSecrets)
	}
	if len(payload.NeedsSecrets) != 1 || payload.NeedsSecrets[0].SettingsPath != SettingsPathConnections {
		t.Fatalf("unexpected SecretHints: %+v", payload.NeedsSecrets)
	}

	// Verify compatibility with DeduplicateDownloadClients across Radarr + qBittorrent.
	radarrClient := DownloadClientRecord{
		SourceApp:    SourceRadarr,
		Name:         "qBit Radarr",
		ClientType:   "QBittorrent",
		Protocol:     "torrent",
		Host:         "HTTPS://QBIT.INTERNAL:8443/",
		Username:     "qbitadmin",
		Category:     "radarr",
		Enabled:      false,
		NeedsSecrets: []string{"password"},
	}
	deduped, skipped := DeduplicateDownloadClients([]DownloadClientRecord{radarrClient, dc})
	if len(skipped) != 0 || len(deduped) != 1 {
		t.Fatalf("expected 1 merged client and 0 skipped, got deduped=%+v skipped=%+v", deduped, skipped)
	}
	merged := deduped[0]
	if merged.SavePath != "/mnt/downloads" || merged.Key != "qbittorrent|https://qbit.internal:8443" || merged.Enabled {
		t.Fatalf("unexpected merged qBittorrent client: %+v", merged)
	}
	if !slices.Equal(merged.MergedFrom, []string{"qbittorrent:qBittorrent", "radarr:qBit Radarr"}) {
		t.Errorf("MergedFrom = %v", merged.MergedFrom)
	}
}

func TestQBittorrentReadArchiveWildcardBindWarning(t *testing.T) {
	confINI := `
[Preferences]
WebUI\Address=*
WebUI\Port=8080
WebUI\Username=admin
WebUI\Password_PBKDF2="@ByteArray(WILDCARD_SECRET_SENTINEL)"

[BitTorrent]
Session\DefaultSavePath=/data/torrents
`
	zipBuf := qbitTestBuildZip(t, map[string][]byte{
		"qBittorrent.conf": []byte(confINI),
	})
	extracted, err := ExtractSafeArchive(t.TempDir(), bytes.NewReader(zipBuf))
	if err != nil {
		t.Fatalf("ExtractSafeArchive failed: %v", err)
	}
	defer extracted.Cleanup()

	payload, err := NewQBittorrentReader(nil).ReadArchive(context.Background(), extracted.Dir)
	if err != nil {
		t.Fatalf("ReadArchive failed: %v", err)
	}
	if err := AssertNoSecrets(payload, "WILDCARD_SECRET_SENTINEL"); err != nil {
		t.Fatalf("secret leaked: %v", err)
	}
	if payload.DownloadClients[0].Host != "http://localhost:8080" || payload.DownloadClients[0].SavePath != "/data/torrents" {
		t.Fatalf("unexpected client: %+v", payload.DownloadClients[0])
	}
	if len(payload.Warnings) != 1 || payload.Warnings[0].Code != "wildcard_bind_address" {
		t.Fatalf("expected wildcard_bind_address warning, got %+v", payload.Warnings)
	}
}

func qbitTestCookieValue(r *http.Request, name string) string {
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

func qbitTestBuildZip(t *testing.T, files map[string][]byte) []byte {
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
