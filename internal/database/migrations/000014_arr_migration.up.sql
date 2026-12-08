ALTER TABLE notifications ADD COLUMN enabled BOOLEAN NOT NULL DEFAULT 1;

-- SQLite cannot drop a NOT NULL constraint in place: rebuild
-- fulfillment_release_blacklists so migrated blocklist entries without a local
-- download attempt can store NULL originating_attempt_id.
CREATE TABLE fulfillment_release_blacklists_new (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    intent_id INTEGER NOT NULL REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    canonical_hash TEXT NOT NULL,
    originating_attempt_id INTEGER REFERENCES fulfillment_download_attempts(id) ON DELETE CASCADE,
    classification_reason TEXT NOT NULL,
    expires_at TEXT,
    actor TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (intent_id, canonical_hash),
    UNIQUE (originating_attempt_id)
);
INSERT INTO fulfillment_release_blacklists_new (id, intent_id, canonical_hash, originating_attempt_id, classification_reason, expires_at, actor, created_at)
    SELECT id, intent_id, canonical_hash, originating_attempt_id, classification_reason, expires_at, actor, created_at FROM fulfillment_release_blacklists;
DROP TABLE fulfillment_release_blacklists;
ALTER TABLE fulfillment_release_blacklists_new RENAME TO fulfillment_release_blacklists;
CREATE INDEX idx_fulfillment_blacklists_intent_expiry
    ON fulfillment_release_blacklists (intent_id, expires_at, canonical_hash);

-- SQLite cannot alter a CHECK constraint: rebuild the work table so the
-- global migration apply job may use the zero intent.
CREATE TABLE fulfillment_work_items_new (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    kind TEXT NOT NULL,
    intent_id INTEGER NOT NULL CHECK (
        intent_id > 0 OR (intent_id = 0 AND kind IN ('downloader.reconcile', 'library.scan', 'seerr.reconcile', 'downloader.tracker_sync', 'shows.watch_order_scheduling', 'subtitles.provider_health', 'fulfillment.upgrade_search', 'migration.apply'))
    ),
    payload TEXT,
    state TEXT NOT NULL,
    run_at TEXT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 3,
    lease_until TEXT,
    last_error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
INSERT INTO fulfillment_work_items_new (id, kind, intent_id, payload, state, run_at, attempts, max_attempts, lease_until, last_error, created_at, updated_at)
    SELECT id, kind, intent_id, payload, state, run_at, attempts, max_attempts, lease_until, last_error, created_at, updated_at FROM fulfillment_work_items;
DROP TABLE fulfillment_work_items;
ALTER TABLE fulfillment_work_items_new RENAME TO fulfillment_work_items;
CREATE INDEX idx_fulfillment_work_due ON fulfillment_work_items (state, run_at);
CREATE UNIQUE INDEX idx_fulfillment_work_active ON fulfillment_work_items (kind, intent_id) WHERE state IN ('work.pending','work.claimed');

CREATE TABLE migration_snapshots (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    source_app TEXT NOT NULL CHECK (source_app IN ('radarr','sonarr','prowlarr','bazarr','qbittorrent')),
    source_mode TEXT NOT NULL CHECK (source_mode IN ('api','archive')),
    source_label TEXT NOT NULL DEFAULT '',
    source_version TEXT NOT NULL DEFAULT '',
    payload TEXT NOT NULL,
    summary TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL
);

CREATE TABLE migration_batches (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    state TEXT NOT NULL CHECK (state IN ('pending','applying','completed','completed_with_errors','failed','undone')),
    snapshot_ids TEXT NOT NULL,
    selection TEXT NOT NULL,
    summary TEXT NOT NULL DEFAULT '{}',
    error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    completed_at TEXT,
    undone_at TEXT
);

CREATE TABLE migration_batch_items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    batch_id INTEGER NOT NULL REFERENCES migration_batches(id) ON DELETE CASCADE,
    item_kind TEXT NOT NULL CHECK (item_kind IN ('movie','show')),
    item_key TEXT NOT NULL,
    payload TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('pending','imported','existing','skipped','failed')),
    reason TEXT NOT NULL DEFAULT '',
    entity_id INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL,
    UNIQUE (batch_id, item_kind, item_key)
);
CREATE INDEX idx_migration_batch_items_pending ON migration_batch_items (batch_id, state, id);

CREATE TABLE migration_batch_rows (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    batch_id INTEGER NOT NULL REFERENCES migration_batches(id) ON DELETE CASCADE,
    entity_kind TEXT NOT NULL,
    entity_id TEXT NOT NULL,
    action TEXT NOT NULL CHECK (action IN ('created','updated')),
    created_fingerprint TEXT NOT NULL,
    previous_state TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    UNIQUE (batch_id, entity_kind, entity_id)
);
CREATE INDEX idx_migration_batch_rows_batch ON migration_batch_rows (batch_id, id DESC);
