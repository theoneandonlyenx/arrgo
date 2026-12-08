-- Real-schema Radarr v5 SQLite fixture for deterministic migration tests.
-- Sentinel secret values in this fixture must NEVER appear in any snapshot payload or summary.

CREATE TABLE VersionInfo (
    Version INTEGER NOT NULL,
    AppliedOn DATETIME,
    Description TEXT
);

CREATE TABLE MovieMetadata (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    TmdbId INTEGER NOT NULL,
    ImdbId TEXT,
    Title TEXT NOT NULL,
    CleanTitle TEXT,
    SortTitle TEXT,
    Status INTEGER NOT NULL DEFAULT 0,
    Year INTEGER NOT NULL DEFAULT 0,
    OriginalTitle TEXT
);

CREATE TABLE Movies (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    Path TEXT NOT NULL,
    Monitored INTEGER NOT NULL DEFAULT 1,
    QualityProfileId INTEGER NOT NULL DEFAULT 1,
    Added DATETIME,
    Tags TEXT,
    AddOptions TEXT,
    MovieFileId INTEGER NOT NULL DEFAULT 0,
    MinimumAvailability INTEGER NOT NULL DEFAULT 3,
    MovieMetadataId INTEGER NOT NULL,
    RootFolderPath TEXT
);

CREATE TABLE MovieFiles (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    MovieId INTEGER NOT NULL,
    RelativePath TEXT NOT NULL,
    Size INTEGER NOT NULL DEFAULT 0,
    DateAdded DATETIME,
    SceneName TEXT,
    ReleaseGroup TEXT,
    Quality TEXT NOT NULL,
    Edition TEXT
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
    RenameMovies INTEGER NOT NULL DEFAULT 1,
    ReplaceIllegalCharacters INTEGER NOT NULL DEFAULT 1,
    StandardMovieFormat TEXT NOT NULL,
    MovieFolderFormat TEXT NOT NULL
);

