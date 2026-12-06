CREATE TABLE import_lists (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    kind TEXT NOT NULL,
    source TEXT NOT NULL DEFAULT '',
    media_type TEXT NOT NULL CHECK (media_type IN ('movie', 'show')),
    enabled INTEGER NOT NULL DEFAULT 1,
    quality_profile_id INTEGER NOT NULL DEFAULT 0,
    root_folder_path TEXT NOT NULL DEFAULT '',
    monitor TEXT NOT NULL DEFAULT 'all',
    search_on_add INTEGER NOT NULL DEFAULT 1,
    sync_interval_minutes INTEGER NOT NULL DEFAULT 360 CHECK (sync_interval_minutes >= 15),
    next_sync_at TEXT NOT NULL,
    last_sync_at TEXT NOT NULL DEFAULT '',
    last_status TEXT NOT NULL DEFAULT 'pending',
    last_error TEXT NOT NULL DEFAULT '',
    last_found INTEGER NOT NULL DEFAULT 0,
    last_added INTEGER NOT NULL DEFAULT 0,
    last_existing INTEGER NOT NULL DEFAULT 0,
    last_excluded INTEGER NOT NULL DEFAULT 0,
    last_unresolved INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX idx_import_lists_due ON import_lists (enabled, next_sync_at);

-- Same table as the Radarr/Sonarr-compatible exclusions API, so one list backs both.
CREATE TABLE IF NOT EXISTS import_exclusions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    media_type TEXT NOT NULL CHECK (media_type IN ('movie', 'show')),
    tmdb_id INTEGER NOT NULL DEFAULT 0,
    tvdb_id INTEGER NOT NULL DEFAULT 0,
    title TEXT NOT NULL DEFAULT '',
    year INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    UNIQUE (media_type, tmdb_id, tvdb_id)
);

CREATE TABLE import_list_credentials (
    provider TEXT PRIMARY KEY CHECK (provider IN ('trakt', 'plex')),
    client_id TEXT NOT NULL DEFAULT '',
    client_secret TEXT NOT NULL DEFAULT '',
    access_token TEXT NOT NULL DEFAULT '',
    refresh_token TEXT NOT NULL DEFAULT '',
    expires_at TEXT NOT NULL DEFAULT '',
    device_code TEXT NOT NULL DEFAULT '',
    user_code TEXT NOT NULL DEFAULT '',
    verification_url TEXT NOT NULL DEFAULT '',
    device_expires_at TEXT NOT NULL DEFAULT '',
    poll_interval_seconds INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL
);
