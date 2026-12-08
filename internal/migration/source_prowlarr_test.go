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
)

func TestProwlarrReadLiveAndDedup(t *testing.T) {
	const (
		sentinelAPIKey      = "PROWLARR_LIVE_API_KEY_SENTINEL_111"
		sentinelTorznabKey  = "TORZNAB_INDEXER_KEY_SENTINEL_222"
		sentinelCookie      = "TRACKER_COOKIE_SENTINEL_333"
		sentinelClientPass  = "QBIT_CLIENT_PASS_SENTINEL_444"
		sentinelDiscordHook = "https://discord.com/api/webhooks/12345/DISCORD_SECRET_SENTINEL_555"
		sentinelAppriseURL  = "discord://99999/APPRISE_SECRET_SENTINEL_666"
		sentinelEmailPass   = "SMTP_EMAIL_PASS_SENTINEL_777"
	)

	var seenMethods []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMethods = append(seenMethods, r.Method+" "+r.URL.Path)
		if r.Method != http.MethodGet {
			http.Error(w, "only GET allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("X-Api-Key") != sentinelAPIKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/system/status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": "1.24.3.4754",
			})
		case "/api/v1/indexer":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":             1,
					"name":           "MyTorznab",
					"implementation": "Torznab",
					"configContract": "TorznabSettings",
					"protocol":       "torrent",
					"enable":         true,
					"tags":           []int{1, 2},
					"fields": []map[string]any{
						{"name": "baseUrl", "value": "https://torznab.example.org/api?apikey=" + sentinelTorznabKey},
						{"name": "apiKey", "value": sentinelTorznabKey},
						{"name": "categories", "value": []int{2000, 5000}},
					},
				},
				{
					"id":             2,
					"name":           "BitSearch",
					"implementation": "Cardigann",
					"definitionName": "bitsearch",
					"protocol":       "torrent",
					"enable":         true,
					"fields": []map[string]any{
						{"name": "baseUrl", "value": "https://bitsearch.eu/"},
					},
					"capabilities": map[string]any{
						"categories": []map[string]any{{"id": 2000, "name": "Movies"}},
					},
				},
				{
					"id":             3,
					"name":           "Nyaa.si",
					"implementation": "Cardigann",
					"definitionName": "nyaasi",
					"protocol":       "torrent",
					"enable":         true,
					"fields":         []map[string]any{},
				},
				{
					"id":             4,
					"name":           "EZTV",
					"implementation": "Cardigann",
					"definitionName": "eztv",
					"protocol":       "torrent",
					"enable":         true,
					"fields":         []map[string]any{},
				},
				{
					"id":             5,
					"name":           "TorrentDownload",
					"implementation": "Cardigann",
					"definitionName": "torrentdownload",
					"protocol":       "torrent",
					"enable":         true,
					"fields":         []map[string]any{},
				},
				{
					"id":             6,
					"name":           "1337x",
					"implementation": "Cardigann",
					"definitionName": "1337x",
					"protocol":       "torrent",
					"enable":         true,
					"fields": []map[string]any{
						{"name": "cookie", "value": sentinelCookie},
					},
					"capabilities": map[string]any{
						"categories": []map[string]any{
							{"id": 2000, "name": "Movies"},
							{"id": 5000, "name": "TV"},
						},
					},
				},
				{
					"id":             7,
					"name":           "NZBgeek",
					"implementation": "Newznab",
					"configContract": "NewznabSettings",
					"protocol":       "usenet",
					"enable":         true,
					"fields": []map[string]any{
						{"name": "baseUrl", "value": "https://api.nzbgeek.info"},
						{"name": "apiKey", "value": sentinelTorznabKey},
					},
				},
			})
		case "/api/v1/downloadclient":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":             10,
					"name":           "qBittorrent Main",
					"implementation": "QBittorrent",
					"protocol":       "torrent",
					"enable":         true,
					"fields": []map[string]any{
						{"name": "host", "value": "qbittorrent.local"},
						{"name": "port", "value": 8080},
						{"name": "useSsl", "value": false},
						{"name": "username", "value": "admin"},
						{"name": "password", "value": sentinelClientPass},
						{"name": "category", "value": "prowlarr"},
					},
				},
				{
					"id":             11,
					"name":           "SABnzbd",
					"implementation": "Sabnzbd",
					"protocol":       "usenet",
					"enable":         true,
					"fields": []map[string]any{
						{"name": "host", "value": "sab.local"},
						{"name": "apiKey", "value": sentinelClientPass},
					},
				},
			})
		case "/api/v1/notification":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":                    20,
					"name":                  "Ops Discord",
					"implementation":        "Discord",
					"onGrab":                true,
					"onHealthIssue":         true,
					"includeHealthWarnings": true,
					"fields": []map[string]any{
						{"name": "webHookUrl", "value": sentinelDiscordHook},
						{"name": "username", "value": "ProwlarrBot"},
						{"name": "avatar", "value": "https://example.org/icon.png"},
					},
				},
				{
					"id":             21,
					"name":           "Apprise Alerts",
					"implementation": "Apprise",
					"onHealthIssue":  true,
					"fields": []map[string]any{
						{"name": "serverUrl", "value": "https://apprise.local"},
						{"name": "configurationKey", "value": "prowlarr"},
						{"name": "statelessUrls", "value": sentinelAppriseURL},
						{"name": "tags", "value": "ops"},
					},
				},
				{
					"id":             22,
					"name":           "SMTP Mail",
					"implementation": "Email",
					"onHealthIssue":  true,
					"fields": []map[string]any{
						{"name": "password", "value": sentinelEmailPass},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	reader := NewProwlarrReader(srv.Client())
	payload, err := reader.ReadLive(context.Background(), LiveSourceRequest{
		SourceApp: SourceProwlarr,
		URL:       srv.URL,
		APIKey:    sentinelAPIKey,
	})
	if err != nil {
		t.Fatalf("ReadLive failed: %v", err)
	}

	if payload.SourceApp != SourceProwlarr || payload.SourceVersion != "1.24.3.4754" {
		t.Fatalf("unexpected source metadata: app=%q version=%q", payload.SourceApp, payload.SourceVersion)
	}
	for _, m := range seenMethods {
		if !strings.HasPrefix(m, "GET ") {
			t.Fatalf("expected GET-only live requests, saw %q", m)
		}
	}

	// Verify all sentinel secrets are completely absent from payload and summary.
	allSentinels := []string{
		sentinelAPIKey,
		sentinelTorznabKey,
		sentinelCookie,
		sentinelClientPass,
		sentinelDiscordHook,
		sentinelAppriseURL,
		sentinelEmailPass,
	}
	if err := AssertNoSecrets(payload, allSentinels...); err != nil {
		t.Fatalf("payload leaked secret: %v", err)
	}
	if err := AssertNoSecrets(payload.Summarize(), allSentinels...); err != nil {
		t.Fatalf("summary leaked secret: %v", err)
	}

	// Check indexers mapping.
	byName := make(map[string]IndexerRecord, len(payload.Indexers))
	for _, idx := range payload.Indexers {
		byName[idx.Name] = idx
	}
	if idx := byName["MyTorznab"]; idx.Kind != "torznab" || idx.BaseURL != "https://torznab.example.org/api" || idx.Enabled {
		t.Fatalf("unexpected direct Torznab mapping: %+v", idx)
	}
	if idx := byName["BitSearch"]; idx.Kind != "bitsearch" || idx.BaseURL != "https://bitsearch.eu" {
		t.Fatalf("unexpected BitSearch mapping: %+v", idx)
	}
	if idx := byName["Nyaa.si"]; idx.Kind != "nyaa" || idx.BaseURL != "https://nyaa.si" {
		t.Fatalf("unexpected Nyaa mapping: %+v", idx)
	}
	if idx := byName["EZTV"]; idx.Kind != "eztv" {
		t.Fatalf("unexpected EZTV mapping: %+v", idx)
	}
	if idx := byName["TorrentDownload"]; idx.Kind != "torrentdownload" || idx.BaseURL != "https://www.torrentdownloads.pro" {
		t.Fatalf("unexpected TorrentDownload mapping: %+v", idx)
	}
	wantProxy := CanonicalBaseURL(srv.URL + "/6/api")
	if idx := byName["1337x"]; idx.Kind != "torznab" || idx.BaseURL != wantProxy || !slices.Contains(idx.NeedsSecrets, "apiKey") || !slices.Contains(idx.NeedsSecrets, "cookie") {
		t.Fatalf("unexpected Prowlarr proxy indexer mapping: %+v (want proxy %q)", idx, wantProxy)
	}
	if idx := byName["NZBgeek"]; !idx.Skipped || idx.Protocol != "usenet" {
		t.Fatalf("expected NZBgeek to be skipped usenet indexer: %+v", idx)
	}

	// Cross-app deduplication against Radarr/Sonarr "<Name> (Prowlarr)" entries.
	combined := append([]IndexerRecord(nil), payload.Indexers...)
	combined = append(combined,
		IndexerRecord{
			SourceApp:    SourceRadarr,
			Name:         "1337x (Prowlarr)",
			Kind:         "torznab",
			Protocol:     "torrent",
			BaseURL:      srv.URL + "/6/api/",
			Categories:   []string{"2040"},
			NeedsSecrets: []string{"apiKey"},
		},
		IndexerRecord{
			SourceApp:    SourceSonarr,
			Name:         "1337x (Prowlarr)",
			Kind:         "torznab",
			Protocol:     "torrent",
			BaseURL:      srv.URL + "/6/api",
			Categories:   []string{"5040"},
			NeedsSecrets: []string{"apiKey"},
		},
	)
	deduped, skipped := DeduplicateIndexers(combined)
	if len(skipped) != 1 || skipped[0].Name != "NZBgeek" {
		t.Fatalf("expected 1 skipped indexer (NZBgeek), got %+v", skipped)
	}
	var merged1337 *IndexerRecord
	for i := range deduped {
		if deduped[i].Name == "1337x" {
			merged1337 = &deduped[i]
			break
		}
	}
	if merged1337 == nil {
		t.Fatalf("expected 1337x merged entry in deduped list: %+v", deduped)
	}
	if !slices.Equal(merged1337.Categories, []string{"2000", "2040", "5000", "5040"}) {
		t.Errorf("merged categories = %v, want [2000 2040 5000 5040]", merged1337.Categories)
	}
	if !slices.Equal(merged1337.MergedFrom, []string{"prowlarr:1337x", "radarr:1337x (Prowlarr)", "sonarr:1337x (Prowlarr)"}) {
		t.Errorf("mergedFrom = %v", merged1337.MergedFrom)
	}

	// Check download clients (paused & usenet skipped).
	if len(payload.DownloadClients) != 2 {
		t.Fatalf("len(DownloadClients) = %d, want 2", len(payload.DownloadClients))
	}
	dcQbit := payload.DownloadClients[0]
	if dcQbit.ClientType != "qbittorrent" || dcQbit.Enabled || dcQbit.Host != "http://qbittorrent.local:8080" || dcQbit.Username != "admin" {
		t.Fatalf("unexpected qBittorrent client: %+v", dcQbit)
	}
	if !slices.Equal(dcQbit.NeedsSecrets, []string{"password"}) {
		t.Errorf("qbit NeedsSecrets = %v, want [password]", dcQbit.NeedsSecrets)
	}
	if !payload.DownloadClients[1].Skipped || payload.DownloadClients[1].Protocol != "usenet" {
		t.Fatalf("expected SABnzbd skipped: %+v", payload.DownloadClients[1])
	}

	// Check notifications (off, secrets stripped, unsupported skipped).
	if len(payload.Notifications) != 3 {
		t.Fatalf("len(Notifications) = %d, want 3", len(payload.Notifications))
	}
	discord := payload.Notifications[0]
	if discord.Implementation != "Discord" || discord.Config["username"] != "ProwlarrBot" || discord.Config["avatarUrl"] != "https://example.org/icon.png" {
		t.Fatalf("unexpected Discord notification: %+v", discord)
	}
	if !slices.Equal(discord.NeedsSecrets, []string{"webhookUrl"}) {
		t.Errorf("discord NeedsSecrets = %v, want [webhookUrl]", discord.NeedsSecrets)
	}
	apprise := payload.Notifications[1]
	if apprise.Implementation != "Apprise" || apprise.Config["configKey"] != "prowlarr" || !slices.Equal(apprise.NeedsSecrets, []string{"urls"}) {
		t.Fatalf("unexpected Apprise notification: %+v", apprise)
	}
	if !payload.Notifications[2].Skipped {
		t.Fatalf("expected Email notification skipped: %+v", payload.Notifications[2])
	}

	// Check omitted Tags and SecretHints.
	if len(payload.OmittedItems) != 1 || payload.OmittedItems[0].Category != "Tags" || payload.OmittedItems[0].Count != 2 {
		t.Fatalf("unexpected OmittedItems: %+v", payload.OmittedItems)
	}
	if len(payload.NeedsSecrets) < 4 {
		t.Fatalf("expected SecretHint entries for indexers/clients/notifications, got %+v", payload.NeedsSecrets)
	}
}

func TestProwlarrReadArchiveAndNameDedup(t *testing.T) {
	const (
		sentinelDBKey       = "PROWLARR_DB_API_KEY_SENTINEL_AAA"
		sentinelConfigXML   = "PROWLARR_CONFIG_XML_KEY_SENTINEL_BBB"
		sentinelClientPass  = "PROWLARR_DB_QBIT_PASS_SENTINEL_CCC"
		sentinelTelegramTok = "123456:PROWLARR_TELEGRAM_BOT_SENTINEL_DDD"
	)

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "prowlarr.db")
	prowlarrTestBuildDB(t, dbPath, sentinelDBKey, sentinelClientPass, sentinelTelegramTok)

	zipBuf := prowlarrTestBuildZip(t, map[string][]byte{
		"prowlarr.db": prowlarrTestMustReadFile(t, dbPath),
		"config.xml":  []byte("<Config><ApiKey>" + sentinelConfigXML + "</ApiKey></Config>"),
	})

	extracted, err := ExtractSafeArchive(tmpDir, bytes.NewReader(zipBuf))
	if err != nil {
		t.Fatalf("ExtractSafeArchive failed: %v", err)
	}
	defer extracted.Cleanup()

	reader := NewProwlarrReader(nil)
	payload, err := reader.ReadArchive(context.Background(), extracted.Dir)
	if err != nil {
		t.Fatalf("ReadArchive failed: %v", err)
	}

	if err := AssertNoSecrets(payload, sentinelDBKey, sentinelConfigXML, sentinelClientPass, sentinelTelegramTok); err != nil {
		t.Fatalf("archive payload leaked secret: %v", err)
	}
	if err := AssertNoSecrets(payload.Summarize(), sentinelDBKey, sentinelConfigXML, sentinelClientPass, sentinelTelegramTok); err != nil {
		t.Fatalf("archive summary leaked secret: %v", err)
	}

	if payload.SourceVersion != "1.25.0" {
		t.Errorf("SourceVersion = %q, want 1.25.0", payload.SourceVersion)
	}

	// Verify archive Cardigann indexer without base URL deduplicates cleanly
	// against Radarr "<Name> (Prowlarr)" by normalized name.
	var tl IndexerRecord
	var foundTL bool
	for _, idx := range payload.Indexers {
		if idx.Name == "TorrentLeech" {
			tl = idx
			foundTL = true
		}
	}
	if !foundTL || tl.Kind != "torznab" || tl.BaseURL != "" || !slices.Contains(tl.NeedsSecrets, "apiKey") {
		t.Fatalf("unexpected archive TorrentLeech indexer: %+v", tl)
	}

	radarrPeer := IndexerRecord{
		SourceApp:    SourceRadarr,
		Name:         "TorrentLeech (Prowlarr)",
		Kind:         "torznab",
		Protocol:     "torrent",
		BaseURL:      "http://prowlarr:9696/4/api",
		Categories:   []string{"2045"},
		NeedsSecrets: []string{"apiKey"},
	}
	deduped, skipped := DeduplicateIndexers(append(append([]IndexerRecord(nil), payload.Indexers...), radarrPeer))
	if len(skipped) != 1 || skipped[0].Name != "DrunkenSlug" {
		t.Fatalf("expected 1 skipped usenet indexer (DrunkenSlug), got %+v", skipped)
	}
	var mergedTL *IndexerRecord
	for i := range deduped {
		if deduped[i].Name == "TorrentLeech" {
			mergedTL = &deduped[i]
			break
		}
	}
	if mergedTL == nil || mergedTL.BaseURL != "http://prowlarr:9696/4/api" || !slices.Equal(mergedTL.Categories, []string{"2000", "2045"}) {
		t.Fatalf("archive name dedup failed: %+v", mergedTL)
	}

	// Verify Telegram notification and omitted Tags + History.
	if len(payload.Notifications) != 1 || payload.Notifications[0].Implementation != "Telegram" || !slices.Equal(payload.Notifications[0].NeedsSecrets, []string{"botToken"}) {
		t.Fatalf("unexpected archive notifications: %+v", payload.Notifications)
	}
	omittedByCat := make(map[string]int)
	for _, o := range payload.OmittedItems {
		omittedByCat[o.Category] = o.Count
	}
	if omittedByCat["Tags"] != 2 || omittedByCat["History"] != 3 {
		t.Fatalf("expected omitted Tags=2 and History=3, got %+v", payload.OmittedItems)
	}
}

