-- One row per title folder (or loose movie file) found under a media root.
-- Rows are keyed by path so re-scans keep the user's review decisions.
CREATE TABLE library_import_items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    media_type TEXT NOT NULL CHECK (media_type IN ('movie','show')),
    root_path TEXT NOT NULL,
    path TEXT NOT NULL UNIQUE,
    files TEXT NOT NULL DEFAULT '[]',
    state TEXT NOT NULL CHECK (state IN ('unmatched','matched','skipped','queued','imported','failed')),
    match_tmdb_id INTEGER NOT NULL DEFAULT 0,
    match_title TEXT NOT NULL DEFAULT '',
    match_year INTEGER NOT NULL DEFAULT 0,
    match_poster TEXT NOT NULL DEFAULT '',
    match_source TEXT NOT NULL DEFAULT '',
    confidence TEXT NOT NULL DEFAULT '',
    alternatives TEXT NOT NULL DEFAULT '[]',
    quality_profile_id INTEGER NOT NULL DEFAULT 0,
    monitored BOOLEAN NOT NULL DEFAULT 1,
    monitoring_mode TEXT NOT NULL DEFAULT '',
    intent_id INTEGER NOT NULL DEFAULT 0,
    reason TEXT NOT NULL DEFAULT '',
    imported_files INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX idx_library_import_items_state ON library_import_items(state);