CREATE TABLE ImportExclusions (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    TmdbId INTEGER NOT NULL,
    MovieTitle TEXT,
    MovieYear INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE Blocklist (
    Id INTEGER PRIMARY KEY AUTOINCREMENT,
    MovieId INTEGER NOT NULL,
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
    Enabled INTEGER NOT NULL DEFAULT 1,
    EnableAuto INTEGER NOT NULL DEFAULT 1,
    RootFolderPath TEXT,
    QualityProfileId INTEGER NOT NULL DEFAULT 1,
    ShouldMonitor TEXT,
    SearchOnAdd INTEGER NOT NULL DEFAULT 0,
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
    OnMovieAdded INTEGER NOT NULL DEFAULT 0,
    OnMovieDelete INTEGER NOT NULL DEFAULT 0,
    OnMovieFileDelete INTEGER NOT NULL DEFAULT 0,
    OnMovieFileDeleteForUpgrade INTEGER NOT NULL DEFAULT 0,
    OnHealthIssue INTEGER NOT NULL DEFAULT 0,
    IncludeHealthWarnings INTEGER NOT NULL DEFAULT 0,
    OnApplicationUpdate INTEGER NOT NULL DEFAULT 0,
    OnManualInteractionRequired INTEGER NOT NULL DEFAULT 0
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
    MovieId INTEGER NOT NULL,
    SourceTitle TEXT NOT NULL,
    EventType INTEGER NOT NULL
);

INSERT INTO VersionInfo (Version, AppliedOn, Description) VALUES (238, '2026-01-01T00:00:00Z', 'radarr_v5_fixture');

INSERT INTO RootFolders (Id, Path) VALUES (1, '/media/movies');

INSERT INTO NamingConfig (Id, RenameMovies, ReplaceIllegalCharacters, StandardMovieFormat, MovieFolderFormat) VALUES (
    1,
    1,
    1,
    '{Movie CleanTitle:90} ({Release Year}) {Edition Tags} [{Custom Formats}][{Quality Full} {Quality Proper}][{MediaInfo AudioCodec} {MediaInfo AudioChannels}]-{Release Group}',
    '{Movie CleanTitle} ({Release Year}) {tmdb-{TmdbId}}'
);

INSERT INTO CustomFormats (Id, Name, Specifications, IncludeCustomFormatWhenRenaming) VALUES
(1, 'Remux Tier 01', '[{"name":"Remux","implementation":"QualityModifierSpecification","negate":false,"required":true,"fields":{"value":5}},{"name":"FraMeSToR","implementation":"ReleaseGroupSpecification","negate":false,"required":false,"fields":{"value":"^FraMeSToR$"}}]', 1),
(2, 'HDR10', '[{"name":"HDR","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"fields":{"value":"\\bHDR10\\b"}}]', 0),
(3, 'Unsupported Custom Spec', '[{"name":"Unknown","implementation":"FutureUnknownSpecification","negate":false,"required":true,"fields":{"value":1}}]', 0);

INSERT INTO QualityProfiles (Id, Name, Cutoff, Items, UpgradeAllowed, MinFormatScore, CutoffFormatScore, FormatItems) VALUES
(1, 'Remux-2160p', 31, '[{"quality":22,"allowed":true},{"id":1001,"name":"WEB 1080p","allowed":true,"items":[{"quality":3,"allowed":true},{"quality":15,"allowed":true}]},{"quality":30,"allowed":true},{"quality":31,"allowed":true}]', 1, 100, 1500, '[{"format":1,"score":1500},{"format":2,"score":500},{"format":3,"score":0}]'),
(2, 'HD-1080p', 1002, '[{"id":1002,"name":"WEB 1080p","allowed":true,"items":[{"quality":3,"allowed":true},{"quality":15,"allowed":true}]},{"quality":7,"allowed":false}]', 0, 0, 0, '[]');

INSERT INTO MovieMetadata (Id, TmdbId, ImdbId, Title, Year) VALUES
(10, 603, 'tt0133093', 'The Matrix', 1999),
(11, 157336, 'tt0816692', 'Interstellar', 2014),
(12, 693134, 'tt15239678', 'Dune: Part Two', 2024),
(13, 0, '', 'Corrupt No TMDb Movie', 2000);

INSERT INTO Movies (Id, Path, Monitored, QualityProfileId, MovieFileId, MinimumAvailability, MovieMetadataId, RootFolderPath) VALUES
(100, '/media/movies/The Matrix (1999)', 1, 1, 200, 3, 10, '/media/movies'),
(101, '/media/movies/Interstellar (2014)', 1, 1, 201, 3, 11, ''),
(102, '/media/movies/Dune Part Two (2024)', 1, 2, 0, 2, 12, '/media/movies'),
(103, '/media/movies/Corrupt (2000)', 0, 1, 0, 1, 13, '/media/movies');

INSERT INTO MovieFiles (Id, MovieId, RelativePath, Size, SceneName, ReleaseGroup, Quality, Edition) VALUES
(200, 100, 'The.Matrix.1999.1080p.Remux.mkv', 32000000000, 'The.Matrix.1999.1080p.BluRay.REMUX.AVC.DTS-HD.MA.5.1-FraMeSToR', 'FraMeSToR', '{"quality":30,"revision":{"version":1,"real":0,"isRepack":false}}', ''),
(201, 101, 'Interstellar.2014.IMAX.2160p.Remux.mkv', 78000000000, 'Interstellar.2014.IMAX.2160p.UHD.BluRay.REMUX.HDR.HEVC-EPSiLON', 'EPSiLON', '{"quality":31,"revision":{"version":1,"real":0,"isRepack":false}}', 'IMAX Edition');

INSERT INTO ImportExclusions (Id, TmdbId, MovieTitle, MovieYear) VALUES
(1, 550, 'Fight Club', 1999);

INSERT INTO Blocklist (Id, MovieId, SourceTitle, Protocol, Message, TorrentInfoHash) VALUES
(1, 100, 'The.Matrix.1999.BAD.REMUX-FAKE', 2, 'Corrupt video stream', 'ABCDEF0123456789ABCDEF0123456789ABCDEF01'),
(2, 100, 'The.Matrix.1999.NOHASH-GRP', 2, 'Failed import', ''),
(3, 101, 'Interstellar.2014.NZB-GRP', 1, 'Incomplete articles', '');

INSERT INTO ImportLists (Id, Name, Implementation, Settings, Enabled, EnableAuto, RootFolderPath, QualityProfileId, ShouldMonitor, SearchOnAdd, MinRefreshInterval) VALUES
(1, 'My Trakt Watchlist', 'TraktUserImport', '{"traktListType":0,"accessToken":"SENTINEL_RADARR_TRAKT_TOKEN","refreshToken":"SENTINEL_RADARR_TRAKT_REFRESH"}', 1, 1, '/media/movies', 1, 'movieOnly', 1, '06:00:00'),
(2, 'IMDb Sci-Fi', 'IMDbListImport', '{"listId":"ls12345678"}', 1, 1, '/media/movies', 2, 'movieOnly', 0, '12:00:00'),
(3, 'Star Wars Collection', 'TMDbCollectionImport', '{"collectionId":"10"}', 1, 1, '/media/movies', 1, 'none', 0, '06:00:00'),
(4, 'Plex Watchlist', 'PlexImport', '{"accessToken":"SENTINEL_RADARR_PLEX_TOKEN"}', 1, 1, '/media/movies', 1, 'movieOnly', 1, '06:00:00'),
(5, 'StevenLu Popular', 'StevenLuImport', '{"source":0}', 1, 1, '/media/movies', 1, 'movieOnly', 0, '12:00:00');

INSERT INTO Indexers (Id, Name, Implementation, Settings, ConfigContract) VALUES
(1, '1337x (Prowlarr)', 'Torznab', '{"baseUrl":"http://prowlarr:9696/1/","apiPath":"/api","apiKey":"SENTINEL_RADARR_TORZNAB_KEY","cookie":"SENTINEL_RADARR_COOKIE","categories":[2000,2040]}', 'TorznabSettings'),
(2, 'Nyaa Direct', 'Nyaa', '{"baseUrl":"https://nyaa.si","categories":[2000]}', 'NyaaSettings'),
(3, 'NZBgeek', 'Newznab', '{"baseUrl":"https://api.nzbgeek.info","apiKey":"SENTINEL_RADARR_NZB_KEY","categories":[2000]}', 'NewznabSettings'),
(4, 'PrivateTracker', 'IPTorrents', '{"baseUrl":"https://iptorrents.example","cookie":"SENTINEL_RADARR_PRIVATE_COOKIE"}', 'IPTorrentsSettings');

INSERT INTO DownloadClients (Id, Enable, Name, Implementation, Settings, ConfigContract) VALUES
(1, 1, 'qBittorrent', 'QBittorrent', '{"host":"qbittorrent","port":8080,"useSsl":false,"username":"admin","password":"SENTINEL_RADARR_QBIT_PASS","movieCategory":"movies"}', 'QBittorrentSettings'),
(2, 1, 'SABnzbd', 'Sabnzbd', '{"host":"sabnzbd","port":8080,"apiKey":"SENTINEL_RADARR_SAB_KEY","movieCategory":"movies"}', 'SabnzbdSettings'),
(3, 1, 'rTorrent Box', 'RTorrent', '{"host":"rtorrent","port":8000,"password":"SENTINEL_RADARR_RTORRENT_PASS"}', 'RTorrentSettings');

INSERT INTO RemotePathMappings (Id, Host, RemotePath, LocalPath) VALUES
(1, 'qbittorrent', '/downloads/complete/', '/data/downloads/');

INSERT INTO Notifications (Id, Name, Implementation, Settings, OnGrab, OnDownload, OnUpgrade, OnRename, OnMovieAdded, OnMovieDelete, OnMovieFileDelete, OnMovieFileDeleteForUpgrade, OnHealthIssue, IncludeHealthWarnings, OnApplicationUpdate, OnManualInteractionRequired) VALUES
(1, 'Discord Alerts', 'Discord', '{"webHookUrl":"https://discord.com/api/webhooks/123/SENTINEL_RADARR_DISCORD_HOOK","username":"RadarrBot","avatar":"https://example.com/icon.png"}', 1, 1, 1, 0, 1, 0, 1, 1, 1, 1, 0, 1),
(2, 'Bazarr Webhook', 'Webhook', '{"url":"http://bazarr:6767/api/webhook","method":1,"username":"hookuser","password":"SENTINEL_RADARR_WEBHOOK_PASS"}', 0, 1, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0),
(3, 'Jellyfin Refresh', 'MediaBrowser', '{"host":"jellyfin","port":8096,"useSsl":false,"apiKey":"SENTINEL_RADARR_JELLYFIN_KEY","updateLibrary":true}', 0, 1, 1, 1, 0, 1, 1, 0, 0, 0, 0, 0),
(4, 'Legacy Email', 'Email', '{"server":"smtp.example.com","port":587,"username":"radarr","password":"SENTINEL_RADARR_EMAIL_PASS"}', 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0);

INSERT INTO Tags (Id, Label) VALUES (1, '4k'), (2, 'anime');
INSERT INTO DelayProfiles (Id, EnableUsenet, EnableTorrent, PreferredProtocol) VALUES (1, 1, 1, 2);
INSERT INTO ReleaseProfiles (Id, Name, Enabled, Required, Ignored) VALUES (1, 'No Cam', 1, '[]', '["CAM"]');
INSERT INTO History (Id, MovieId, SourceTitle, EventType) VALUES
(1, 100, 'The.Matrix.1999.1080p.Remux', 1),
(2, 100, 'The.Matrix.1999.1080p.Remux', 3),
(3, 101, 'Interstellar.2014.2160p.Remux', 1);
