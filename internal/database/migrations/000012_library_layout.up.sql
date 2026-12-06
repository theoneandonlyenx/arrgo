CREATE TABLE root_folders (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    media_type TEXT NOT NULL CHECK (media_type IN ('movie', 'show')),
    path TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
INSERT INTO root_folders (media_type, path)
    SELECT 'movie', value FROM settings WHERE key = 'movies_path' AND value <> '';
INSERT OR IGNORE INTO root_folders (media_type, path)
    SELECT 'show', value FROM settings WHERE key = 'shows_path' AND value <> '';

ALTER TABLE shows ADD COLUMN series_type TEXT NOT NULL DEFAULT 'standard'
    CHECK (series_type IN ('standard', 'daily', 'anime'));

CREATE TABLE rename_jobs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    kind TEXT NOT NULL CHECK (kind IN ('rename', 'move')),
    media_type TEXT NOT NULL CHECK (media_type IN ('movie', 'show')),
    title_id INTEGER NOT NULL DEFAULT 0,
    target_root TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN ('pending', 'running', 'done', 'failed')),
    error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE rename_job_items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    job_id INTEGER NOT NULL REFERENCES rename_jobs(id) ON DELETE CASCADE,
    imported_file_id INTEGER NOT NULL REFERENCES fulfillment_imported_media_files(id) ON DELETE CASCADE,
    old_path TEXT NOT NULL,
    new_path TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('pending', 'done', 'failed', 'skipped')),
    error TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL,
    UNIQUE (job_id, imported_file_id)
);
CREATE INDEX rename_job_items_job ON rename_job_items(job_id, state);
