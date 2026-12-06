CREATE TABLE fulfillment_upgrade_search_states (
    intent_id INTEGER PRIMARY KEY REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    version_key INTEGER NOT NULL,
    searches INTEGER NOT NULL DEFAULT 0,
    last_searched_at TEXT,
    next_search_at TEXT NOT NULL
);

-- SQLite cannot alter a CHECK constraint: rebuild the work table so the
-- global upgrade sweep may use the zero intent.
CREATE TABLE fulfillment_work_items_new (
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
INSERT INTO fulfillment_work_items_new (id, kind, intent_id, payload, state, run_at, attempts, max_attempts, lease_until, last_error, created_at, updated_at)
    SELECT id, kind, intent_id, payload, state, run_at, attempts, max_attempts, lease_until, last_error, created_at, updated_at FROM fulfillment_work_items;
DROP TABLE fulfillment_work_items;
ALTER TABLE fulfillment_work_items_new RENAME TO fulfillment_work_items;
CREATE INDEX idx_fulfillment_work_due ON fulfillment_work_items (state, run_at);
CREATE UNIQUE INDEX idx_fulfillment_work_active ON fulfillment_work_items (kind, intent_id) WHERE state IN ('work.pending','work.claimed');