func TestProwlarrReadLiveValidationErrors(t *testing.T) {
	reader := NewProwlarrReader(nil)
	if _, err := reader.ReadLive(context.Background(), LiveSourceRequest{URL: "not-a-url", APIKey: "k"}); err == nil {
		t.Fatal("expected error for invalid URL")
	}
	if _, err := reader.ReadLive(context.Background(), LiveSourceRequest{URL: "http://localhost:9696"}); err == nil {
		t.Fatal("expected error for missing API key")
	}
}

func prowlarrTestBuildDB(t *testing.T, dbPath, apiKey, clientPass, telegramToken string) {
	t.Helper()
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()

	schema := `
CREATE TABLE VersionInfo (Version TEXT);
CREATE TABLE Indexers (
	Id INTEGER PRIMARY KEY,
	Name TEXT,
	Implementation TEXT,
	ConfigContract TEXT,
	Settings TEXT,
	Protocol INTEGER,
	Enable INTEGER
);
CREATE TABLE DownloadClients (
	Id INTEGER PRIMARY KEY,
	Name TEXT,
	Implementation TEXT,
	ConfigContract TEXT,
	Settings TEXT,
	Protocol INTEGER,
	Enable INTEGER
);
CREATE TABLE Notifications (
	Id INTEGER PRIMARY KEY,
	Name TEXT,
	Implementation TEXT,
	ConfigContract TEXT,
	Settings TEXT,
	OnGrab INTEGER,
	OnHealthIssue INTEGER,
	IncludeHealthWarnings INTEGER,
	OnApplicationUpdate INTEGER
);
CREATE TABLE Tags (Id INTEGER PRIMARY KEY, Label TEXT);
CREATE TABLE History (Id INTEGER PRIMARY KEY, EventType INTEGER);
`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("create prowlarr schema: %v", err)
	}

	_, err = db.Exec(`INSERT INTO VersionInfo (Version) VALUES ('1.25.0')`)
	if err != nil {
		t.Fatalf("insert VersionInfo: %v", err)
	}
	_, err = db.Exec(`INSERT INTO Indexers (Id, Name, Implementation, ConfigContract, Settings, Protocol, Enable) VALUES
		(1, 'BitSearch', 'Cardigann', 'CardigannSettings', '{"definitionFile":"bitsearch","categories":[2000]}', 2, 1),
		(4, 'TorrentLeech', 'Cardigann', 'CardigannSettings', '{"definitionFile":"torrentleech","apiKey":"` + apiKey + `","categories":[2000]}', 2, 1),
		(5, 'DrunkenSlug', 'Newznab', 'NewznabSettings', '{"baseUrl":"https://api.drunkenslug.com","apiKey":"` + apiKey + `"}', 1, 1)`)
	if err != nil {
		t.Fatalf("insert Indexers: %v", err)
	}
	_, err = db.Exec(`INSERT INTO DownloadClients (Id, Name, Implementation, ConfigContract, Settings, Protocol, Enable) VALUES
		(1, 'qBit Archive', 'QBittorrent', 'QBittorrentSettings', '{"host":"qbit.lan","port":8080,"username":"admin","password":"` + clientPass + `"}', 2, 1)`)
	if err != nil {
		t.Fatalf("insert DownloadClients: %v", err)
	}
	_, err = db.Exec(`INSERT INTO Notifications (Id, Name, Implementation, ConfigContract, Settings, OnGrab, OnHealthIssue, IncludeHealthWarnings, OnApplicationUpdate) VALUES
		(1, 'Ops Telegram', 'Telegram', 'TelegramSettings', '{"botToken":"` + telegramToken + `","chatId":"-100123","sendSilently":true}', 1, 1, 0, 1)`)
	if err != nil {
		t.Fatalf("insert Notifications: %v", err)
	}
	_, err = db.Exec(`INSERT INTO Tags (Id, Label) VALUES (1, 'private'), (2, 'anime')`)
	if err != nil {
		t.Fatalf("insert Tags: %v", err)
	}
	_, err = db.Exec(`INSERT INTO History (Id, EventType) VALUES (1, 1), (2, 1), (3, 2)`)
	if err != nil {
		t.Fatalf("insert History: %v", err)
	}
}

func prowlarrTestBuildZip(t *testing.T, files map[string][]byte) []byte {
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

func prowlarrTestMustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return b
}
