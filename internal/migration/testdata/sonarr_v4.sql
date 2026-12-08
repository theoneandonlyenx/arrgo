-- Real-schema Sonarr v4 SQLite fixture for deterministic migration tests.
-- Sentinel secret values in this fixture must NEVER appear in any snapshot payload or summary.

CREATE TABLE VersionInfo (
    Version INTEGER NOT NULL,
    AppliedOn DATETIME,
    Description TEXT
);

CREATE TABLE Series (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    TvdbId INTEGER NOT NULL,
    TmdbId INTEGER DEFAULT 0,
    ImdbId TEXT,
    Title TEXT NOT NULL,
    Year INTEGER NOT NULL DEFAULT 0,
    Monitored INTEGER NOT NULL DEFAULT 1,
    SeriesType INTEGER NOT NULL DEFAULT 0,
    SeasonFolder INTEGER NOT NULL DEFAULT 1,
    Seasons TEXT NOT NULL DEFAULT '[]',
    QualityProfileId INTEGER NOT NULL DEFAULT 1,
    Path TEXT NOT NULL,
    RootFolderPath TEXT
);

CREATE TABLE Episodes (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    SeriesId INTEGER NOT NULL,
    SeasonNumber INTEGER NOT NULL,
    EpisodeNumber INTEGER NOT NULL,
    EpisodeFileId INTEGER NOT NULL DEFAULT 0,
    AbsoluteEpisodeNumber INTEGER,
    Title TEXT,
    AirDate TEXT,
    Monitored INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE EpisodeFiles (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    SeriesId INTEGER NOT NULL,
    SeasonNumber INTEGER NOT NULL,
    RelativePath TEXT NOT NULL,
    Size INTEGER NOT NULL DEFAULT 0,
    DateAdded DATETIME,
    SceneName TEXT,
    ReleaseGroup TEXT,
    Quality TEXT NOT NULL
);

CREATE TABLE CustomFormats (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    Name TEXT NOT NULL,
    Specifications TEXT NOT NULL,
    IncludeCustomFormatWhenRenaming INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE QualityProfiles (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    Name TEXT NOT NULL,
    Cutoff INTEGER NOT NULL,
    Items TEXT NOT NULL,
    UpgradeAllowed INTEGER NOT NULL DEFAULT 1,
    MinFormatScore INTEGER NOT NULL DEFAULT 0,
    CutoffFormatScore INTEGER NOT NULL DEFAULT 0,
    FormatItems TEXT NOT NULL DEFAULT '[]'
);

CREATE TABLE RootFolders (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    Path TEXT NOT NULL
);

CREATE TABLE NamingConfig (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    RenameEpisodes INTEGER NOT NULL DEFAULT 1,
    ReplaceIllegalCharacters INTEGER NOT NULL DEFAULT 1,
    StandardEpisodeFormat TEXT NOT NULL,
    DailyEpisodeFormat TEXT NOT NULL,
    AnimeEpisodeFormat TEXT NOT NULL,
    SeriesFolderFormat TEXT NOT NULL,
    SeasonFolderFormat TEXT NOT NULL
);

CREATE TABLE ImportListExclusions (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    TvdbId INTEGER NOT NULL,
    Title TEXT
);

CREATE TABLE Blocklist (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    SeriesId INTEGER NOT NULL,
    EpisodeIds TEXT NOT NULL,
    SourceTitle TEXT NOT NULL,
    Quality TEXT,
    Date DATETIME,
    PublishedDate DATETIME,
    Size INTEGER,
    Protocol INTEGER NOT NULL,
    Indexer TEXT,
    Message TEXT,
    TorrentInfoHash TEXT
);

CREATE TABLE ImportLists (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    Name TEXT NOT NULL,
    Implementation TEXT NOT NULL,
    Settings TEXT NOT NULL,
    ConfigContract TEXT,
    EnableAutomaticAdd INTEGER NOT NULL DEFAULT 1,
    RootFolderPath TEXT,
    QualityProfileId INTEGER NOT NULL DEFAULT 1,
    ShouldMonitor TEXT,
    SearchForMissingEpisodes INTEGER NOT NULL DEFAULT 0,
    MinRefreshInterval TEXT
);

CREATE TABLE Indexers (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    Name TEXT NOT NULL,
    Implementation TEXT NOT NULL,
    Settings TEXT NOT NULL,
    ConfigContract TEXT,
    EnableRss INTEGER NOT NULL DEFAULT 1,
    EnableAutomaticSearch INTEGER NOT NULL DEFAULT 1,
    EnableInteractiveSearch INTEGER NOT NULL DEFAULT 1,
    Priority INTEGER NOT NULL DEFAULT 25
);

CREATE TABLE DownloadClients (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    Enable INTEGER NOT NULL DEFAULT 1,
    Name TEXT NOT NULL,
    Implementation TEXT NOT NULL,
    Settings TEXT NOT NULL,
    ConfigContract TEXT,
    Priority INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE RemotePathMappings (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    Host TEXT NOT NULL,
    RemotePath TEXT NOT NULL,
    LocalPath TEXT NOT NULL
);

CREATE TABLE Notifications (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    Name TEXT NOT NULL,
    Implementation TEXT NOT NULL,
    Settings TEXT NOT NULL,
    ConfigContract TEXT,
    OnGrab INTEGER NOT NULL DEFAULT 0,
    OnDownload INTEGER NOT NULL DEFAULT 0,
    OnUpgrade INTEGER NOT NULL DEFAULT 0,
    OnRename INTEGER NOT NULL DEFAULT 0,
    OnSeriesAdd INTEGER NOT NULL DEFAULT 0,
    OnSeriesDelete INTEGER NOT NULL DEFAULT 0,
    OnEpisodeFileDelete INTEGER NOT NULL DEFAULT 0,
    OnEpisodeFileDeleteForUpgrade INTEGER NOT NULL DEFAULT 0,
    OnHealthIssue INTEGER NOT NULL DEFAULT 0,
    IncludeHealthWarnings INTEGER NOT NULL DEFAULT 0,
    OnApplicationUpdate INTEGER NOT NULL DEFAULT 0,
    OnManualInteractionRequired INTEGER NOT NULL DEFAULT 0,
    OnImportFailure INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE Tags (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    Label TEXT NOT NULL
);

CREATE TABLE DelayProfiles (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    EnableUsenet INTEGER NOT NULL DEFAULT 1,
    EnableTorrent INTEGER NOT NULL DEFAULT 1,
    PreferredProtocol INTEGER NOT NULL DEFAULT 2
);

CREATE TABLE ReleaseProfiles (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    Name TEXT,
    Enabled INTEGER NOT NULL DEFAULT 1,
    Required TEXT,
    Ignored TEXT
);

CREATE TABLE History (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    SeriesId INTEGER NOT NULL,
    EpisodeId INTEGER NOT NULL,
    SourceTitle TEXT NOT NULL,
    EventType INTEGER NOT NULL
);

INSERT INTO VersionInfo (Version, AppliedOn, Description) VALUES (208, '2026-01-01T00:00:00Z', 'sonarr_v4_fixture');

INSERT INTO RootFolders (Id, Path) VALUES (1, '/media/tv');

INSERT INTO NamingConfig (Id, RenameEpisodes, ReplaceIllegalCharacters, StandardEpisodeFormat, DailyEpisodeFormat, AnimeEpisodeFormat, SeriesFolderFormat, SeasonFolderFormat) VALUES (
    1,
    1,
    1,
    '{Series TitleYear} - S{season:00}E{episode:00} - {Episode Title:90} [{Custom Formats}][{Quality Full} {Quality Proper}][{MediaInfo VideoDynamicRangeType}]-{Release Group}',
    '{Series TitleYear} - {Air-Date} - {Episode Title} [{Quality Full}]',
    '{Series TitleYear} - S{season:00}E{episode:00} - {absolute:000} - {Episode Title} [{Quality Full}]',
    '{Series CleanTitleYear} {tvdb-{TvdbId}}',
    'Season {season:00}'
);

INSERT INTO CustomFormats (Id, Name, Specifications, IncludeCustomFormatWhenRenaming) VALUES
(1, 'Season Pack Bonus', '[{"name":"Season Pack","implementation":"ReleaseTypeSpecification","negate":false,"required":true,"fields":{"value":3}},{"name":"WEB-DL","implementation":"SourceSpecification","negate":false,"required":false,"fields":{"value":3}}]', 0),
(2, 'NTb Group', '[{"name":"NTb","implementation":"ReleaseGroupSpecification","negate":false,"required":true,"fields":{"value":"^NTb$"}}]', 1),
(3, 'Bad Sonarr Spec', '[{"name":"Unknown","implementation":"UnsupportedSonarrSpec","negate":false,"required":true,"fields":{"value":9}}]', 0);

-- Sonarr v4 quality IDs: 20 = Bluray-1080p Remux -> ArrGo 11, 21 = Bluray-2160p Remux -> ArrGo 15, 3/15 = WEB 1080p -> ArrGo 9.
INSERT INTO QualityProfiles (Id, Name, Cutoff, Items, UpgradeAllowed, MinFormatScore, CutoffFormatScore, FormatItems) VALUES
(1, 'Remux TV', 20, '[{"id":1001,"name":"WEB 1080p","allowed":true,"items":[{"quality":3,"allowed":true},{"quality":15,"allowed":true}]},{"quality":20,"allowed":true},{"quality":21,"allowed":true}]', 1, 0, 1000, '[{"format":1,"score":100},{"format":2,"score":1000}]');

INSERT INTO Series (Id, TvdbId, TmdbId, ImdbId, Title, Year, Monitored, SeriesType, SeasonFolder, Seasons, QualityProfileId, Path, RootFolderPath) VALUES
(10, 81189, 1396, 'tt0903747', 'Breaking Bad', 2008, 1, 0, 1, '[{"seasonNumber":1,"monitored":true},{"seasonNumber":2,"monitored":false}]', 1, '/media/tv/Breaking Bad (2008)', '/media/tv'),
(11, 328724, 0, 'tt7651892', 'TVDB Only Anime', 2021, 1, 2, 1, '[{"seasonNumber":1,"monitored":true}]', 1, '/media/tv/TVDB Only Anime (2021)', '');

INSERT INTO Episodes (Id, SeriesId, SeasonNumber, EpisodeNumber, EpisodeFileId, AbsoluteEpisodeNumber, Title, AirDate, Monitored) VALUES
(101, 10, 1, 1, 501, NULL, 'Pilot', '2008-01-20', 1),
(102, 10, 1, 2, 501, NULL, 'Cat''s in the Bag...', '2008-01-27', 0),
(103, 10, 1, 3, 502, NULL, '...And the Bag''s in the River', '2008-02-10', 1),
(104, 10, 2, 1, 0, NULL, 'Seven Thirty-Seven', '2009-03-08', 0),
(201, 11, 1, 1, 503, 1, 'Episode One', '2021-04-01', 1);

INSERT INTO EpisodeFiles (Id, SeriesId, SeasonNumber, RelativePath, Size, SceneName, ReleaseGroup, Quality) VALUES
(501, 10, 1, 'Season 01/Breaking.Bad.S01E01E02.1080p.Remux.mkv', 14500000000, 'Breaking.Bad.S01E01E02.1080p.BluRay.REMUX-FraMeSToR', 'FraMeSToR', '{"quality":20,"revision":{"version":1,"real":0,"isRepack":false}}'),
(502, 10, 1, 'Season 01/Breaking.Bad.S01E03.2160p.Remux.mkv', 21000000000, 'Breaking.Bad.S01E03.2160p.UHD.BluRay.REMUX-NTb', 'NTb', '{"quality":21,"revision":{"version":1,"real":0,"isRepack":false}}'),
(503, 11, 1, 'Season 01/Anime.S01E01.1080p.WEB-DL.mkv', 1400000000, 'Anime.01.1080p.WEB-DL-SubsPlease', 'SubsPlease', '{"quality":3,"revision":{"version":1,"real":0,"isRepack":false}}');

INSERT INTO ImportListExclusions (Id, TvdbId, Title) VALUES
(1, 73255, 'House');

INSERT INTO Blocklist (Id, SeriesId, EpisodeIds, SourceTitle, Protocol, Message, TorrentInfoHash) VALUES
(1, 10, '[101,102]', 'Breaking.Bad.S01E01E02.BAD-FAKE', 2, 'Blocked bad release', '0123456789ABCDEF0123456789ABCDEF01234567'),
(2, 10, '[103]', 'Breaking.Bad.S01E03.NOHASH-GRP', 2, 'No hash available', ''),
(3, 11, '[201]', 'Anime.01.NZB-GRP', 1, 'Usenet failure', '');

INSERT INTO ImportLists (Id, Name, Implementation, Settings, EnableAutomaticAdd, RootFolderPath, QualityProfileId, ShouldMonitor, SearchForMissingEpisodes, MinRefreshInterval) VALUES
(1, 'Alice Top Shows', 'TraktListImport', '{"username":"alice","listname":"top-shows","accessToken":"SENTINEL_SONARR_TRAKT_TOKEN"}', 1, '/media/tv', 1, 'future', 1, '06:00:00'),
(2, 'Plex Shows Watchlist', 'PlexImport', '{"accessToken":"SENTINEL_SONARR_PLEX_TOKEN"}', 1, '/media/tv', 1, 'all', 0, '06:00:00'),
(3, 'Sonarr Peer Sync', 'SonarrImport', '{"baseUrl":"http://other-sonarr:8989","apiKey":"SENTINEL_SONARR_PEER_KEY"}', 1, '/media/tv', 1, 'all', 0, '12:00:00');

INSERT INTO Indexers (Id, Name, Implementation, Settings, ConfigContract) VALUES
(1, '1337x (Prowlarr)', 'Torznab', '{"baseUrl":"http://prowlarr:9696/1/","apiPath":"/api","apiKey":"SENTINEL_SONARR_TORZNAB_KEY","categories":[5000,5040],"animeCategories":[5070]}', 'TorznabSettings'),
(2, 'EZTV Direct', 'Eztv', '{"baseUrl":"https://eztvx.to","categories":[5000]}', 'EztvSettings'),
(3, 'DrunkenSlug', 'Newznab', '{"baseUrl":"https://api.drunkenslug.com","apiKey":"SENTINEL_SONARR_NZB_KEY","categories":[5000]}', 'NewznabSettings');

INSERT INTO DownloadClients (Id, Enable, Name, Implementation, Settings, ConfigContract) VALUES
(1, 1, 'qBittorrent', 'QBittorrent', '{"host":"qbittorrent","port":8080,"useSsl":false,"username":"admin","password":"SENTINEL_SONARR_QBIT_PASS","tvCategory":"tv-sonarr"}', 'QBittorrentSettings'),
(2, 1, 'Deluge', 'Deluge', '{"host":"deluge","port":8112,"password":"SENTINEL_SONARR_DELUGE_PASS","tvCategory":"tv"}', 'DelugeSettings'),
(3, 1, 'NZBGet', 'Nzbget', '{"host":"nzbget","port":6789,"username":"nzbget","password":"SENTINEL_SONARR_NZBGET_PASS"}', 'NzbgetSettings');

INSERT INTO RemotePathMappings (Id, Host, RemotePath, LocalPath) VALUES
(1, 'qbittorrent', '/downloads/tv/', '/data/downloads/tv/');

INSERT INTO Notifications (Id, Name, Implementation, Settings, OnGrab, OnDownload, OnUpgrade, OnRename, OnSeriesAdd, OnSeriesDelete, OnEpisodeFileDelete, OnEpisodeFileDeleteForUpgrade, OnHealthIssue, IncludeHealthWarnings, OnApplicationUpdate, OnManualInteractionRequired, OnImportFailure) VALUES
(1, 'Telegram TV', 'Telegram', '{"botToken":"SENTINEL_SONARR_TG_BOT","chatId":"-100123456","topicId":"42","sendSilently":true}', 1, 1, 1, 0, 1, 1, 1, 1, 1, 0, 0, 1, 1),
(2, 'Ntfy TV', 'Ntfy', '{"serverUrl":"https://ntfy.sh","topics":["arrgo-tv"],"priority":4,"accessToken":"SENTINEL_SONARR_NTFY_TOKEN"}', 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0),
(3, 'Pushover TV', 'Pushover', '{"apiKey":"SENTINEL_SONARR_PO_API","userKey":"SENTINEL_SONARR_PO_USER","devices":["iphone"],"priority":1,"sound":"magic"}', 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0),
(4, 'Slack Legacy', 'Slack', '{"webHookUrl":"https://hooks.slack.com/services/SENTINEL_SONARR_SLACK_HOOK"}', 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0);

INSERT INTO Tags (Id, Label) VALUES (1, 'anime'), (2, 'hdr'), (3, 'priority');
INSERT INTO DelayProfiles (Id, EnableUsenet, EnableTorrent, PreferredProtocol) VALUES (1, 1, 1, 2);
INSERT INTO ReleaseProfiles (Id, Name, Enabled, Required, Ignored) VALUES (1, 'Prefer x265', 1, '[]', '[]'), (2, 'Block Hindi', 1, '[]', '["Hindi"]');
INSERT INTO History (Id, SeriesId, EpisodeId, SourceTitle, EventType) VALUES
(1, 10, 101, 'Breaking.Bad.S01E01E02.1080p.Remux', 1),
(2, 10, 101, 'Breaking.Bad.S01E01E02.1080p.Remux', 3),
(3, 10, 103, 'Breaking.Bad.S01E03.2160p.Remux', 1),
(4, 11, 201, 'Anime.01.1080p.WEB-DL', 3);
