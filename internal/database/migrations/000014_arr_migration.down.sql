DROP TABLE migration_batch_rows;
DROP TABLE migration_batch_items;
DROP TABLE migration_batches;
DROP TABLE migration_snapshots;

DELETE FROM fulfillment_work_items WHERE kind = 'migration.apply';
CREATE TABLE fulfillment_work_items_old (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    kind TEXT NOT NULL,
    intent_id INTEGER NOT NULL CHECK (
        intent_id > 0 OR (intent_id = 0 AND kind IN ('downloader.reconcile', 'library.scan', 'seerr.reconcile', 'downloader.tracker_sync', 'shows.watch_order_scheduling', 'subtitles.provider_health', 'fulfillment.upgrade_search'))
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
INSERT INTO fulfillment_work_items_old (id, kind, intent_id, payload, state, run_at, attempts, max_attempts, lease_until, last_error, created_at, updated_at)
    SELECT id, kind, intent_id, payload, state, run_at, attempts, max_attempts, lease_until, last_error, created_at, updated_at FROM fulfillment_work_items;
DROP TABLE fulfillment_work_items;
ALTER TABLE fulfillment_work_items_old RENAME TO fulfillment_work_items;
CREATE INDEX idx_fulfillment_work_due ON fulfillment_work_items (state, run_at);
CREATE UNIQUE INDEX idx_fulfillment_work_active ON fulfillment_work_items (kind, intent_id) WHERE state IN ('work.pending','work.claimed');

DELETE FROM fulfillment_release_blacklists WHERE originating_attempt_id IS NULL;
CREATE TABLE fulfillment_release_blacklists_old (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    intent_id INTEGER NOT NULL REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    canonical_hash TEXT NOT NULL,
    originating_attempt_id INTEGER NOT NULL REFERENCES fulfillment_download_attempts(id) ON DELETE CASCADE,
    classification_reason TEXT NOT NULL,
    expires_at TEXT,
    actor TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (intent_id, canonical_hash),
    UNIQUE (originating_attempt_id)
);
INSERT INTO fulfillment_release_blacklists_old (id, intent_id, canonical_hash, originating_attempt_id, classification_reason, expires_at, actor, created_at)
    SELECT id, intent_id, canonical_hash, originating_attempt_id, classification_reason, expires_at, actor, created_at FROM fulfillment_release_blacklists;
DROP TABLE fulfillment_release_blacklists;
ALTER TABLE fulfillment_release_blacklists_old RENAME TO fulfillment_release_blacklists;
CREATE INDEX idx_fulfillment_blacklists_intent_expiry
    ON fulfillment_release_blacklists (intent_id, expires_at, canonical_hash);

ALTER TABLE notifications DROP COLUMN enabled;
