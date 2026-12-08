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

var sonarrTestSentinelSecrets = []string{
	"SENTINEL_SONARR_CONFIG_XML_KEY",
	"SENTINEL_SONARR_LIVE_API_KEY",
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
}

func sonarrTestBuildSQLiteFromSQL(t *testing.T, dbPath, sqlText string) {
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

func sonarrTestZipFiles(t *testing.T, files map[string][]byte) []byte {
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

func TestSonarrReadArchiveFromZip(t *testing.T) {
	sqlBytes, err := os.ReadFile(filepath.Join("testdata", "sonarr_v4.sql"))
	if err != nil {
		t.Fatalf("read sonarr_v4.sql: %v", err)
	}

	tmpDir := t.TempDir()
	srcDBPath := filepath.Join(tmpDir, "sonarr.db")
	sonarrTestBuildSQLiteFromSQL(t, srcDBPath, string(sqlBytes))
	dbBytes, err := os.ReadFile(srcDBPath)
	if err != nil {
		t.Fatalf("read built sonarr.db: %v", err)
	}

	configXML := []byte("<Config><ApiKey>SENTINEL_SONARR_CONFIG_XML_KEY</ApiKey></Config>")
	zipBytes := sonarrTestZipFiles(t, map[string][]byte{
		"sonarr.db":  dbBytes,
		"config.xml": configXML,
	})

	extracted, err := ExtractSafeArchive(tmpDir, bytes.NewReader(zipBytes))
	if err != nil {
		t.Fatalf("ExtractSafeArchive: %v", err)
	}
	defer extracted.Cleanup()

	reader := NewSonarrReader(nil)
	payload, err := reader.ReadArchive(context.Background(), extracted.Dir)
	if err != nil {
		t.Fatalf("ReadArchive: %v", err)
	}

	// Secret audit across full payload and summary.
	if err := AssertNoSecrets(payload, sonarrTestSentinelSecrets...); err != nil {
		t.Fatalf("payload leaked secret: %v", err)
	}
	summary := payload.Summarize()
	if err := AssertNoSecrets(summary, sonarrTestSentinelSecrets...); err != nil {
		t.Fatalf("summary leaked secret: %v", err)
	}

	if payload.SourceApp != SourceSonarr {
		t.Fatalf("SourceApp = %q, want %q", payload.SourceApp, SourceSonarr)
	}
	if payload.SourceVersion != "schema-v208" {
		t.Fatalf("SourceVersion = %q, want schema-v208", payload.SourceVersion)
	}

	// Shows: Breaking Bad (TMDb+TVDB, multi-ep file, per-ep monitoring) + TVDB-only zero-TMDb anime show.
	if len(payload.Shows) != 2 {
		t.Fatalf("len(Shows) = %d, want 2", len(payload.Shows))
	}
	bb := payload.Shows[0]
	if bb.TmdbID != 1396 || bb.TvdbID != 81189 || bb.SeriesType != "standard" || !bb.SeasonFolder || bb.QualityProfileName != "Remux TV" {
		t.Fatalf("unexpected Breaking Bad show: %+v", bb)
	}
	if len(bb.Seasons) != 2 || !bb.Seasons[0].Monitored || bb.Seasons[1].Monitored {
		t.Fatalf("unexpected Breaking Bad seasons: %+v", bb.Seasons)
	}
	if len(bb.Episodes) != 4 {
		t.Fatalf("len(bb.Episodes) = %d, want 4", len(bb.Episodes))
	}
	// Exact per-episode monitoring flags: S1E1=true, S1E2=false, S1E3=true, S2E1=false.
	wantMonitored := []bool{true, false, true, false}
	wantHasFile := []bool{true, true, true, false}
	for i, ep := range bb.Episodes {
		if ep.Monitored != wantMonitored[i] || ep.HasFile != wantHasFile[i] {
			t.Fatalf("bb.Episodes[%d] monitored=%v hasFile=%v, want monitored=%v hasFile=%v", i, ep.Monitored, ep.HasFile, wantMonitored[i], wantHasFile[i])
		}
	}

	// Multi-episode file + Sonarr v4 Remux quality ID divergence (20->11, 21->15).
	if len(bb.EpisodeFiles) != 2 {
		t.Fatalf("len(bb.EpisodeFiles) = %d, want 2", len(bb.EpisodeFiles))
	}
	efMulti := bb.EpisodeFiles[0]
	if !reflect.DeepEqual(efMulti.EpisodeNumbers, []int{1, 2}) {
		t.Fatalf("multi-episode file EpisodeNumbers = %v, want [1 2]", efMulti.EpisodeNumbers)
	}
	if efMulti.SourceQualityID != 20 || efMulti.QualityID != 11 || efMulti.QualityName != "Remux-1080p" || efMulti.ReleaseGroup != "FraMeSToR" {
		t.Fatalf("multi-episode Remux-1080p quality = %+v, want source=20 -> ArrGo 11", efMulti)
	}
	ef4K := bb.EpisodeFiles[1]
	if !reflect.DeepEqual(ef4K.EpisodeNumbers, []int{3}) || ef4K.SourceQualityID != 21 || ef4K.QualityID != 15 || ef4K.QualityName != "Remux-2160p" {
		t.Fatalf("S01E03 Remux-2160p file = %+v, want source=21 -> ArrGo 15", ef4K)
	}

	// Zero-TMDb TVDB-only anime show.
	anime := payload.Shows[1]
	if anime.TmdbID != 0 || anime.TvdbID != 328724 || anime.SeriesType != "anime" || anime.RootFolderPath != "/media/tv" {
		t.Fatalf("unexpected TVDB-only anime show: %+v", anime)
	}
	if len(anime.Episodes) != 1 || anime.Episodes[0].AbsoluteEpisodeNumber != 1 {
		t.Fatalf("unexpected anime episodes: %+v", anime.Episodes)
	}

	// Custom Formats compile cleanly with ArrGo's compiler.
	if len(payload.CustomFormats) != 2 {
		t.Fatalf("len(CustomFormats) = %d, want 2", len(payload.CustomFormats))
	}
	for _, cf := range payload.CustomFormats {
		compiled, err := indexer.CompileFormat(indexer.CustomFormat{
			ID:                              cf.SourceID,
			Name:                            cf.Name,
			IncludeCustomFormatWhenRenaming: cf.IncludeCustomFormatWhenRenaming,
			Specifications:                  cf.Specifications,
		})
		if err != nil || compiled == nil {
			t.Fatalf("Sonarr custom format %q failed CompileFormat: %v", cf.Name, err)
		}
	}

	// Quality Profile: Sonarr v4 cutoff 20 -> ArrGo 11 (Remux-1080p), FormatScores mapped.
	if len(payload.QualityProfiles) != 1 {
		t.Fatalf("len(QualityProfiles) = %d, want 1", len(payload.QualityProfiles))
	}
	qp := payload.QualityProfiles[0]
	if qp.Cutoff != 11 || qp.CutoffFormatScore != 1000 || len(qp.FormatScores) != 2 {
		t.Fatalf("unexpected Sonarr QualityProfile: %+v", qp)
	}

	// Root Folders.
	if len(payload.RootFolders) != 1 || payload.RootFolders[0].MediaType != "series" || payload.RootFolders[0].Path != "/media/tv" {
		t.Fatalf("unexpected RootFolders: %+v", payload.RootFolders)
	}

	// Naming normalized and passes validation with warnings.
	if payload.Naming == nil || !payload.Naming.HasSeries || !payload.Naming.RenameEpisodes {
		t.Fatalf("unexpected Naming: %+v", payload.Naming)
	}
	if errs := payload.Naming.Config.Validate(); errs != nil {
		t.Fatalf("normalized Sonarr Naming failed Validate(): %v", errs)
	}
	if len(payload.Naming.Warnings) < 4 {
		t.Fatalf("expected >=4 naming warnings, got %d: %+v", len(payload.Naming.Warnings), payload.Naming.Warnings)
	}

	// Exclusions.
	if len(payload.Exclusions) != 1 || payload.Exclusions[0].TvdbID != 73255 || payload.Exclusions[0].MediaType != "show" {
		t.Fatalf("unexpected Exclusions: %+v", payload.Exclusions)
	}

	// Blocklist: 1 valid torrent with episodes [1, 2], 1 hashless skipped, 1 Usenet skipped.
	if len(payload.Blocklist) != 3 {
		t.Fatalf("len(Blocklist) = %d, want 3", len(payload.Blocklist))
	}
	bl0 := payload.Blocklist[0]
	if bl0.Skipped || bl0.ShowTmdbID != 1396 || bl0.ShowTvdbID != 81189 || bl0.SeasonNumber != 1 || !reflect.DeepEqual(bl0.EpisodeNumbers, []int{1, 2}) || bl0.CanonicalHash != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("unexpected valid Sonarr blocklist[0]: %+v", bl0)
	}
	if !payload.Blocklist[1].Skipped || !payload.Blocklist[2].Skipped {
		t.Fatalf("expected blocklist[1] and [2] skipped")
	}

	// Import Lists.
	if len(payload.ImportLists) != 3 {
		t.Fatalf("len(ImportLists) = %d, want 3", len(payload.ImportLists))
	}
	if payload.ImportLists[0].Kind != "trakt_list" || payload.ImportLists[0].Source != "alice/top-shows" || payload.ImportLists[0].Monitor != "future" {
		t.Fatalf("unexpected Trakt list: %+v", payload.ImportLists[0])
	}
	if payload.ImportLists[1].Kind != "plex_watchlist" || len(payload.ImportLists[1].NeedsSecrets) == 0 {
		t.Fatalf("unexpected Plex list: %+v", payload.ImportLists[1])
	}
	if !payload.ImportLists[2].Skipped {
		t.Fatalf("expected SonarrImport skipped")
	}

	// Indexers: Torznab categories unioned with animeCategories [5000, 5040, 5070], EZTV paused, Newznab skipped.
	if len(payload.Indexers) != 3 {
		t.Fatalf("len(Indexers) = %d, want 3", len(payload.Indexers))
	}
	if !reflect.DeepEqual(payload.Indexers[0].Categories, []string{"5000", "5040", "5070"}) || payload.Indexers[0].Enabled {
		t.Fatalf("unexpected Sonarr Torznab indexer: %+v", payload.Indexers[0])
	}
	if payload.Indexers[1].Kind != "eztv" || payload.Indexers[1].Enabled || payload.Indexers[1].Skipped {
		t.Fatalf("unexpected EZTV indexer: %+v", payload.Indexers[1])
	}
	if !payload.Indexers[2].Skipped {
		t.Fatalf("expected DrunkenSlug Newznab skipped")
	}

	// Download Clients: qBittorrent + Deluge paused, NZBGet skipped.
	if len(payload.DownloadClients) != 3 {
		t.Fatalf("len(DownloadClients) = %d, want 3", len(payload.DownloadClients))
	}
	if payload.DownloadClients[0].ClientType != "qbittorrent" || payload.DownloadClients[0].Category != "tv-sonarr" || payload.DownloadClients[0].Enabled {
		t.Fatalf("unexpected qBittorrent client: %+v", payload.DownloadClients[0])
	}
	if payload.DownloadClients[1].ClientType != "deluge" || payload.DownloadClients[1].Enabled {
		t.Fatalf("unexpected Deluge client: %+v", payload.DownloadClients[1])
	}
	if !payload.DownloadClients[2].Skipped {
		t.Fatalf("expected NZBGet skipped")
	}

	// Notifications: Telegram, Ntfy, Pushover mapped with toggles preserved; Slack skipped.
	if len(payload.Notifications) != 4 {
		t.Fatalf("len(Notifications) = %d, want 4", len(payload.Notifications))
	}
	tg := payload.Notifications[0]
	if tg.Implementation != "Telegram" || !tg.OnGrab || !tg.OnImport || !tg.OnMovieAdded || !tg.OnMovieDelete || !tg.OnMovieFileDelete || !tg.OnMovieFileDeleteUpgrade || !tg.OnDownloadFailure {
		t.Fatalf("unexpected Telegram notification toggles: %+v", tg)
	}
	if tg.Config["chatId"] != "-100123456" || tg.Config["topicId"] != "42" || tg.Config["sendSilently"] != true {
		t.Fatalf("unexpected Telegram config: %+v", tg.Config)
	}
	if payload.Notifications[1].Implementation != "Ntfy" || payload.Notifications[1].Config["topic"] != "arrgo-tv" {
		t.Fatalf("unexpected Ntfy notification: %+v", payload.Notifications[1])
	}
	if payload.Notifications[2].Implementation != "Pushover" || payload.Notifications[2].Config["devices"] != "iphone" {
		t.Fatalf("unexpected Pushover notification: %+v", payload.Notifications[2])
	}
	if !payload.Notifications[3].Skipped {
		t.Fatalf("expected Slack notification skipped")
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
	if omittedCounts["tags"] != 3 || omittedCounts["delay_profiles"] != 1 || omittedCounts["release_profiles"] != 2 || omittedCounts["history"] != 4 {
		t.Fatalf("unexpected OmittedItems: %+v", payload.OmittedItems)
	}
}

func TestSonarrReadArchiveWithoutTmdbColumnAndNzbdroneName(t *testing.T) {
	dir := t.TempDir()
	// Legacy nzbdrone.db filename and Series table without a TmdbId column.
	dbPath := filepath.Join(dir, "nzbdrone.db")
	sonarrTestBuildSQLiteFromSQL(t, dbPath, `
		CREATE TABLE Series (
			Id INTEGER PRIMARY KEY,
			TvdbId INTEGER NOT NULL,
			Title TEXT NOT NULL,
			Year INTEGER,
			Monitored INTEGER,
			SeriesType INTEGER,
			SeasonFolder INTEGER,
			Seasons TEXT,
			QualityProfileId INTEGER,
			Path TEXT
		);
		INSERT INTO Series VALUES (1, 121361, 'Game of Thrones', 2011, 1, 0, 1, '[{"seasonNumber":1,"monitored":true}]', 1, '/tv/Game of Thrones');
	`)

	payload, err := NewSonarrReader(nil).ReadArchive(context.Background(), dir)
	if err != nil {
		t.Fatalf("ReadArchive nzbdrone.db: %v", err)
	}
	if len(payload.Shows) != 1 || payload.Shows[0].TvdbID != 121361 || payload.Shows[0].TmdbID != 0 {
		t.Fatalf("unexpected legacy show: %+v", payload.Shows)
	}
}

func TestSonarrReadLive(t *testing.T) {
	const apiKey = "SENTINEL_SONARR_LIVE_API_KEY"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("expected GET only, got %s %s", r.Method, r.URL.Path)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("X-Api-Key") != apiKey {
			http.Error(w, "unauthorized key="+r.Header.Get("X-Api-Key"), http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/api/v3/system/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "4.0.11.2680"})
		case "/api/v3/customformat":
			_, _ = w.Write([]byte(`[{"id":1,"name":"Season Pack Bonus","includeCustomFormatWhenRenaming":false,"specifications":[{"name":"Season Pack","implementation":"ReleaseTypeSpecification","negate":false,"required":true,"fields":[{"name":"value","value":3}]}]}]`))
		case "/api/v3/qualityprofile":
			_, _ = w.Write([]byte(`[{"id":1,"name":"Remux TV","upgradeAllowed":true,"cutoff":20,"minFormatScore":0,"cutoffFormatScore":100,"items":[{"quality":{"id":20,"name":"Bluray-1080p Remux"},"allowed":true},{"quality":{"id":21,"name":"Bluray-2160p Remux"},"allowed":true}],"formatItems":[{"format":1,"name":"Season Pack Bonus","score":100}]}]`))
		case "/api/v3/rootfolder":
			_, _ = w.Write([]byte(`[{"id":1,"path":"/media/tv"}]`))
		case "/api/v3/config/naming":
			_, _ = w.Write([]byte(`{"renameEpisodes":true,"seriesFolderFormat":"{Series TitleYear}","seasonFolderFormat":"Season {season:00}","standardEpisodeFormat":"{Series TitleYear} - S{season:00}E{episode:00} - {Episode Title} [{Custom Formats}][{Quality Full}]","dailyEpisodeFormat":"{Series TitleYear} - {Air-Date}","animeEpisodeFormat":"{Series TitleYear} - {absolute:000}"}`))
		case "/api/v3/importlistexclusion":
			_, _ = w.Write([]byte(`[{"id":1,"tvdbId":73255,"title":"House"}]`))
		case "/api/v3/series":
			_, _ = w.Write([]byte(`[
				{"id":10,"tmdbId":1396,"tvdbId":81189,"imdbId":"tt0903747","title":"Breaking Bad","year":2008,"monitored":true,"seriesType":"standard","seasonFolder":true,"seasons":[{"seasonNumber":1,"monitored":true}],"qualityProfileId":1,"rootFolderPath":"/media/tv","path":"/media/tv/Breaking Bad"},
				{"id":11,"tmdbId":0,"tvdbId":328724,"title":"TVDB Only","year":2021,"monitored":true,"seriesType":"anime","seasonFolder":true,"seasons":[{"seasonNumber":1,"monitored":true}],"qualityProfileId":1,"rootFolderPath":"/media/tv","path":"/media/tv/TVDB Only"}
			]`))
		case "/api/v3/episode":
			switch r.URL.Query().Get("seriesId") {
			case "10":
				_, _ = w.Write([]byte(`[
					{"id":101,"seriesId":10,"seasonNumber":1,"episodeNumber":1,"title":"Pilot","monitored":true,"hasFile":true,"episodeFileId":501},
					{"id":102,"seriesId":10,"seasonNumber":1,"episodeNumber":2,"title":"Ep 2","monitored":false,"hasFile":true,"episodeFileId":501}
				]`))
			case "11":
				_, _ = w.Write([]byte(`[{"id":201,"seriesId":11,"seasonNumber":1,"episodeNumber":1,"absoluteEpisodeNumber":1,"title":"Ep 1","monitored":true,"hasFile":false,"episodeFileId":0}]`))
			default:
				_, _ = w.Write([]byte(`[]`))
			}
		case "/api/v3/episodefile":
			switch r.URL.Query().Get("seriesId") {
			case "10":
				_, _ = w.Write([]byte(`[{"id":501,"seriesId":10,"seasonNumber":1,"relativePath":"Season 01/BB.S01E01E02.mkv","path":"/media/tv/Breaking Bad/Season 01/BB.S01E01E02.mkv","size":14000000000,"quality":{"quality":{"id":20,"name":"Bluray-1080p Remux"}},"releaseGroup":"FraMeSToR","sceneName":"BB.S01E01E02.1080p.REMUX-FraMeSToR"}]`))
			default:
				_, _ = w.Write([]byte(`[]`))
			}
		case "/api/v3/blocklist":
			_, _ = w.Write([]byte(`{"page":1,"pageSize":1000,"totalRecords":1,"records":[{"id":1,"seriesId":10,"episodeIds":[101,102],"sourceTitle":"BB.S01E01E02.BAD","protocol":"torrent","torrentInfoHash":"0123456789ABCDEF0123456789ABCDEF01234567","message":"bad"}]}`))
		case "/api/v3/importlist":
			_, _ = w.Write([]byte(`[{"id":1,"name":"Alice Trakt","implementation":"TraktListImport","enableAutomaticAdd":true,"qualityProfileId":1,"rootFolderPath":"/media/tv","shouldMonitor":"future","searchForMissingEpisodes":true,"minRefreshInterval":"06:00:00","fields":[{"name":"username","value":"alice"},{"name":"listname","value":"top-shows"},{"name":"accessToken","value":"SENTINEL_SONARR_TRAKT_TOKEN"}]}]`))
		case "/api/v3/indexer":
			_, _ = w.Write([]byte(`[{"id":1,"name":"1337x","implementation":"Torznab","protocol":"torrent","fields":[{"name":"baseUrl","value":"http://prowlarr:9696/1"},{"name":"apiPath","value":"/api"},{"name":"apiKey","value":"SENTINEL_SONARR_TORZNAB_KEY"},{"name":"categories","value":[5000]}]}]`))
		case "/api/v3/downloadclient":
			_, _ = w.Write([]byte(`[{"id":1,"name":"qBit","implementation":"QBittorrent","protocol":"torrent","enable":true,"fields":[{"name":"host","value":"qbittorrent"},{"name":"port","value":8080},{"name":"username","value":"admin"},{"name":"password","value":"SENTINEL_SONARR_QBIT_PASS"},{"name":"tvCategory","value":"tv-sonarr"}]}]`))
		case "/api/v3/remotepathmapping":
			_, _ = w.Write([]byte(`[{"id":1,"host":"qbittorrent","remotePath":"/dl/tv/","localPath":"/data/tv/"}]`))
		case "/api/v3/notification":
			_, _ = w.Write([]byte(`[{"id":1,"name":"Telegram","implementation":"Telegram","onGrab":true,"onDownload":true,"onSeriesAdd":true,"onImportFailure":true,"fields":[{"name":"botToken","value":"SENTINEL_SONARR_TG_BOT"},{"name":"chatId","value":"-100123456"}]}]`))
		case "/api/v3/tag":
			_, _ = w.Write([]byte(`[{"id":1,"label":"anime"}]`))
		case "/api/v3/delayprofile":
			_, _ = w.Write([]byte(`[{"id":1}]`))
		case "/api/v3/releaseprofile":
			_, _ = w.Write([]byte(`[{"id":1}]`))
		case "/api/v3/history":
			_, _ = w.Write([]byte(`{"totalRecords":5,"records":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	reader := NewSonarrReader(srv.Client())
	payload, err := reader.ReadLive(context.Background(), LiveSourceRequest{
		SourceApp: SourceSonarr,
		URL:       srv.URL,
		APIKey:    apiKey,
	})
	if err != nil {
		t.Fatalf("ReadLive: %v", err)
	}

	if err := AssertNoSecrets(payload, sonarrTestSentinelSecrets...); err != nil {
		t.Fatalf("live Sonarr payload leaked secret: %v", err)
	}
	if payload.SourceVersion != "4.0.11.2680" {
		t.Fatalf("SourceVersion = %q, want 4.0.11.2680", payload.SourceVersion)
	}
	if len(payload.Shows) != 2 {
		t.Fatalf("len(Shows) = %d, want 2", len(payload.Shows))
	}
	if len(payload.Shows[0].EpisodeFiles) != 1 || !reflect.DeepEqual(payload.Shows[0].EpisodeFiles[0].EpisodeNumbers, []int{1, 2}) || payload.Shows[0].EpisodeFiles[0].QualityID != 11 {
		t.Fatalf("unexpected live multi-episode file: %+v", payload.Shows[0].EpisodeFiles)
	}
	if payload.Shows[1].TmdbID != 0 || payload.Shows[1].TvdbID != 328724 {
		t.Fatalf("unexpected TVDB-only show: %+v", payload.Shows[1])
	}
	if len(payload.QualityProfiles) != 1 || payload.QualityProfiles[0].Cutoff != 11 {
		t.Fatalf("unexpected live Sonarr profile: %+v", payload.QualityProfiles)
	}

	// Verify API key is scrubbed from error text even if echoed by server.
	_, err = reader.ReadLive(context.Background(), LiveSourceRequest{
		SourceApp: SourceSonarr,
		URL:       srv.URL,
		APIKey:    "SENTINEL_BAD_SONARR_KEY",
	})
	if err == nil {
		t.Fatalf("expected error on bad API key")
	}
	if strings.Contains(err.Error(), "SENTINEL_BAD_SONARR_KEY") {
		t.Fatalf("error leaked API key: %v", err)
	}
}

func TestSonarrReadArchiveCorruptRowsResilience(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "sonarr.db")
	sonarrTestBuildSQLiteFromSQL(t, dbPath, `
		CREATE TABLE Series (Id INTEGER PRIMARY KEY, TvdbId INTEGER, TmdbId INTEGER, Title TEXT, Year INTEGER, Monitored INTEGER, SeriesType INTEGER, SeasonFolder INTEGER, Seasons TEXT, QualityProfileId INTEGER, Path TEXT);
		CREATE TABLE Episodes (Id INTEGER PRIMARY KEY, SeriesId INTEGER, SeasonNumber INTEGER, EpisodeNumber INTEGER, EpisodeFileId INTEGER, Title TEXT, Monitored INTEGER);
		CREATE TABLE EpisodeFiles (Id INTEGER PRIMARY KEY, SeriesId INTEGER, SeasonNumber INTEGER, RelativePath TEXT, Size INTEGER, Quality TEXT, ReleaseGroup TEXT, SceneName TEXT);
		CREATE TABLE Blocklist (Id INTEGER PRIMARY KEY, SeriesId INTEGER, EpisodeIds TEXT, SourceTitle TEXT, Protocol INTEGER, Message TEXT, TorrentInfoHash TEXT);
		CREATE TABLE QualityProfiles (Id INTEGER PRIMARY KEY, Name TEXT, Cutoff INTEGER, Items TEXT, UpgradeAllowed INTEGER, MinFormatScore INTEGER, CutoffFormatScore INTEGER, FormatItems TEXT);

		INSERT INTO Series VALUES (1, 81189, 1396, 'Breaking Bad', 2008, 1, 0, 1, '{corrupt-seasons', 1, '/tv/BB');
		INSERT INTO Series VALUES (2, 0, 0, 'No IDs Show', 2020, 1, 0, 1, '[]', 1, '/tv/NoIDs');
		INSERT INTO Episodes VALUES (10, 1, 1, 1, 50, 'Pilot', 1);
		INSERT INTO EpisodeFiles VALUES (50, 1, 1, 's01e01.mkv', 500, '{corrupt-quality', 'GRP', 'scene');
		INSERT INTO Blocklist VALUES (1, 1, '{corrupt-epids', 'BB.BAD', 2, 'msg', '0123456789ABCDEF0123456789ABCDEF01234567');
		INSERT INTO QualityProfiles VALUES (1, 'Broken QP', 20, '{corrupt-items', 1, 0, 0, '[]');
	`)

	payload, err := NewSonarrReader(nil).ReadArchive(context.Background(), dir)
	if err != nil {
		t.Fatalf("ReadArchive should degrade cleanly on corrupt rows, got error: %v", err)
	}
	if len(payload.Shows) != 1 || len(payload.Shows[0].EpisodeFiles) != 1 {
		t.Fatalf("expected valid show and episode file preserved: %+v", payload.Shows)
	}
	if len(payload.Blocklist) != 1 || payload.Blocklist[0].CanonicalHash != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("expected blocklist hash preserved despite corrupt EpisodeIds: %+v", payload.Blocklist)
	}
	if len(payload.Warnings) < 5 {
		t.Fatalf("expected >=5 resilience warnings, got %d: %+v", len(payload.Warnings), payload.Warnings)
	}
}
