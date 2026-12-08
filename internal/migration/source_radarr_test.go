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
	"reflect"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

var radarrTestSentinelSecrets = []string{
	"SENTINEL_RADARR_CONFIG_XML_KEY",
	"SENTINEL_RADARR_LIVE_API_KEY",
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
}

func radarrTestBuildSQLiteFromSQL(t *testing.T, dbPath, sqlText string) {
	t.Helper()
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("open sqlite %s: %v", dbPath, err)
	}
	defer db.Close()
	if _, err := db.Exec(sqlText); err != nil {
		t.Fatalf("exec fixture SQL: %v", err)
	}
}

func radarrTestZipFiles(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatalf("write zip entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func TestRadarrReadArchiveFromZip(t *testing.T) {
	sqlBytes, err := os.ReadFile(filepath.Join("testdata", "radarr_v5.sql"))
	if err != nil {
		t.Fatalf("read radarr_v5.sql: %v", err)
	}

	tmpDir := t.TempDir()
	srcDBPath := filepath.Join(tmpDir, "radarr.db")
	radarrTestBuildSQLiteFromSQL(t, srcDBPath, string(sqlBytes))
	dbBytes, err := os.ReadFile(srcDBPath)
	if err != nil {
		t.Fatalf("read built radarr.db: %v", err)
	}

	configXML := []byte("<Config><ApiKey>SENTINEL_RADARR_CONFIG_XML_KEY</ApiKey></Config>")
	zipBytes := radarrTestZipFiles(t, map[string][]byte{
		"radarr.db":  dbBytes,
		"config.xml": configXML,
	})

	extracted, err := ExtractSafeArchive(tmpDir, bytes.NewReader(zipBytes))
	if err != nil {
		t.Fatalf("ExtractSafeArchive: %v", err)
	}
	defer extracted.Cleanup()

	reader := NewRadarrReader(nil)
	payload, err := reader.ReadArchive(context.Background(), extracted.Dir)
	if err != nil {
		t.Fatalf("ReadArchive: %v", err)
	}

	// Secret audit across full payload and summary.
	if err := AssertNoSecrets(payload, radarrTestSentinelSecrets...); err != nil {
		t.Fatalf("payload leaked secret: %v", err)
	}
	summary := payload.Summarize()
	if err := AssertNoSecrets(summary, radarrTestSentinelSecrets...); err != nil {
		t.Fatalf("summary leaked secret: %v", err)
	}

	if payload.SourceApp != SourceRadarr {
		t.Fatalf("SourceApp = %q, want %q", payload.SourceApp, SourceRadarr)
	}
	if payload.SourceVersion != "schema-v238" {
		t.Fatalf("SourceVersion = %q, want schema-v238", payload.SourceVersion)
	}

	// Movies & MovieMetadata join + Remux quality ID mapping (30->11, 31->15).
	if len(payload.Movies) != 3 {
		t.Fatalf("len(Movies) = %d, want 3 (corrupt 0-TMDb skipped)", len(payload.Movies))
	}
	matrix := payload.Movies[0]
	if matrix.TmdbID != 603 || matrix.Title != "The Matrix" || matrix.Year != 1999 || matrix.QualityProfileName != "Remux-2160p" {
		t.Fatalf("unexpected Matrix movie: %+v", matrix)
	}
	if matrix.MovieFile == nil {
		t.Fatalf("expected MovieFile on The Matrix")
	}
	if matrix.MovieFile.SourceQualityID != 30 || matrix.MovieFile.QualityID != 11 || matrix.MovieFile.QualityName != "Remux-1080p" {
		t.Fatalf("Matrix Remux-1080p quality = %+v, want source=30 -> ArrGo 11", matrix.MovieFile)
	}
	if matrix.MovieFile.ReleaseGroup != "FraMeSToR" || !strings.Contains(matrix.MovieFile.SceneName, "REMUX") {
		t.Fatalf("Matrix file metadata = %+v", matrix.MovieFile)
	}

	interstellar := payload.Movies[1]
	if interstellar.TmdbID != 157336 || interstellar.RootFolderPath != "/media/movies" {
		t.Fatalf("Interstellar expected inferred RootFolderPath /media/movies: %+v", interstellar)
	}
	if interstellar.MovieFile == nil || interstellar.MovieFile.SourceQualityID != 31 || interstellar.MovieFile.QualityID != 15 || interstellar.MovieFile.Edition != "IMAX Edition" {
		t.Fatalf("Interstellar Remux-2160p file = %+v, want source=31 -> ArrGo 15, Edition=IMAX Edition", interstellar.MovieFile)
	}

	dune := payload.Movies[2]
	if dune.TmdbID != 693134 || dune.MinimumAvailability != "inCinemas" || dune.MovieFile != nil {
		t.Fatalf("Dune unexpected: %+v", dune)
	}

	// Custom Formats compile cleanly with ArrGo's compiler.
	if len(payload.CustomFormats) != 2 {
		t.Fatalf("len(CustomFormats) = %d, want 2 (1 unsupported skipped with warning)", len(payload.CustomFormats))
	}
	for _, cf := range payload.CustomFormats {
		compiled, err := indexer.CompileFormat(indexer.CustomFormat{
			ID:                              cf.SourceID,
			Name:                            cf.Name,
			IncludeCustomFormatWhenRenaming: cf.IncludeCustomFormatWhenRenaming,
			Specifications:                  cf.Specifications,
		})
		if err != nil || compiled == nil {
			t.Fatalf("custom format %q failed CompileFormat: %v", cf.Name, err)
		}
	}

	// Quality Profiles: Radarr v5 cutoff 31 -> 15, group cutoff 1002 -> 9, FormatScores populated.
	if len(payload.QualityProfiles) != 2 {
		t.Fatalf("len(QualityProfiles) = %d, want 2", len(payload.QualityProfiles))
	}
	qp1 := payload.QualityProfiles[0]
	if qp1.Cutoff != 15 || !qp1.UpgradeAllowed || qp1.MinFormatScore != 100 || qp1.CutoffFormatScore != 1500 {
		t.Fatalf("unexpected qp1: %+v", qp1)
	}
	if len(qp1.FormatScores) != 2 || qp1.FormatScores[0].FormatName != "Remux Tier 01" || qp1.FormatScores[0].Score != 1500 {
		t.Fatalf("unexpected qp1 FormatScores: %+v", qp1.FormatScores)
	}
	if len(qp1.Warnings) == 0 {
		t.Fatalf("expected warning for dropped BR-DISK quality in qp1")
	}
	if payload.QualityProfiles[1].Cutoff != 9 {
		t.Fatalf("qp2 group cutoff = %d, want 9 (WEBDL-1080p)", payload.QualityProfiles[1].Cutoff)
	}

	// Root folders.
	if len(payload.RootFolders) != 1 || payload.RootFolders[0].MediaType != "movie" || payload.RootFolders[0].Path != "/media/movies" {
		t.Fatalf("unexpected RootFolders: %+v", payload.RootFolders)
	}

	// Naming normalized and passes validation, with warnings for unsupported tokens.
	if payload.Naming == nil || !payload.Naming.HasMovie || !payload.Naming.RenameMovies {
		t.Fatalf("unexpected Naming: %+v", payload.Naming)
	}
	if errs := payload.Naming.Config.Validate(); errs != nil {
		t.Fatalf("normalized Naming failed Validate(): %v", errs)
	}
	if len(payload.Naming.Warnings) < 4 {
		t.Fatalf("expected >=4 naming token warnings, got %d: %+v", len(payload.Naming.Warnings), payload.Naming.Warnings)
	}

	// Exclusions.
	if len(payload.Exclusions) != 1 || payload.Exclusions[0].TmdbID != 550 || payload.Exclusions[0].MediaType != "movie" {
		t.Fatalf("unexpected Exclusions: %+v", payload.Exclusions)
	}

	// Blocklist: 1 valid torrent hash, 1 hashless skipped, 1 Usenet skipped.
	if len(payload.Blocklist) != 3 {
		t.Fatalf("len(Blocklist) = %d, want 3", len(payload.Blocklist))
	}
	if payload.Blocklist[0].Skipped || payload.Blocklist[0].CanonicalHash != "abcdef0123456789abcdef0123456789abcdef01" || payload.Blocklist[0].MovieTmdbID != 603 {
		t.Fatalf("unexpected valid blocklist[0]: %+v", payload.Blocklist[0])
	}
	if !payload.Blocklist[1].Skipped || !payload.Blocklist[2].Skipped {
		t.Fatalf("expected blocklist[1] and [2] skipped: %+v, %+v", payload.Blocklist[1], payload.Blocklist[2])
	}

	// Import Lists: 4 supported (Trakt, IMDb, TMDb collection, Plex), 1 skipped (StevenLu).
	if len(payload.ImportLists) != 5 {
		t.Fatalf("len(ImportLists) = %d, want 5", len(payload.ImportLists))
	}
	if payload.ImportLists[0].Kind != "trakt_watchlist" || len(payload.ImportLists[0].NeedsSecrets) == 0 {
		t.Fatalf("unexpected Trakt list: %+v", payload.ImportLists[0])
	}
	if payload.ImportLists[1].Kind != "imdb_list" || payload.ImportLists[1].Source != "ls12345678" {
		t.Fatalf("unexpected IMDb list: %+v", payload.ImportLists[1])
	}
	if payload.ImportLists[2].Kind != "tmdb_collection" || payload.ImportLists[2].Source != "10" {
		t.Fatalf("unexpected TMDb collection list: %+v", payload.ImportLists[2])
	}
	if payload.ImportLists[3].Kind != "plex_watchlist" || len(payload.ImportLists[3].NeedsSecrets) == 0 {
		t.Fatalf("unexpected Plex list: %+v", payload.ImportLists[3])
	}
	if !payload.ImportLists[4].Skipped {
		t.Fatalf("expected StevenLu import list skipped: %+v", payload.ImportLists[4])
	}

	// Indexers: Torznab paused, Nyaa paused, Newznab & IPTorrents skipped.
	if len(payload.Indexers) != 4 {
		t.Fatalf("len(Indexers) = %d, want 4", len(payload.Indexers))
	}
	idx0 := payload.Indexers[0]
	if idx0.Kind != "torznab" || idx0.Enabled || idx0.BaseURL != "http://prowlarr:9696/1/api" || !reflect.DeepEqual(idx0.Categories, []string{"2000", "2040"}) {
		t.Fatalf("unexpected Torznab indexer: %+v", idx0)
	}
	if !reflect.DeepEqual(idx0.NeedsSecrets, []string{"apiKey", "cookie"}) {
		t.Fatalf("unexpected Torznab NeedsSecrets: %+v", idx0.NeedsSecrets)
	}
	if payload.Indexers[1].Kind != "nyaa" || payload.Indexers[1].Enabled || payload.Indexers[1].Skipped {
		t.Fatalf("unexpected Nyaa indexer: %+v", payload.Indexers[1])
	}
	if !payload.Indexers[2].Skipped || !payload.Indexers[3].Skipped {
		t.Fatalf("expected Newznab and IPTorrents skipped")
	}

	// Download Clients: qBittorrent paused, SABnzbd & rTorrent skipped.
	if len(payload.DownloadClients) != 3 {
		t.Fatalf("len(DownloadClients) = %d, want 3", len(payload.DownloadClients))
	}
	dc0 := payload.DownloadClients[0]
	if dc0.ClientType != "qbittorrent" || dc0.Enabled || dc0.Host != "http://qbittorrent:8080" || dc0.Username != "admin" || dc0.Category != "movies" {
		t.Fatalf("unexpected qBittorrent client: %+v", dc0)
	}
	if !payload.DownloadClients[1].Skipped || !payload.DownloadClients[2].Skipped {
		t.Fatalf("expected SABnzbd and rTorrent skipped")
	}

	// Remote Path Mappings.
	if len(payload.RemotePathMappings) != 1 || payload.RemotePathMappings[0].Host != "qbittorrent" {
		t.Fatalf("unexpected RemotePathMappings: %+v", payload.RemotePathMappings)
	}

	// Notifications: Discord, ArrWebhook, Jellyfin (emby), Email skipped.
	if len(payload.Notifications) != 4 {
		t.Fatalf("len(Notifications) = %d, want 4", len(payload.Notifications))
	}
	discord := payload.Notifications[0]
	if discord.Implementation != "Discord" || !discord.OnGrab || !discord.OnImport || !discord.OnMovieAdded || !discord.OnManualInteractionRequired || !discord.IncludeHealthWarnings {
		t.Fatalf("unexpected Discord notification: %+v", discord)
	}
	if discord.Config["username"] != "RadarrBot" || discord.Config["avatarUrl"] != "https://example.com/icon.png" {
		t.Fatalf("unexpected Discord sanitized config: %+v", discord.Config)
	}
	if !reflect.DeepEqual(discord.NeedsSecrets, []string{"webhookUrl"}) {
		t.Fatalf("unexpected Discord NeedsSecrets: %+v", discord.NeedsSecrets)
	}
	if payload.Notifications[1].Implementation != "ArrWebhook" || payload.Notifications[1].Config["method"] != "POST" {
		t.Fatalf("unexpected Webhook notification: %+v", payload.Notifications[1])
	}
	if payload.Notifications[2].Implementation != "Jellyfin" || payload.Notifications[2].Config["serverType"] != "emby" || payload.Notifications[2].Config["host"] != "http://jellyfin:8096" {
		t.Fatalf("unexpected Jellyfin notification: %+v", payload.Notifications[2])
	}
	if !payload.Notifications[3].Skipped {
		t.Fatalf("expected Email notification skipped")
	}

	// SecretHints settings paths.
	seenPaths := map[string]bool{}
	for _, h := range payload.NeedsSecrets {
		seenPaths[h.SettingsPath] = true
	}
	for _, wantPath := range []string{SettingsPathIndexers, SettingsPathConnections, SettingsPathNotifications, SettingsPathLists} {
		if !seenPaths[wantPath] {
			t.Errorf("missing SecretHint with SettingsPath %q in %+v", wantPath, payload.NeedsSecrets)
		}
	}

	// Omitted items.
	omittedCounts := map[string]int{}
	for _, o := range payload.OmittedItems {
		omittedCounts[o.Category] = o.Count
	}
	if omittedCounts["tags"] != 2 || omittedCounts["delay_profiles"] != 1 || omittedCounts["release_profiles"] != 1 || omittedCounts["history"] != 3 {
		t.Fatalf("unexpected OmittedItems: %+v", payload.OmittedItems)
	}
}

func TestRadarrReadArchiveDirectFallbackAndConfigXMLIgnored(t *testing.T) {
	dir := t.TempDir()
	// Place a config.xml directly in archiveDir to prove ReadArchive never opens it.
	if err := os.WriteFile(filepath.Join(dir, "config.xml"), []byte("<Config><ApiKey>SENTINEL_RADARR_CONFIG_XML_KEY</ApiKey></Config>"), 0o600); err != nil {
		t.Fatalf("write config.xml: %v", err)
	}

	// Non-standard DB filename + direct columns on Movies without MovieMetadata table.
	dbPath := filepath.Join(dir, "backup_custom.db")
	radarrTestBuildSQLiteFromSQL(t, dbPath, `
		CREATE TABLE Movies (
			Id INTEGER PRIMARY KEY,
			TmdbId INTEGER NOT NULL,
			ImdbId TEXT,
			Title TEXT NOT NULL,
			Year INTEGER,
			Monitored INTEGER,
			MinimumAvailability INTEGER,
			QualityProfileId INTEGER,
			Path TEXT,
			MovieFileId INTEGER
		);
		INSERT INTO Movies VALUES (1, 27205, 'tt1375666', 'Inception', 2010, 1, 3, 1, '/movies/Inception (2010)', 0);
	`)

	payload, err := NewRadarrReader(nil).ReadArchive(context.Background(), dir)
	if err != nil {
		t.Fatalf("ReadArchive fallback: %v", err)
	}
	if err := AssertNoSecrets(payload, "SENTINEL_RADARR_CONFIG_XML_KEY"); err != nil {
		t.Fatalf("leaked config.xml secret: %v", err)
	}
	if len(payload.Movies) != 1 || payload.Movies[0].TmdbID != 27205 || payload.Movies[0].Title != "Inception" {
		t.Fatalf("unexpected fallback movies: %+v", payload.Movies)
	}
}

func TestRadarrReadLive(t *testing.T) {
	const apiKey = "SENTINEL_RADARR_LIVE_API_KEY"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("expected GET only, got %s %s", r.Method, r.URL.Path)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("X-Api-Key") != apiKey {
			http.Error(w, "invalid api key: "+r.Header.Get("X-Api-Key"), http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/api/v3/system/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "5.14.0.9383"})
		case "/api/v3/customformat":
			_, _ = w.Write([]byte(`[{"id":1,"name":"Remux Tier 01","includeCustomFormatWhenRenaming":true,"specifications":[{"name":"Remux","implementation":"QualityModifierSpecification","negate":false,"required":true,"fields":[{"name":"value","value":5}]}]}]`))
		case "/api/v3/qualityprofile":
			_, _ = w.Write([]byte(`[{"id":1,"name":"Remux-2160p","upgradeAllowed":true,"cutoff":31,"minFormatScore":50,"cutoffFormatScore":1500,"items":[{"quality":{"id":30,"name":"Remux-1080p"},"allowed":true},{"quality":{"id":31,"name":"Remux-2160p"},"allowed":true}],"formatItems":[{"format":1,"name":"Remux Tier 01","score":1500}]}]`))
		case "/api/v3/rootfolder":
			_, _ = w.Write([]byte(`[{"id":1,"path":"/media/movies"}]`))
		case "/api/v3/config/naming":
			_, _ = w.Write([]byte(`{"renameMovies":true,"movieFolderFormat":"{Movie CleanTitle} ({Release Year})","standardMovieFormat":"{Movie CleanTitle} ({Release Year}) [{Custom Formats}][{Quality Full}]"}`))
		case "/api/v3/exclusions":
			_, _ = w.Write([]byte(`[{"id":1,"tmdbId":550,"movieTitle":"Fight Club","movieYear":1999}]`))
		case "/api/v3/movie":
			_, _ = w.Write([]byte(`[{"id":10,"tmdbId":603,"imdbId":"tt0133093","title":"The Matrix","year":1999,"monitored":true,"minimumAvailability":"released","qualityProfileId":1,"rootFolderPath":"/media/movies","path":"/media/movies/The Matrix (1999)","movieFileId":20}]`))
		case "/api/v3/moviefile":
			_, _ = w.Write([]byte(`[{"id":20,"movieId":10,"relativePath":"The.Matrix.1999.mkv","path":"/media/movies/The Matrix (1999)/The.Matrix.1999.mkv","size":32000000000,"quality":{"quality":{"id":30,"name":"Remux-1080p"}},"releaseGroup":"FraMeSToR","sceneName":"The.Matrix.1999.1080p.REMUX-FraMeSToR","edition":"25th Anniversary"}]`))
		case "/api/v3/blocklist":
			_, _ = w.Write([]byte(`{"page":1,"pageSize":1000,"totalRecords":2,"records":[{"id":1,"movieId":10,"sourceTitle":"Bad.Remux","protocol":"torrent","torrentInfoHash":"ABCDEF0123456789ABCDEF0123456789ABCDEF01","message":"bad"},{"id":2,"movieId":10,"sourceTitle":"Bad.NZB","protocol":"usenet","message":"nzb"}]}`))
		case "/api/v3/importlist":
			_, _ = w.Write([]byte(`[{"id":1,"name":"Trakt Watchlist","implementation":"TraktUserImport","enabled":true,"qualityProfileId":1,"rootFolderPath":"/media/movies","monitor":"movieOnly","searchOnAdd":true,"minRefreshInterval":"06:00:00","fields":[{"name":"traktListType","value":0},{"name":"accessToken","value":"SENTINEL_RADARR_TRAKT_TOKEN"}]}]`))
		case "/api/v3/indexer":
			_, _ = w.Write([]byte(`[{"id":1,"name":"1337x","implementation":"Torznab","protocol":"torrent","fields":[{"name":"baseUrl","value":"http://prowlarr:9696/1"},{"name":"apiPath","value":"/api"},{"name":"apiKey","value":"SENTINEL_RADARR_TORZNAB_KEY"},{"name":"categories","value":[2000]}]}]`))
		case "/api/v3/downloadclient":
			_, _ = w.Write([]byte(`[{"id":1,"name":"qBit","implementation":"QBittorrent","protocol":"torrent","enable":true,"fields":[{"name":"host","value":"qbittorrent"},{"name":"port","value":8080},{"name":"username","value":"admin"},{"name":"password","value":"SENTINEL_RADARR_QBIT_PASS"},{"name":"movieCategory","value":"movies"}]}]`))
		case "/api/v3/remotepathmapping":
			_, _ = w.Write([]byte(`[{"id":1,"host":"qbittorrent","remotePath":"/dl/","localPath":"/data/dl/"}]`))
		case "/api/v3/notification":
			_, _ = w.Write([]byte(`[{"id":1,"name":"Discord","implementation":"Discord","onGrab":true,"onDownload":true,"onUpgrade":true,"fields":[{"name":"webHookUrl","value":"https://discord.com/api/webhooks/1/SENTINEL_RADARR_DISCORD_HOOK"},{"name":"username","value":"Radarr"}]}]`))
		case "/api/v3/tag":
			_, _ = w.Write([]byte(`[{"id":1,"label":"4k"}]`))
		case "/api/v3/delayprofile":
			_, _ = w.Write([]byte(`[{"id":1}]`))
		case "/api/v3/releaseprofile":
			http.NotFound(w, r)
		case "/api/v3/history":
			_, _ = w.Write([]byte(`{"totalRecords":12,"records":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	reader := NewRadarrReader(srv.Client())
	payload, err := reader.ReadLive(context.Background(), LiveSourceRequest{
		SourceApp: SourceRadarr,
		URL:       srv.URL,
		APIKey:    apiKey,
	})
	if err != nil {
		t.Fatalf("ReadLive: %v", err)
	}

	if err := AssertNoSecrets(payload, radarrTestSentinelSecrets...); err != nil {
		t.Fatalf("live payload leaked secret: %v", err)
	}
	if payload.SourceVersion != "5.14.0.9383" {
		t.Fatalf("SourceVersion = %q, want 5.14.0.9383", payload.SourceVersion)
	}
	if len(payload.Movies) != 1 || payload.Movies[0].MovieFile == nil || payload.Movies[0].MovieFile.QualityID != 11 || payload.Movies[0].MovieFile.Edition != "25th Anniversary" {
		t.Fatalf("unexpected live movies: %+v", payload.Movies)
	}
	if len(payload.QualityProfiles) != 1 || payload.QualityProfiles[0].Cutoff != 15 {
		t.Fatalf("unexpected live profiles: %+v", payload.QualityProfiles)
	}
	if len(payload.Blocklist) != 2 || payload.Blocklist[0].Skipped || !payload.Blocklist[1].Skipped {
		t.Fatalf("unexpected live blocklist: %+v", payload.Blocklist)
	}

	// Verify API key is never echoed in error text even if server echoes it back.
	_, err = reader.ReadLive(context.Background(), LiveSourceRequest{
		SourceApp: SourceRadarr,
		URL:       srv.URL,
		APIKey:    "SENTINEL_BAD_ECHOED_KEY",
	})
	if err == nil {
		t.Fatalf("expected error on bad API key")
	}
	if strings.Contains(err.Error(), "SENTINEL_BAD_ECHOED_KEY") {
		t.Fatalf("error message leaked API key: %v", err)
	}
}

func TestRadarrReadArchiveCorruptRowsResilience(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "radarr.db")
	radarrTestBuildSQLiteFromSQL(t, dbPath, `
		CREATE TABLE Movies (Id INTEGER PRIMARY KEY, TmdbId INTEGER, Title TEXT, Year INTEGER, Monitored INTEGER, MinimumAvailability INTEGER, QualityProfileId INTEGER, Path TEXT, MovieFileId INTEGER);
		CREATE TABLE MovieFiles (Id INTEGER PRIMARY KEY, MovieId INTEGER, RelativePath TEXT, Size INTEGER, Quality TEXT, ReleaseGroup TEXT, SceneName TEXT, Edition TEXT);
		CREATE TABLE CustomFormats (Id INTEGER PRIMARY KEY, Name TEXT, Specifications TEXT, IncludeCustomFormatWhenRenaming INTEGER);
		CREATE TABLE QualityProfiles (Id INTEGER PRIMARY KEY, Name TEXT, Cutoff INTEGER, Items TEXT, UpgradeAllowed INTEGER, MinFormatScore INTEGER, CutoffFormatScore INTEGER, FormatItems TEXT);
		CREATE TABLE Indexers (Id INTEGER PRIMARY KEY, Name TEXT, Implementation TEXT, Settings TEXT, ConfigContract TEXT);
		CREATE TABLE Notifications (Id INTEGER PRIMARY KEY, Name TEXT, Implementation TEXT, Settings TEXT);

		INSERT INTO Movies VALUES (1, 603, 'The Matrix', 1999, 1, 3, 1, '/movies/Matrix', 10);
		INSERT INTO MovieFiles VALUES (10, 1, 'matrix.mkv', 1000, '{corrupt-json', 'GRP', 'scene', '');
		INSERT INTO CustomFormats VALUES (1, 'Broken CF', '{not-json', 0);
		INSERT INTO QualityProfiles VALUES (1, 'Broken QP', 30, '{not-json', 1, 0, 0, '[]');
		INSERT INTO Indexers VALUES (1, 'Broken Idx', 'Torznab', '{not-json', 'TorznabSettings');
		INSERT INTO Notifications VALUES (1, 'Broken Notif', 'Discord', '{not-json');
	`)

	payload, err := NewRadarrReader(nil).ReadArchive(context.Background(), dir)
	if err != nil {
		t.Fatalf("ReadArchive should degrade cleanly on corrupt rows, got error: %v", err)
	}
	if len(payload.Movies) != 1 || payload.Movies[0].MovieFile == nil {
		t.Fatalf("expected movie and file preserved despite corrupt quality JSON: %+v", payload.Movies)
	}
	if len(payload.Warnings) < 5 {
		t.Fatalf("expected >=5 resilience warnings, got %d: %+v", len(payload.Warnings), payload.Warnings)
	}
}
