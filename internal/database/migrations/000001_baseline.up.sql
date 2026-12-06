-- ArrGo baseline schema.
--
-- Single squashed migration holding the complete schema and its seed rows
-- (the default quality profiles and app_meta). Later schema changes are added
-- as 000002 and up.

CREATE TABLE app_meta (
    key TEXT PRIMARY KEY,
    value TEXT
);
INSERT INTO app_meta VALUES('version','0.0.1');
CREATE TABLE movies (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    tmdb_id INTEGER NOT NULL UNIQUE,
    title TEXT NOT NULL,
    year INTEGER,
    overview TEXT,
    poster_path TEXT,
    monitored BOOLEAN DEFAULT 1,
    quality_profile_id INTEGER DEFAULT 1,
    root_folder_path TEXT,
    added_at DATETIME DEFAULT CURRENT_TIMESTAMP
, has_file BOOLEAN DEFAULT 0, is_available BOOLEAN DEFAULT 1, fulfillment_intent_id INTEGER REFERENCES fulfillment_intents(id), metadata_status TEXT NOT NULL DEFAULT 'legacy', release_at TEXT, removal_revision INTEGER NOT NULL DEFAULT 1, removed_at TEXT, original_title TEXT NOT NULL DEFAULT '', original_language TEXT NOT NULL DEFAULT '', imdb_id TEXT NOT NULL DEFAULT '', runtime_minutes INTEGER NOT NULL DEFAULT 0, alternate_titles TEXT NOT NULL DEFAULT '[]', identity_synced_at TEXT);
CREATE TABLE quality_profiles (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE,
    upgrade_allowed BOOLEAN DEFAULT 1,
    cutoff INTEGER NOT NULL,
    items TEXT NOT NULL
, policy TEXT NOT NULL DEFAULT '{"allowMultiLanguage":true}', policy_version INTEGER NOT NULL DEFAULT 1);
INSERT INTO quality_profiles VALUES(1,'Any',1,10,'[{"qualityId":1,"allowed":true},{"qualityId":2,"allowed":true},{"qualityId":3,"allowed":true},{"qualityId":4,"allowed":true},{"qualityId":5,"allowed":true},{"qualityId":6,"allowed":true},{"qualityId":7,"allowed":true},{"qualityId":8,"allowed":true},{"qualityId":9,"allowed":true},{"qualityId":10,"allowed":true},{"qualityId":11,"allowed":true},{"qualityId":12,"allowed":true},{"qualityId":13,"allowed":true},{"qualityId":14,"allowed":true},{"qualityId":15,"allowed":true}]','{"allowMultiLanguage":true,"preferredSizeBytes":8589934592,"preferredCodecs":["x264"],"preferredQualityIds":[14,13,12,10,9,8,7,6,5,4,3,2,1,15,11],"blockForeignOnly":true}',5);
INSERT INTO quality_profiles VALUES(2,'HD-1080p',1,11,'[{"qualityId":8,"allowed":true},{"qualityId":9,"allowed":true},{"qualityId":10,"allowed":true},{"qualityId":11,"allowed":true}]','{"allowMultiLanguage":true,"preferredSizeBytes":6442450944,"preferredCodecs":["x264"],"preferredQualityIds":[10,9,8,11],"blockForeignOnly":true}',5);
INSERT INTO quality_profiles VALUES(3,'HD-720p',1,7,'[{"qualityId":5,"allowed":true},{"qualityId":6,"allowed":true},{"qualityId":7,"allowed":true}]','{"allowMultiLanguage":true,"preferredSizeBytes":2147483648,"preferredCodecs":["x264"],"preferredQualityIds":[7,6,5],"blockForeignOnly":true}',4);
INSERT INTO quality_profiles VALUES(5,'Ultra-HD',1,15,'[{"qualityId":12,"allowed":true},{"qualityId":13,"allowed":true},{"qualityId":14,"allowed":true},{"qualityId":15,"allowed":true}]','{"allowMultiLanguage":true,"preferredSizeBytes":26843545600,"preferredCodecs":["x265"],"preferredQualityIds":[14,13,12,15],"blockForeignOnly":true}',4);
CREATE TABLE settings (
    key TEXT PRIMARY KEY NOT NULL,
    value TEXT NOT NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE users (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    username TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE sessions (
    id TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL,
    data TEXT NOT NULL,
    expires_at TIMESTAMP NOT NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE TABLE notifications (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    implementation TEXT NOT NULL,
    config TEXT NOT NULL,
    tags TEXT NOT NULL DEFAULT '',
    on_grab BOOLEAN NOT NULL DEFAULT 0,
    on_import BOOLEAN NOT NULL DEFAULT 0,
    on_upgrade BOOLEAN NOT NULL DEFAULT 0,
    on_rename BOOLEAN NOT NULL DEFAULT 0,
    on_movie_added BOOLEAN NOT NULL DEFAULT 0,
    on_movie_delete BOOLEAN NOT NULL DEFAULT 0,
    on_movie_file_delete BOOLEAN NOT NULL DEFAULT 0,
    on_movie_file_delete_upgrade BOOLEAN NOT NULL DEFAULT 0,
    on_health_issue BOOLEAN NOT NULL DEFAULT 0,
    include_health_warnings BOOLEAN NOT NULL DEFAULT 0,
    on_application_update BOOLEAN NOT NULL DEFAULT 0
);
CREATE TABLE system_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    level TEXT NOT NULL,
    component TEXT NOT NULL,
    message TEXT NOT NULL,
    details TEXT,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
, source TEXT);
CREATE TABLE fulfillment_intents (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    media_type TEXT NOT NULL CHECK (media_type IN ('movie','show','episode')),
    external_key TEXT NOT NULL,
    title TEXT NOT NULL,
    year INTEGER NOT NULL DEFAULT 0,
    monitored BOOLEAN NOT NULL DEFAULT 1,
    quality_profile_id INTEGER NOT NULL DEFAULT 0,
    root_folder_path TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    policy_version INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    legacy_download_id TEXT,
    legacy_has_file BOOLEAN NOT NULL DEFAULT 0,
    UNIQUE (media_type, external_key)
);
CREATE TABLE fulfillment_search_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    intent_id INTEGER NOT NULL REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    trigger TEXT NOT NULL,
    query TEXT NOT NULL,
    indexers TEXT NOT NULL DEFAULT '[]',
    state TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL,
    finished_at TEXT,
    error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE fulfillment_release_candidates (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    search_run_id INTEGER NOT NULL REFERENCES fulfillment_search_runs(id) ON DELETE CASCADE,
    info_hash TEXT NOT NULL,
    indexer TEXT NOT NULL,
    title TEXT NOT NULL,
    size_bytes INTEGER NOT NULL DEFAULT 0,
    seeds INTEGER NOT NULL DEFAULT 0,
    peers INTEGER NOT NULL DEFAULT 0,
    parsed TEXT,
    raw TEXT NOT NULL DEFAULT '',
    accepted BOOLEAN NOT NULL DEFAULT 0,
    reject_reason TEXT NOT NULL DEFAULT '',
    score REAL NOT NULL DEFAULT 0,
    rank INTEGER NOT NULL DEFAULT 0, sources TEXT NOT NULL DEFAULT '[]',
    UNIQUE (search_run_id, info_hash)
);
CREATE TABLE fulfillment_download_attempts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    intent_id INTEGER NOT NULL REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    candidate_id INTEGER REFERENCES fulfillment_release_candidates(id) ON DELETE SET NULL,
    attempt_number INTEGER NOT NULL,
    info_hash TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    downloader_hash TEXT NOT NULL DEFAULT '',
    save_path TEXT NOT NULL DEFAULT '',
    progress REAL NOT NULL DEFAULT 0,
    policy_version INTEGER NOT NULL DEFAULT 1,
    selected_candidate_rationale TEXT, selected_magnet TEXT NOT NULL DEFAULT '', selected_profile_id INTEGER NOT NULL DEFAULT 0, selected_profile_version INTEGER NOT NULL DEFAULT 0,
    UNIQUE (intent_id, attempt_number)
);
CREATE TABLE fulfillment_verified_media_files (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    intent_id INTEGER NOT NULL REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    attempt_id INTEGER REFERENCES fulfillment_download_attempts(id) ON DELETE SET NULL,
    path TEXT NOT NULL,
    size_bytes INTEGER NOT NULL DEFAULT 0,
    kind TEXT NOT NULL DEFAULT '',
    verified_at TEXT NOT NULL
, episodes TEXT NOT NULL DEFAULT '[]', show_tmdb_id INTEGER NOT NULL DEFAULT 0, confidence REAL NOT NULL DEFAULT 0, warnings TEXT NOT NULL DEFAULT '[]', content_digest TEXT NOT NULL DEFAULT '');
CREATE TABLE fulfillment_transitions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    entity_type TEXT NOT NULL,
    entity_id INTEGER NOT NULL,
    from_state TEXT NOT NULL,
    to_state TEXT NOT NULL,
    reason TEXT NOT NULL,
    actor TEXT NOT NULL,
    idempotency_key TEXT,
    metadata TEXT,
    created_at TEXT NOT NULL
);
CREATE TABLE fulfillment_attempt_observations (
    attempt_id INTEGER PRIMARY KEY REFERENCES fulfillment_download_attempts(id) ON DELETE CASCADE,
    status TEXT NOT NULL CHECK (status IN ('present','missing')),
    snapshot TEXT,
    observed_at TEXT NOT NULL
);
CREATE TABLE fulfillment_downloader_health (
    name TEXT PRIMARY KEY,
    state TEXT NOT NULL CHECK (state IN ('healthy','degraded')),
    reason TEXT NOT NULL DEFAULT '',
    last_attempt_at TEXT NOT NULL,
    last_success_at TEXT,
    affected_attempt_ids TEXT NOT NULL DEFAULT '[]',
    orphan_hashes TEXT NOT NULL DEFAULT '[]',
    updated_at TEXT NOT NULL
);
CREATE TABLE fulfillment_search_query_attempts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    search_run_id INTEGER NOT NULL REFERENCES fulfillment_search_runs(id) ON DELETE CASCADE,
    sequence INTEGER NOT NULL,
    query TEXT NOT NULL,
    category TEXT NOT NULL,
    page INTEGER NOT NULL,
    indexers TEXT NOT NULL DEFAULT '[]',
    duration_ms INTEGER NOT NULL DEFAULT 0,
    errors TEXT NOT NULL DEFAULT '{}',
    candidate_count INTEGER NOT NULL DEFAULT 0,
    next_action TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL,
    finished_at TEXT NOT NULL, sources TEXT NOT NULL DEFAULT '[]',
    UNIQUE (search_run_id, sequence)
);
CREATE TABLE fulfillment_candidate_reservoir (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    intent_id INTEGER NOT NULL REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    info_hash TEXT NOT NULL,
    source_candidate_id INTEGER REFERENCES fulfillment_release_candidates(id) ON DELETE SET NULL,
    title TEXT NOT NULL DEFAULT '',
    indexers TEXT NOT NULL DEFAULT '[]',
    parsed TEXT,
    raw TEXT NOT NULL DEFAULT '',
    policy_evidence TEXT NOT NULL DEFAULT '{}',
    accepted BOOLEAN NOT NULL DEFAULT 0,
    reject_reason TEXT NOT NULL DEFAULT '',
    score REAL NOT NULL DEFAULT 0,
    rank INTEGER NOT NULL DEFAULT 0,
    policy_version INTEGER NOT NULL DEFAULT 1,
    first_seen_at TEXT NOT NULL,
    last_seen_at TEXT NOT NULL, sources TEXT NOT NULL DEFAULT '[]',
    UNIQUE (intent_id, info_hash)
);
CREATE TABLE fulfillment_search_candidate_observations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    query_attempt_id INTEGER NOT NULL REFERENCES fulfillment_search_query_attempts(id) ON DELETE CASCADE,
    info_hash TEXT NOT NULL,
    indexers TEXT NOT NULL DEFAULT '[]',
    parsed TEXT,
    raw TEXT NOT NULL DEFAULT '',
    policy_evidence TEXT NOT NULL DEFAULT '{}',
    accepted BOOLEAN NOT NULL DEFAULT 0,
    reject_reason TEXT NOT NULL DEFAULT '',
    score REAL NOT NULL DEFAULT 0,
    observed_at TEXT NOT NULL, sources TEXT NOT NULL DEFAULT '[]',
    UNIQUE (query_attempt_id, info_hash)
);
CREATE TABLE IF NOT EXISTS "indexer_configurations" (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    kind TEXT NOT NULL,
    name TEXT NOT NULL UNIQUE,
    base_url TEXT NOT NULL DEFAULT '',
    api_key TEXT NOT NULL DEFAULT '',
    cookie TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL DEFAULT 1,
    categories TEXT NOT NULL DEFAULT '[]',
    rate_limit_ms INTEGER NOT NULL CHECK (rate_limit_ms BETWEEN 1 AND 300000),
    timeout_ms INTEGER NOT NULL CHECK (timeout_ms BETWEEN 1 AND 300000),
    health TEXT NOT NULL DEFAULT 'unknown' CHECK (health IN ('unknown', 'healthy', 'degraded')),
    reason TEXT NOT NULL DEFAULT '',
    last_success_at TEXT,
    last_failure_at TEXT,
    updated_at TEXT NOT NULL,
    revision INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE migration_000023_blank_indexer_configurations (
    configuration_id INTEGER PRIMARY KEY,
    enabled INTEGER NOT NULL,
    health TEXT NOT NULL,
    reason TEXT NOT NULL,
    FOREIGN KEY (configuration_id) REFERENCES indexer_configurations(id) ON DELETE CASCADE
);
CREATE TABLE fulfillment_attempt_health_samples (
    attempt_id INTEGER NOT NULL REFERENCES fulfillment_download_attempts(id) ON DELETE CASCADE,
    observed_at TEXT NOT NULL,
    snapshot TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('waiting','healthy','suspect','failed','complete')),
    reason TEXT NOT NULL,
    policy_version INTEGER NOT NULL,
    evidence TEXT NOT NULL DEFAULT '{}',
    PRIMARY KEY (attempt_id, observed_at)
);
CREATE TABLE fulfillment_attempt_health (
    attempt_id INTEGER PRIMARY KEY REFERENCES fulfillment_download_attempts(id) ON DELETE CASCADE,
    state TEXT NOT NULL CHECK (state IN ('waiting','healthy','suspect','failed','complete')),
    reason TEXT NOT NULL,
    policy_version INTEGER NOT NULL,
    observed_at TEXT NOT NULL,
    decided_at TEXT NOT NULL,
    next_evaluation_at TEXT NOT NULL,
    grace_origin_at TEXT NOT NULL,
    evidence TEXT NOT NULL DEFAULT '{}'
);
CREATE TABLE fulfillment_release_blacklists (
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
CREATE TABLE fulfillment_replacement_outcomes (
    originating_attempt_id INTEGER PRIMARY KEY REFERENCES fulfillment_download_attempts(id) ON DELETE CASCADE,
    successor_attempt_id INTEGER REFERENCES fulfillment_download_attempts(id) ON DELETE SET NULL,
    selection_state TEXT NOT NULL CHECK (selection_state IN ('successor','exhausted')),
    removal_state TEXT NOT NULL CHECK (removal_state IN ('pending','confirmed','unknown')),
    last_error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE fulfillment_retry_states (
    intent_id INTEGER PRIMARY KEY REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    policy_version INTEGER NOT NULL,
    failure_class TEXT NOT NULL,
    retry_count INTEGER NOT NULL DEFAULT 0,
    search_count INTEGER NOT NULL DEFAULT 0,
    next_action TEXT NOT NULL,
    next_action_at TEXT NOT NULL,
    eligibility_at TEXT,
    guidance TEXT NOT NULL DEFAULT '',
    last_error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE fulfillment_verification_results (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    intent_id INTEGER NOT NULL REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    attempt_id INTEGER NOT NULL REFERENCES fulfillment_download_attempts(id) ON DELETE CASCADE,
    status TEXT NOT NULL,
    reason TEXT NOT NULL,
    path TEXT NOT NULL DEFAULT '',
    size_bytes INTEGER NOT NULL DEFAULT 0,
    evidence BLOB,
    created_at TEXT NOT NULL
);
CREATE TABLE fulfillment_imported_media_files (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    intent_id INTEGER NOT NULL REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    attempt_id INTEGER NOT NULL REFERENCES fulfillment_download_attempts(id) ON DELETE CASCADE,
    import_plan_id INTEGER NOT NULL UNIQUE REFERENCES fulfillment_import_plans(id) ON DELETE RESTRICT,
    source_path TEXT NOT NULL,
    path TEXT NOT NULL,
    size_bytes INTEGER NOT NULL,
    mode TEXT NOT NULL,
    imported_at TEXT NOT NULL, removed_at TEXT, removal_operation_id INTEGER, episodes TEXT NOT NULL DEFAULT '[]', show_tmdb_id INTEGER NOT NULL DEFAULT 0, content_digest TEXT NOT NULL DEFAULT '',
    UNIQUE (attempt_id, path)
);
CREATE TABLE fulfillment_source_outcomes (
    attempt_id INTEGER NOT NULL REFERENCES fulfillment_download_attempts(id) ON DELETE CASCADE,
    policy_version INTEGER NOT NULL,
    outcome TEXT NOT NULL CHECK (outcome IN ('imported', 'health_failed')),
    reason TEXT NOT NULL,
    attribution TEXT NOT NULL,
    metadata_latency_ms INTEGER NOT NULL DEFAULT 0,
    time_to_first_byte_ms INTEGER NOT NULL DEFAULT 0,
    sustained_speed_bytes_per_second INTEGER NOT NULL DEFAULT 0,
    observed_at TEXT NOT NULL,
    PRIMARY KEY (attempt_id, policy_version)
);
CREATE TABLE fulfillment_source_reliability (
    policy_version INTEGER NOT NULL,
    dimension TEXT NOT NULL CHECK (dimension IN ('indexer', 'group', 'uploader')),
    dimension_key TEXT NOT NULL,
    success_weight REAL NOT NULL DEFAULT 0,
    failure_weight REAL NOT NULL DEFAULT 0,
    metadata_latency_weighted_ms REAL NOT NULL DEFAULT 0,
    time_to_first_byte_weighted_ms REAL NOT NULL DEFAULT 0,
    sustained_speed_weighted_bytes_per_second REAL NOT NULL DEFAULT 0,
    measurement_weight REAL NOT NULL DEFAULT 0,
    failure_reasons TEXT NOT NULL DEFAULT '{}',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (policy_version, dimension, dimension_key)
);
CREATE TABLE fulfillment_automation_pauses (
    intent_id INTEGER PRIMARY KEY REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    actor TEXT NOT NULL,
    reason TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE TABLE fulfillment_intervention_commands (
    intent_id INTEGER NOT NULL REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    idempotency_key TEXT NOT NULL,
    action TEXT NOT NULL,
    applied INTEGER NOT NULL,
    resulting_version INTEGER NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (intent_id, idempotency_key)
);
CREATE TABLE movie_quality_versions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    movie_id INTEGER NOT NULL REFERENCES movies(id) ON DELETE CASCADE,
    attempt_id INTEGER NOT NULL REFERENCES fulfillment_download_attempts(id) ON DELETE RESTRICT,
    imported_media_id INTEGER NOT NULL REFERENCES fulfillment_imported_media_files(id) ON DELETE RESTRICT,
    quality_id INTEGER NOT NULL,
    parsed_evidence TEXT NOT NULL,
    profile_id INTEGER NOT NULL,
    profile_version INTEGER NOT NULL,
    is_current INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    UNIQUE(attempt_id),
    UNIQUE(imported_media_id)
);
CREATE TABLE library_scans (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    root_path TEXT NOT NULL,
    state TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL,
    finished_at TEXT
);
CREATE TABLE library_observations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    scan_id INTEGER NOT NULL REFERENCES library_scans(id) ON DELETE CASCADE,
    path TEXT NOT NULL,
    size_bytes INTEGER NOT NULL DEFAULT 0,
    modified_at TEXT,
    state TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    intent_id INTEGER REFERENCES fulfillment_intents(id) ON DELETE SET NULL,
    imported_media_id INTEGER REFERENCES fulfillment_imported_media_files(id) ON DELETE SET NULL,
    observed_at TEXT NOT NULL,
    UNIQUE(scan_id, path)
);
CREATE TABLE library_adoptions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    observation_id INTEGER NOT NULL UNIQUE REFERENCES library_observations(id) ON DELETE RESTRICT,
    intent_id INTEGER NOT NULL REFERENCES fulfillment_intents(id) ON DELETE RESTRICT,
    path TEXT NOT NULL,
    idempotency_key TEXT NOT NULL UNIQUE,
    adopted_at TEXT NOT NULL
);
CREATE TABLE movie_removal_operations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    movie_id INTEGER NOT NULL REFERENCES movies(id) ON DELETE RESTRICT,
    intent_id INTEGER,
    movie_revision INTEGER NOT NULL,
    intent_version INTEGER NOT NULL DEFAULT 0,
    confirmation_token TEXT NOT NULL UNIQUE,
    options TEXT NOT NULL,
    state TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE movie_removal_effects (
    operation_id INTEGER NOT NULL REFERENCES movie_removal_operations(id) ON DELETE CASCADE,
    effect TEXT NOT NULL,
    state TEXT NOT NULL,
    detail TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (operation_id, effect)
);
CREATE TABLE fulfillment_import_fences (
    intent_id INTEGER PRIMARY KEY REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    removal_operation_id INTEGER NOT NULL REFERENCES movie_removal_operations(id) ON DELETE RESTRICT,
    created_at TEXT NOT NULL
);
CREATE TABLE fulfillment_external_servers (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    source TEXT NOT NULL,
    server_key TEXT NOT NULL,
    base_url TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    UNIQUE(source, server_key)
);
CREATE TABLE fulfillment_external_request_snapshots (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    server_id INTEGER NOT NULL REFERENCES fulfillment_external_servers(id) ON DELETE CASCADE,
    request_id TEXT NOT NULL,
    media_id TEXT NOT NULL DEFAULT '',
    user_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT '',
    updated_at TEXT,
    fingerprint TEXT NOT NULL,
    observed_at TEXT NOT NULL,
    payload TEXT NOT NULL DEFAULT '{}',
    UNIQUE(server_id, request_id, fingerprint)
);
CREATE TABLE fulfillment_external_sync_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    server_id INTEGER NOT NULL REFERENCES fulfillment_external_servers(id) ON DELETE CASCADE,
    started_at TEXT NOT NULL,
    finished_at TEXT,
    state TEXT NOT NULL,
    requests_seen INTEGER NOT NULL DEFAULT 0,
    error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE fulfillment_external_divergences (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    link_id INTEGER NOT NULL REFERENCES fulfillment_external_links(id) ON DELETE CASCADE,
    code TEXT NOT NULL,
    detail TEXT NOT NULL DEFAULT '',
    detected_at TEXT NOT NULL,
    resolved_at TEXT,
    UNIQUE(link_id, code, resolved_at)
);
CREATE TABLE fulfillment_external_cancellation_actions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    removal_operation_id INTEGER NOT NULL REFERENCES movie_removal_operations(id) ON DELETE CASCADE,
    external_link_id INTEGER NOT NULL REFERENCES fulfillment_external_links(id) ON DELETE RESTRICT,
    server_id INTEGER NOT NULL REFERENCES fulfillment_external_servers(id) ON DELETE RESTRICT,
    server_key TEXT NOT NULL,
    base_url TEXT NOT NULL,
    request_id TEXT NOT NULL,
    media_id TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TEXT,
    last_error TEXT NOT NULL DEFAULT '',
    confirmed_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE(removal_operation_id, external_link_id)
);
CREATE TABLE IF NOT EXISTS "seerr_integration" (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    base_url TEXT NOT NULL DEFAULT '',
    api_key TEXT NOT NULL DEFAULT '',
    enabled INTEGER NOT NULL DEFAULT 0,
    timeout_seconds INTEGER NOT NULL DEFAULT 15,
    minimum_version_major INTEGER NOT NULL DEFAULT 1,
    rate_limit_seconds INTEGER NOT NULL DEFAULT 1,
    revision INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL DEFAULT '1970-01-01T00:00:00Z'
, public_url TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS "seerr_integration_health" (
    integration_id INTEGER PRIMARY KEY REFERENCES "seerr_integration"(id) ON DELETE CASCADE,
    state TEXT NOT NULL,
    category TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT '',
    version TEXT NOT NULL DEFAULT '',
    last_contact_at TEXT,
    updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS "seerr_integration_diagnostics" (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    integration_id INTEGER NOT NULL REFERENCES "seerr_integration"(id) ON DELETE CASCADE,
    category TEXT NOT NULL,
    message TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS "seerr_integration_gate" (
    integration_id INTEGER PRIMARY KEY REFERENCES "seerr_integration"(id) ON DELETE CASCADE,
    next_allowed_at TEXT NOT NULL DEFAULT '1970-01-01T00:00:00Z',
    updated_at TEXT NOT NULL DEFAULT '1970-01-01T00:00:00Z'
);
CREATE TABLE IF NOT EXISTS "seerr_integration_events" (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    integration_id INTEGER NOT NULL REFERENCES "seerr_integration"(id) ON DELETE CASCADE,
    category TEXT NOT NULL,
    message TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS "fulfillment_external_links" (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    intent_id INTEGER NOT NULL REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    server_id INTEGER NOT NULL REFERENCES fulfillment_external_servers(id) ON DELETE RESTRICT,
    source TEXT NOT NULL,
    request_id TEXT NOT NULL,
    media_id TEXT NOT NULL DEFAULT '',
    user_id TEXT NOT NULL DEFAULT '',
    user_display_name TEXT NOT NULL DEFAULT '',
    url TEXT NOT NULL DEFAULT '',
    remote_status TEXT NOT NULL DEFAULT '',
    remote_updated_at TEXT,
    last_seen_at TEXT,
    last_sync_at TEXT,
    snapshot_fingerprint TEXT NOT NULL DEFAULT '',
    deleted_at TEXT,
    UNIQUE(server_id, request_id)
);
CREATE TABLE shows (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    tmdb_id INTEGER NOT NULL UNIQUE,
    title TEXT NOT NULL,
    year INTEGER,
    overview TEXT,
    poster_path TEXT,
    backdrop_path TEXT,
    status TEXT,
    network TEXT,
    first_air_date TEXT,
    last_air_date TEXT,
    imdb_id TEXT,
    tvdb_id INTEGER,
    monitored BOOLEAN NOT NULL DEFAULT 1,
    quality_profile_id INTEGER NOT NULL DEFAULT 1,
    root_folder_path TEXT,
    watch_order TEXT NOT NULL DEFAULT 'standard',
    fulfillment_intent_id INTEGER REFERENCES fulfillment_intents(id),
    metadata_status TEXT NOT NULL DEFAULT 'legacy',
    added_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
, monitoring_mode TEXT NOT NULL DEFAULT 'all', start_from_season INTEGER, start_from_episode INTEGER, original_title TEXT NOT NULL DEFAULT '', original_language TEXT NOT NULL DEFAULT '', origin_countries TEXT NOT NULL DEFAULT '[]', alternate_titles TEXT NOT NULL DEFAULT '[]', episode_runtime_minutes INTEGER NOT NULL DEFAULT 0, identity_synced_at TEXT);
CREATE TABLE seasons (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    show_id INTEGER NOT NULL REFERENCES shows(id),
    season_number INTEGER NOT NULL,
    aired_episode_count INTEGER NOT NULL DEFAULT 0,
    overview TEXT,
    poster_path TEXT,
    monitored BOOLEAN NOT NULL DEFAULT 0,
    UNIQUE (show_id, season_number)
);
CREATE TABLE episodes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    show_id INTEGER NOT NULL REFERENCES shows(id),
    season_id INTEGER NOT NULL REFERENCES seasons(id),
    season_number INTEGER NOT NULL,
    episode_number INTEGER NOT NULL,
    absolute_number INTEGER,
    title TEXT,
    overview TEXT,
    air_date TEXT,
    is_special BOOLEAN NOT NULL DEFAULT 0,
    monitored BOOLEAN NOT NULL DEFAULT 0, runtime_minutes INTEGER NOT NULL DEFAULT 0,
    UNIQUE (show_id, season_number, episode_number)
);
CREATE TABLE IF NOT EXISTS "fulfillment_import_plans" (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    intent_id INTEGER NOT NULL REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    attempt_id INTEGER NOT NULL REFERENCES fulfillment_download_attempts(id) ON DELETE CASCADE,
    source_path TEXT NOT NULL,
    destination_path TEXT NOT NULL,
    staging_path TEXT NOT NULL DEFAULT '',
    requested_mode TEXT NOT NULL,
    effective_mode TEXT NOT NULL DEFAULT '',
    size_bytes INTEGER NOT NULL,
    state TEXT NOT NULL,
    failure_reason TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL, content_digest TEXT NOT NULL DEFAULT '',
    UNIQUE (attempt_id, source_path)
);
CREATE TABLE episode_quality_versions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    intent_id INTEGER NOT NULL REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    attempt_id INTEGER NOT NULL REFERENCES fulfillment_download_attempts(id) ON DELETE RESTRICT,
    imported_media_id INTEGER NOT NULL REFERENCES fulfillment_imported_media_files(id) ON DELETE RESTRICT,
    quality_id INTEGER NOT NULL,
    parsed_evidence TEXT NOT NULL,
    profile_id INTEGER NOT NULL,
    profile_version INTEGER NOT NULL,
    is_current INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    UNIQUE(intent_id, imported_media_id)
);
CREATE TABLE qbittorrent_connection (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    host TEXT NOT NULL DEFAULT '',
    api_key TEXT NOT NULL DEFAULT '',
    tracker_list_url TEXT NOT NULL DEFAULT '',
    enabled INTEGER NOT NULL DEFAULT 0,
    revision INTEGER NOT NULL DEFAULT 0,
    last_sync_at TEXT,
    last_sync_status TEXT NOT NULL DEFAULT '',
    last_sync_message TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT '1970-01-01T00:00:00Z'
);
CREATE TABLE fulfillment_candidate_download_rankings (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    intent_id INTEGER NOT NULL REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    canonical_hash TEXT NOT NULL,
    search_score REAL NOT NULL DEFAULT 0,
    search_rank INTEGER NOT NULL DEFAULT 0,
    normalized_search_prior REAL NOT NULL DEFAULT 0,
    download_score REAL NOT NULL DEFAULT 0,
    score_policy_version INTEGER NOT NULL DEFAULT 0,
    evidence TEXT NOT NULL DEFAULT '{}',
    disposition TEXT NOT NULL CHECK (disposition IN ('unobserved', 'current', 'cooling', 'eligible', 'hard_excluded')),
    condition_reason TEXT NOT NULL DEFAULT '',
    poor_since TEXT,
    cooldown_until TEXT,
    last_observed_at TEXT,
    last_attempt_id INTEGER REFERENCES fulfillment_download_attempts(id) ON DELETE SET NULL,
    observed_rolling_speed_bytes_per_second INTEGER NOT NULL DEFAULT 0,
    predicted_remaining_seconds INTEGER NOT NULL DEFAULT 0,
    connected_sources INTEGER NOT NULL DEFAULT 0,
    availability REAL NOT NULL DEFAULT -1,
    last_progress_at TEXT,
    trial_count INTEGER NOT NULL DEFAULT 0,
    return_count INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE (intent_id, canonical_hash)
);
CREATE TABLE fulfillment_candidate_switch_decisions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    intent_id INTEGER NOT NULL REFERENCES fulfillment_intents(id) ON DELETE CASCADE,
    from_attempt_id INTEGER REFERENCES fulfillment_download_attempts(id) ON DELETE SET NULL,
    to_attempt_id INTEGER REFERENCES fulfillment_download_attempts(id) ON DELETE SET NULL,
    from_hash TEXT NOT NULL DEFAULT '',
    to_hash TEXT NOT NULL DEFAULT '',
    decision_kind TEXT NOT NULL CHECK (decision_kind IN ('trial', 'return', 'keep', 'no_alternative', 'hard_exclude')),
    from_score REAL NOT NULL DEFAULT 0,
    to_score REAL NOT NULL DEFAULT 0,
    margin REAL NOT NULL DEFAULT 0,
    reason TEXT NOT NULL DEFAULT '',
    evidence TEXT NOT NULL DEFAULT '{}',
    policy_version INTEGER NOT NULL DEFAULT 0,
    idempotency_key TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL
, activation_state TEXT NOT NULL DEFAULT 'pending'
    CHECK (activation_state IN ('pending', 'activated', 'rollback', 'unconfirmed')), activation_evidence TEXT NOT NULL DEFAULT '{}');
CREATE TABLE subtitle_profiles (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE,
    enabled INTEGER NOT NULL DEFAULT 1,
    languages TEXT NOT NULL DEFAULT '[]',
    kinds TEXT NOT NULL DEFAULT '[]',
    hearing_impaired INTEGER NOT NULL DEFAULT 0,
    original_audio_aware INTEGER NOT NULL DEFAULT 0,
    allow_fallback INTEGER NOT NULL DEFAULT 0,
    cutoff_language TEXT NOT NULL DEFAULT '',
    embedded_policy TEXT NOT NULL DEFAULT 'allowed',
    monitored INTEGER NOT NULL DEFAULT 1,
    revision INTEGER NOT NULL DEFAULT 1,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
, is_default INTEGER NOT NULL DEFAULT 0);
CREATE TABLE subtitle_profile_assignments (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_kind TEXT NOT NULL CHECK (owner_kind IN ('movie', 'show', 'episode')),
    owner_id INTEGER NOT NULL,
    profile_id INTEGER NOT NULL REFERENCES subtitle_profiles(id) ON DELETE CASCADE,
    monitored INTEGER NOT NULL DEFAULT 1,
    profile_revision INTEGER NOT NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(owner_kind, owner_id)
);
CREATE TABLE subtitle_providers (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE,
    kind TEXT NOT NULL CHECK (kind IN ('opensubtitles')),
    base_url TEXT NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 1,
    credential_ref TEXT NOT NULL DEFAULT '',
    health_state TEXT NOT NULL DEFAULT 'unknown' CHECK (health_state IN ('unknown', 'healthy', 'degraded', 'unavailable', 'auth_failed', 'rate_limited', 'quota_exhausted')),
    health_message TEXT NOT NULL DEFAULT '',
    quota_remaining INTEGER,
    retry_after DATETIME,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
, api_key TEXT NOT NULL DEFAULT '', username TEXT NOT NULL DEFAULT '', password TEXT NOT NULL DEFAULT '');
CREATE TABLE subtitle_candidates (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    verified_media_file_id INTEGER NOT NULL REFERENCES fulfillment_verified_media_files(id) ON DELETE CASCADE,
    provider_id INTEGER NOT NULL REFERENCES subtitle_providers(id) ON DELETE CASCADE,
    provider_candidate_id TEXT NOT NULL,
    language TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('full', 'forced', 'sdh')),
    hearing_impaired INTEGER NOT NULL DEFAULT 0,
    title TEXT NOT NULL DEFAULT '',
    year INTEGER NOT NULL DEFAULT 0,
    season INTEGER NOT NULL DEFAULT 0,
    episode INTEGER NOT NULL DEFAULT 0,
    media_hash TEXT NOT NULL DEFAULT '',
    release_name TEXT NOT NULL DEFAULT '',
    release_group TEXT NOT NULL DEFAULT '',
    runtime_seconds INTEGER NOT NULL DEFAULT 0,
    download_count INTEGER NOT NULL DEFAULT 0,
    rating REAL NOT NULL DEFAULT 0,
    evidence TEXT NOT NULL DEFAULT '{}',
    score INTEGER NOT NULL DEFAULT 0,
    confidence TEXT NOT NULL CHECK (confidence IN ('low', 'medium', 'high')),
    rejected INTEGER NOT NULL DEFAULT 0,
    rejection_reason TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, tmdb_id INTEGER NOT NULL DEFAULT 0,
    UNIQUE(verified_media_file_id, provider_id, provider_candidate_id)
);
CREATE TABLE subtitle_operations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    verified_media_file_id INTEGER NOT NULL REFERENCES fulfillment_verified_media_files(id) ON DELETE CASCADE,
    subtitle_wanted_id INTEGER REFERENCES subtitle_wanted(id) ON DELETE SET NULL,
    provider_id INTEGER REFERENCES subtitle_providers(id) ON DELETE SET NULL,
    candidate_id INTEGER REFERENCES subtitle_candidates(id) ON DELETE SET NULL,
    action TEXT NOT NULL CHECK (action IN ('search', 'download', 'retry', 'remove')),
    state TEXT NOT NULL CHECK (state IN ('pending', 'running', 'succeeded', 'failed', 'cancelled')),
    idempotency_key TEXT NOT NULL UNIQUE,
    attempt_count INTEGER NOT NULL DEFAULT 0,
    next_action_at DATETIME,
    error_class TEXT NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    actor TEXT NOT NULL DEFAULT 'system',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
, lease_owner TEXT NOT NULL DEFAULT '', lease_until DATETIME, max_attempts INTEGER NOT NULL DEFAULT 5, provider_history TEXT NOT NULL DEFAULT '[]', override_evidence TEXT NOT NULL DEFAULT '{}', subtitle_file_id INTEGER);
CREATE TABLE subtitle_files (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    verified_media_file_id INTEGER NOT NULL REFERENCES fulfillment_verified_media_files(id) ON DELETE CASCADE,
    provider_id INTEGER REFERENCES subtitle_providers(id) ON DELETE SET NULL,
    candidate_id INTEGER REFERENCES subtitle_candidates(id) ON DELETE SET NULL,
    language TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('full', 'forced', 'sdh')),
    hearing_impaired INTEGER NOT NULL DEFAULT 0,
    path TEXT NOT NULL,
    digest TEXT NOT NULL,
    format TEXT NOT NULL CHECK (format IN ('srt', 'vtt', 'ass')),
    source TEXT NOT NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, state TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('staged','active','removing','removed')), removed_at DATETIME, removed_by TEXT NOT NULL DEFAULT '', candidate_evidence TEXT NOT NULL DEFAULT '{}',
    UNIQUE(verified_media_file_id, language, kind, hearing_impaired, digest),
    UNIQUE(path)
);
CREATE TABLE IF NOT EXISTS "fulfillment_work_items" (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    kind TEXT NOT NULL,
    intent_id INTEGER NOT NULL CHECK (
        intent_id > 0 OR (intent_id = 0 AND kind IN ('downloader.reconcile', 'library.scan', 'seerr.reconcile', 'downloader.tracker_sync', 'shows.watch_order_scheduling', 'subtitles.provider_health'))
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
CREATE TABLE subtitle_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    event_type TEXT NOT NULL,
    verified_media_file_id INTEGER NOT NULL REFERENCES fulfillment_verified_media_files(id) ON DELETE CASCADE,
    subtitle_file_id INTEGER REFERENCES subtitle_files(id) ON DELETE SET NULL,
    operation_id INTEGER REFERENCES subtitle_operations(id) ON DELETE SET NULL,
    payload TEXT NOT NULL DEFAULT '{}',
    published_at DATETIME,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE subtitle_publications (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    verified_media_file_id INTEGER NOT NULL REFERENCES fulfillment_verified_media_files(id) ON DELETE CASCADE,
    provider_id INTEGER REFERENCES subtitle_providers(id) ON DELETE SET NULL,
    candidate_id INTEGER REFERENCES subtitle_candidates(id) ON DELETE SET NULL,
    language TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('full', 'forced', 'sdh')),
    hearing_impaired INTEGER NOT NULL DEFAULT 0,
    final_path TEXT NOT NULL UNIQUE,
    digest TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('staged', 'published')),
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
, staged_path TEXT NOT NULL DEFAULT '');
CREATE TABLE subtitle_embedded_tracks (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    verified_media_file_id INTEGER NOT NULL REFERENCES fulfillment_verified_media_files(id) ON DELETE CASCADE,
    language TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('full', 'forced', 'sdh')),
    hearing_impaired INTEGER NOT NULL DEFAULT 0,
    codec TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    stream_index INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(verified_media_file_id, stream_index)
);
CREATE TABLE IF NOT EXISTS "subtitle_wanted" (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    verified_media_file_id INTEGER NOT NULL REFERENCES fulfillment_verified_media_files(id) ON DELETE CASCADE,
    profile_id INTEGER REFERENCES subtitle_profiles(id) ON DELETE SET NULL,
    profile_revision INTEGER NOT NULL,
    language TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('full', 'forced', 'sdh')),
    hearing_impaired INTEGER NOT NULL DEFAULT 0,
    state TEXT NOT NULL CHECK (state IN ('wanted', 'satisfied', 'ignored')),
    source TEXT NOT NULL DEFAULT '',
    reason_code TEXT NOT NULL,
    explanation TEXT NOT NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(verified_media_file_id, profile_id, language, kind, hearing_impaired)
);
CREATE TABLE show_scene_mappings (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    show_id INTEGER NOT NULL REFERENCES shows(id) ON DELETE CASCADE,
    scene_season INTEGER NOT NULL,
    episode_offset INTEGER NOT NULL,
    created_at TEXT NOT NULL DEFAULT '',
    UNIQUE (show_id, scene_season)
);
CREATE TABLE subtitle_media_metadata (
    verified_media_file_id INTEGER PRIMARY KEY REFERENCES fulfillment_verified_media_files(id) ON DELETE CASCADE,
    original_audio TEXT NOT NULL DEFAULT '',
    audio_known INTEGER NOT NULL DEFAULT 0,
    runtime_seconds INTEGER NOT NULL DEFAULT 0,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
, movie_hash TEXT NOT NULL DEFAULT '');
CREATE TABLE push_vapid (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    public_key TEXT NOT NULL,
    private_key TEXT NOT NULL
);
CREATE TABLE push_subscriptions (
    endpoint TEXT PRIMARY KEY,
    p256dh TEXT NOT NULL,
    auth TEXT NOT NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TRIGGER settings_updated_at
AFTER UPDATE ON settings
FOR EACH ROW
BEGIN
    UPDATE settings SET updated_at = CURRENT_TIMESTAMP WHERE key = NEW.key;
END;
CREATE TRIGGER users_updated_at
AFTER UPDATE ON users
FOR EACH ROW
BEGIN
    UPDATE users SET updated_at = CURRENT_TIMESTAMP WHERE id = NEW.id;
END;
CREATE INDEX idx_sessions_expires_at ON sessions(expires_at);
CREATE INDEX idx_sessions_user_id ON sessions(user_id);
CREATE INDEX idx_system_logs_level ON system_logs(level);
CREATE INDEX idx_system_logs_created_at ON system_logs(created_at);
CREATE INDEX idx_fulfillment_intents_state ON fulfillment_intents (state);
CREATE INDEX idx_fulfillment_search_runs_intent ON fulfillment_search_runs (intent_id);
CREATE INDEX idx_fulfillment_candidates_hash ON fulfillment_release_candidates (info_hash);
CREATE INDEX idx_fulfillment_attempts_intent ON fulfillment_download_attempts (intent_id);
CREATE INDEX idx_fulfillment_media_intent ON fulfillment_verified_media_files (intent_id);
CREATE INDEX idx_fulfillment_transitions_entity ON fulfillment_transitions (entity_type, entity_id);
CREATE UNIQUE INDEX idx_fulfillment_transitions_idem
    ON fulfillment_transitions (entity_type, entity_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
CREATE INDEX idx_fulfillment_query_attempts_run
    ON fulfillment_search_query_attempts (search_run_id, sequence);
CREATE INDEX idx_fulfillment_reservoir_intent_rank
    ON fulfillment_candidate_reservoir (intent_id, accepted DESC, rank, info_hash);
CREATE INDEX idx_fulfillment_candidate_observations_attempt
    ON fulfillment_search_candidate_observations (query_attempt_id, id);
CREATE INDEX idx_fulfillment_attempt_health_samples_attempt_time
    ON fulfillment_attempt_health_samples (attempt_id, observed_at DESC);
CREATE INDEX idx_fulfillment_blacklists_intent_expiry
    ON fulfillment_release_blacklists (intent_id, expires_at, canonical_hash);
CREATE INDEX idx_fulfillment_retry_states_due ON fulfillment_retry_states (next_action_at);
CREATE INDEX idx_fulfillment_verification_results_attempt ON fulfillment_verification_results (attempt_id, id DESC);
CREATE INDEX idx_fulfillment_imported_media_intent ON fulfillment_imported_media_files (intent_id, id);
CREATE INDEX idx_fulfillment_source_outcomes_policy_observed
    ON fulfillment_source_outcomes(policy_version, observed_at);
CREATE UNIQUE INDEX idx_movies_fulfillment_intent ON movies(fulfillment_intent_id)
    WHERE fulfillment_intent_id IS NOT NULL;
CREATE UNIQUE INDEX idx_movie_quality_versions_current ON movie_quality_versions(movie_id) WHERE is_current = 1;
CREATE INDEX idx_movie_quality_versions_movie ON movie_quality_versions(movie_id, id);
CREATE INDEX idx_library_scans_finished ON library_scans(finished_at, id);
CREATE INDEX idx_library_observations_scan ON library_observations(scan_id, state, id);
CREATE INDEX idx_library_adoptions_intent ON library_adoptions(intent_id, id);
CREATE INDEX idx_movie_removal_operations_movie ON movie_removal_operations(movie_id, id);
CREATE INDEX idx_external_request_snapshots_server_request ON fulfillment_external_request_snapshots(server_id, request_id, observed_at DESC);
CREATE INDEX idx_external_sync_runs_server ON fulfillment_external_sync_runs(server_id, id DESC);
CREATE INDEX idx_external_divergences_link ON fulfillment_external_divergences(link_id, resolved_at);
CREATE INDEX idx_external_cancellation_actions_pending
    ON fulfillment_external_cancellation_actions(state, next_attempt_at);
CREATE INDEX idx_seerr_diagnostics_integration ON seerr_integration_diagnostics(integration_id, id DESC);
CREATE INDEX idx_seerr_events_integration ON seerr_integration_events(integration_id, id DESC);
CREATE INDEX idx_fulfillment_external_links_intent ON fulfillment_external_links(intent_id);
CREATE INDEX idx_fulfillment_external_links_server ON fulfillment_external_links(server_id, request_id);
CREATE UNIQUE INDEX idx_shows_fulfillment_intent ON shows(fulfillment_intent_id)
    WHERE fulfillment_intent_id IS NOT NULL;
CREATE INDEX idx_episodes_show ON episodes(show_id);
CREATE INDEX idx_fulfillment_import_plans_state ON fulfillment_import_plans (state, id);
CREATE UNIQUE INDEX idx_episode_quality_versions_current ON episode_quality_versions(intent_id) WHERE is_current = 1;
CREATE INDEX idx_episode_quality_versions_intent ON episode_quality_versions(intent_id, id);
CREATE INDEX idx_fulfillment_candidate_rankings_intent
    ON fulfillment_candidate_download_rankings (intent_id, disposition, download_score DESC);
CREATE INDEX idx_fulfillment_candidate_rankings_cooldown
    ON fulfillment_candidate_download_rankings (intent_id, cooldown_until);
CREATE INDEX idx_fulfillment_switch_decisions_intent_time
    ON fulfillment_candidate_switch_decisions (intent_id, created_at);
CREATE UNIQUE INDEX idx_fulfillment_verified_media_one_row_per_file
    ON fulfillment_verified_media_files (attempt_id, path);
CREATE INDEX idx_subtitle_assignments_profile ON subtitle_profile_assignments(profile_id);
CREATE INDEX idx_subtitle_candidates_media ON subtitle_candidates(verified_media_file_id);
CREATE INDEX idx_subtitle_operations_due ON subtitle_operations(state, next_action_at);
CREATE INDEX idx_subtitle_files_media ON subtitle_files(verified_media_file_id);
CREATE INDEX idx_fulfillment_work_due ON fulfillment_work_items (state, run_at);
CREATE UNIQUE INDEX idx_fulfillment_work_active ON fulfillment_work_items (kind, intent_id) WHERE state IN ('work.pending','work.claimed');
CREATE INDEX idx_subtitle_events_pending ON subtitle_events(published_at, id);
CREATE INDEX idx_subtitle_publications_state ON subtitle_publications(state);
CREATE INDEX idx_subtitle_embedded_media ON subtitle_embedded_tracks(verified_media_file_id);
CREATE INDEX idx_subtitle_wanted_media ON subtitle_wanted(verified_media_file_id);
CREATE INDEX idx_fulfillment_attempts_candidate
    ON fulfillment_download_attempts(candidate_id);
CREATE INDEX idx_fulfillment_reservoir_source_candidate
    ON fulfillment_candidate_reservoir(source_candidate_id);
CREATE INDEX idx_show_scene_mappings_show ON show_scene_mappings(show_id);
CREATE UNIQUE INDEX idx_subtitle_profiles_default ON subtitle_profiles(is_default) WHERE is_default = 1;
