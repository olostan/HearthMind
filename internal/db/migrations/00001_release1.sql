-- +goose Up
-- Release 1 schema (SQLite). Times are unix milliseconds UTC, JSON is TEXT,
-- ids are UUIDv4 TEXT, vectors are little-endian float32 BLOBs. Production is
-- forward-only: recovery is restore from the verified pre-migration backup.

CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT;

CREATE TABLE cameras (
    id TEXT PRIMARY KEY,
    slug TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    location TEXT NOT NULL DEFAULT '',
    timezone TEXT NOT NULL,
    source_provider TEXT NOT NULL DEFAULT 'manual',
    source_ref TEXT NOT NULL DEFAULT '',
    -- Deny by default: every permission starts off (I-14, I-23).
    p_capture INTEGER NOT NULL DEFAULT 0,
    p_analysis INTEGER NOT NULL DEFAULT 0,
    p_identity INTEGER NOT NULL DEFAULT 0,
    p_audio INTEGER NOT NULL DEFAULT 0,
    p_describe INTEGER NOT NULL DEFAULT 0,
    p_export INTEGER NOT NULL DEFAULT 0,
    p_cloud_text INTEGER NOT NULL DEFAULT 0,
    masks TEXT NOT NULL DEFAULT '[]',
    policy_version INTEGER NOT NULL DEFAULT 1,
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE source_events (
    id TEXT PRIMARY KEY,
    provider TEXT NOT NULL,
    namespace TEXT NOT NULL,
    camera_id TEXT NOT NULL REFERENCES cameras(id),
    occurrence_key TEXT NOT NULL,
    event_kind TEXT NOT NULL,
    start_at INTEGER,
    source_time TEXT,
    time_basis TEXT NOT NULL,
    uncertainty_ms INTEGER,
    created_at INTEGER NOT NULL,
    UNIQUE (provider, namespace, camera_id, occurrence_key)
) STRICT;

CREATE TABLE media_assets (
    id TEXT PRIMARY KEY,
    event_id TEXT NOT NULL REFERENCES source_events(id),
    camera_id TEXT NOT NULL REFERENCES cameras(id),
    sha256 TEXT NOT NULL,
    size_bytes INTEGER NOT NULL,
    duration_ms INTEGER,
    start_at INTEGER,
    volume TEXT NOT NULL,
    rel_key TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'available' CHECK (state IN
        ('available','move_pending','evict_pending','evicted','erase_pending','erased','missing')),
    pinned INTEGER NOT NULL DEFAULT 0,
    media_info TEXT NOT NULL DEFAULT '{}',
    metadata TEXT NOT NULL DEFAULT '{}',
    ingested_at INTEGER NOT NULL,
    UNIQUE (event_id, sha256)
) STRICT;
CREATE INDEX media_assets_camera ON media_assets(camera_id, start_at);
CREATE INDEX media_assets_start ON media_assets(start_at);

CREATE TABLE ingest_receipts (
    bundle_id TEXT PRIMARY KEY,
    asset_id TEXT REFERENCES media_assets(id),
    status TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    reason TEXT,
    received_at INTEGER NOT NULL
) STRICT;

-- Deletion ledger, checked at ingest and replayed after restore.
CREATE TABLE revocations (
    id INTEGER PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('event','entity')),
    key TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE (kind, key)
) STRICT;

CREATE TABLE coverage_records (
    id INTEGER PRIMARY KEY,
    camera_id TEXT NOT NULL REFERENCES cameras(id),
    from_at INTEGER NOT NULL,
    to_at INTEGER,
    kind TEXT NOT NULL CHECK (kind IN ('enumerated','gap','unavailable','disabled','paused')),
    reason TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX coverage_camera ON coverage_records(camera_id, from_at);

CREATE TABLE workers (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    token_hash TEXT NOT NULL UNIQUE,
    revoked INTEGER NOT NULL DEFAULT 0,
    last_seen_at INTEGER
) STRICT;

CREATE TABLE jobs (
    id TEXT PRIMARY KEY,
    processor TEXT NOT NULL,
    version TEXT NOT NULL,
    model_rev TEXT NOT NULL DEFAULT '',
    asset_id TEXT NOT NULL REFERENCES media_assets(id),
    config_hash TEXT NOT NULL,
    reprocess_gen INTEGER NOT NULL DEFAULT 0,
    idem_key TEXT NOT NULL UNIQUE,
    policy_version INTEGER NOT NULL,
    state TEXT NOT NULL DEFAULT 'PENDING' CHECK (state IN
        ('PENDING','RUNNING','SUCCEEDED','PERMANENT_FAILURE','CANCELLED')),
    priority INTEGER NOT NULL DEFAULT 50,
    not_before INTEGER NOT NULL DEFAULT 0,
    attempts INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 5,
    lease_generation INTEGER NOT NULL DEFAULT 0,
    lease_owner TEXT,
    lease_expires_at INTEGER,
    blocked_reason TEXT,
    error_class TEXT,
    last_error TEXT,
    result_sha256 TEXT,
    created_at INTEGER NOT NULL,
    finished_at INTEGER
) STRICT;
CREATE INDEX jobs_claim ON jobs(state, priority DESC, created_at);
CREATE INDEX jobs_asset ON jobs(asset_id);

CREATE TABLE processor_runs (
    id TEXT PRIMARY KEY,
    job_id TEXT NOT NULL REFERENCES jobs(id),
    asset_id TEXT NOT NULL REFERENCES media_assets(id),
    processor TEXT NOT NULL,
    version TEXT NOT NULL,
    model_rev TEXT NOT NULL,
    prompt_rev TEXT NOT NULL DEFAULT '',
    config_hash TEXT NOT NULL,
    policy_version INTEGER NOT NULL,
    worker TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'current' CHECK (status IN ('current','superseded','invalidated')),
    finished_at INTEGER NOT NULL
) STRICT;
CREATE INDEX runs_asset ON processor_runs(asset_id, processor, status);

CREATE TABLE derived_files (
    id TEXT PRIMARY KEY,
    asset_id TEXT NOT NULL REFERENCES media_assets(id),
    run_id TEXT NOT NULL REFERENCES processor_runs(id),
    kind TEXT NOT NULL CHECK (kind IN ('thumbnail','proxy','keyframe','crop')),
    t_ms INTEGER,
    volume TEXT NOT NULL,
    rel_key TEXT NOT NULL,
    sha256 TEXT NOT NULL
) STRICT;
CREATE INDEX derived_asset ON derived_files(asset_id, kind);

CREATE TABLE tracks (
    id TEXT PRIMARY KEY,
    run_id TEXT NOT NULL REFERENCES processor_runs(id),
    asset_id TEXT NOT NULL REFERENCES media_assets(id),
    category TEXT NOT NULL,
    label TEXT NOT NULL,
    start_ms INTEGER NOT NULL,
    end_ms INTEGER NOT NULL,
    confidence REAL NOT NULL,
    boxes TEXT NOT NULL,
    corrected_category TEXT, -- corrections override; the detector output stays
    revision INTEGER NOT NULL DEFAULT 1
) STRICT;
CREATE INDEX tracks_asset ON tracks(asset_id);

CREATE TABLE observations (
    id TEXT PRIMARY KEY,
    run_id TEXT NOT NULL REFERENCES processor_runs(id),
    asset_id TEXT NOT NULL REFERENCES media_assets(id),
    track_id TEXT REFERENCES tracks(id),
    type TEXT NOT NULL,
    start_ms INTEGER NOT NULL,
    end_ms INTEGER NOT NULL,
    confidence REAL NOT NULL
) STRICT;
CREATE INDEX observations_asset ON observations(asset_id);

CREATE TABLE transcripts (
    id TEXT PRIMARY KEY,
    run_id TEXT NOT NULL REFERENCES processor_runs(id),
    asset_id TEXT NOT NULL REFERENCES media_assets(id),
    language TEXT,
    start_ms INTEGER NOT NULL,
    end_ms INTEGER NOT NULL,
    text TEXT NOT NULL,
    confidence REAL
) STRICT;

CREATE TABLE clip_descriptions (
    id TEXT PRIMARY KEY,
    run_id TEXT NOT NULL REFERENCES processor_runs(id),
    asset_id TEXT NOT NULL REFERENCES media_assets(id),
    language TEXT NOT NULL,
    text TEXT NOT NULL,
    actions TEXT NOT NULL DEFAULT '[]', -- candidates; always 'inferred'
    model TEXT NOT NULL
) STRICT;

CREATE TABLE entities (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('person','pet','visitor')),
    name TEXT NOT NULL,
    aliases TEXT NOT NULL DEFAULT '[]',
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','forgotten')),
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE track_embeddings (
    id TEXT PRIMARY KEY,
    run_id TEXT NOT NULL REFERENCES processor_runs(id),
    track_id TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN ('face','body','pet')),
    model_rev TEXT NOT NULL,
    quality REAL NOT NULL,
    vec BLOB NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX track_embeddings_track ON track_embeddings(track_id);

-- Enrolled samples, created only by an explicit user confirmation.
CREATE TABLE identity_samples (
    id TEXT PRIMARY KEY,
    entity_id TEXT NOT NULL REFERENCES entities(id),
    track_id TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    kind TEXT NOT NULL,
    model_rev TEXT NOT NULL,
    vec BLOB NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE (entity_id, track_id, kind, model_rev)
) STRICT;

CREATE TABLE identity_hypotheses (
    id TEXT PRIMARY KEY,
    track_id TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    entity_id TEXT REFERENCES entities(id), -- NULL = explicit unknown
    score REAL NOT NULL,
    certainty TEXT NOT NULL CHECK (certainty IN ('confirmed','likely','possible','unknown')),
    method TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'current' CHECK (status IN ('current','superseded','rejected')),
    created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX hypotheses_track ON identity_hypotheses(track_id) WHERE status = 'current';
CREATE INDEX hypotheses_entity ON identity_hypotheses(entity_id) WHERE status = 'current';

CREATE TABLE users (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    role TEXT NOT NULL CHECK (role IN ('admin','adult')),
    pass_hash TEXT NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;
CREATE TABLE sessions (
    token_hash TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    csrf TEXT NOT NULL,
    expires_at INTEGER NOT NULL
) STRICT;

CREATE TABLE corrections (
    id TEXT PRIMARY KEY,
    author_id TEXT NOT NULL REFERENCES users(id),
    type TEXT NOT NULL,
    target_type TEXT NOT NULL,
    target_id TEXT NOT NULL,
    expected_revision INTEGER,
    payload TEXT NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE topology_edges (
    from_camera TEXT NOT NULL REFERENCES cameras(id),
    to_camera TEXT NOT NULL REFERENCES cameras(id),
    min_seconds INTEGER NOT NULL,
    max_seconds INTEGER NOT NULL,
    PRIMARY KEY (from_camera, to_camera)
) STRICT;

-- Episodes: stable logical id, immutable revisions.
CREATE TABLE episodes (id TEXT PRIMARY KEY, created_at INTEGER NOT NULL) STRICT;
CREATE TABLE episode_revisions (
    id TEXT PRIMARY KEY,
    episode_id TEXT NOT NULL REFERENCES episodes(id),
    revision INTEGER NOT NULL,
    start_at INTEGER NOT NULL,
    end_at INTEGER NOT NULL,
    confidence REAL NOT NULL,
    status TEXT NOT NULL DEFAULT 'current' CHECK (status IN ('current','superseded','invalidated')),
    method TEXT NOT NULL,
    note TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    UNIQUE (episode_id, revision)
) STRICT;
-- Overlap lookups filter on end_at >= window start, so end_at leads: with
-- start_at first they would scan all history.
CREATE INDEX episode_current ON episode_revisions(end_at, start_at) WHERE status = 'current';
CREATE TABLE episode_assets (
    revision_id TEXT NOT NULL REFERENCES episode_revisions(id) ON DELETE CASCADE,
    asset_id TEXT NOT NULL REFERENCES media_assets(id),
    PRIMARY KEY (revision_id, asset_id)
) STRICT;
CREATE INDEX episode_assets_asset ON episode_assets(asset_id);
-- User split/merge decisions that reconstruction must honour.
CREATE TABLE episode_constraints (
    id INTEGER PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('break_before','join')),
    asset_a TEXT NOT NULL REFERENCES media_assets(id),
    asset_b TEXT REFERENCES media_assets(id),
    correction_id TEXT REFERENCES corrections(id)
) STRICT;

-- A user assertion is evidence of what was said, never an observation.
CREATE TABLE user_notes (
    id TEXT PRIMARY KEY,
    logical_id TEXT NOT NULL,
    revision INTEGER NOT NULL DEFAULT 1,
    author_id TEXT NOT NULL REFERENCES users(id),
    kind TEXT NOT NULL CHECK (kind IN ('note','bought','ran_out','receipt')),
    text TEXT NOT NULL,
    items TEXT NOT NULL DEFAULT '[]',
    occurred_at INTEGER NOT NULL,
    current INTEGER NOT NULL DEFAULT 1,
    created_at INTEGER NOT NULL,
    UNIQUE (logical_id, revision)
) STRICT;

-- Rebuildable projections (I-4, I-9).
CREATE TABLE beliefs (
    prop TEXT NOT NULL,
    subject TEXT NOT NULL,
    value TEXT NOT NULL,
    confidence REAL NOT NULL,
    basis TEXT NOT NULL CHECK (basis IN ('observed','inferred','user_said','unknown')),
    observed_at INTEGER NOT NULL,
    expires_at INTEGER,
    support TEXT NOT NULL,
    PRIMARY KEY (prop, subject)
) STRICT;
CREATE TABLE patterns (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL,
    subject TEXT NOT NULL,
    method TEXT NOT NULL,
    window_days INTEGER NOT NULL,
    n INTEGER NOT NULL,
    eligible_days INTEGER NOT NULL,
    result TEXT NOT NULL,
    computed_at INTEGER NOT NULL,
    UNIQUE (kind, subject)
) STRICT;
CREATE TABLE insights (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL,
    dedup_key TEXT NOT NULL UNIQUE,
    subject TEXT NOT NULL DEFAULT '',
    data TEXT NOT NULL,
    confidence REAL NOT NULL,
    evidence TEXT NOT NULL DEFAULT '[]',
    status TEXT NOT NULL DEFAULT 'candidate' CHECK (status IN ('candidate','dismissed','expired')),
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE search_documents (
    id INTEGER PRIMARY KEY,
    asset_id TEXT NOT NULL REFERENCES media_assets(id),
    run_id TEXT NOT NULL REFERENCES processor_runs(id) ON DELETE CASCADE,
    source TEXT NOT NULL CHECK (source IN ('description','transcript','label')),
    language TEXT,
    text TEXT NOT NULL,
    model_rev TEXT,
    vec BLOB
) STRICT;
CREATE INDEX search_asset ON search_documents(asset_id);
CREATE VIRTUAL TABLE search_fts USING fts5(
    text, content='search_documents', content_rowid='id', tokenize='trigram remove_diacritics 1');
-- +goose StatementBegin
CREATE TRIGGER search_ai AFTER INSERT ON search_documents BEGIN
    INSERT INTO search_fts(rowid, text) VALUES (new.id, new.text);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_ad AFTER DELETE ON search_documents BEGIN
    INSERT INTO search_fts(search_fts, rowid, text) VALUES ('delete', old.id, old.text);
END;
-- +goose StatementEnd

CREATE TABLE audit_log (
    id INTEGER PRIMARY KEY,
    at INTEGER NOT NULL,
    actor TEXT NOT NULL,
    action TEXT NOT NULL,
    detail TEXT NOT NULL DEFAULT '{}' -- identifiers only, never household content
) STRICT;
CREATE TABLE outbox_events (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    at INTEGER NOT NULL,
    type TEXT NOT NULL,
    ref TEXT,
    camera_id TEXT
) STRICT;

CREATE TABLE chat_sessions (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL
) STRICT;

-- +goose Down
DROP TABLE chat_sessions;
DROP TABLE outbox_events;
DROP TABLE audit_log;
DROP TABLE search_fts;
DROP TABLE search_documents;
DROP TABLE insights;
DROP TABLE patterns;
DROP TABLE beliefs;
DROP TABLE user_notes;
DROP TABLE episode_constraints;
DROP TABLE episode_assets;
DROP TABLE episode_revisions;
DROP TABLE episodes;
DROP TABLE topology_edges;
DROP TABLE corrections;
DROP TABLE sessions;
DROP TABLE users;
DROP TABLE identity_hypotheses;
DROP TABLE identity_samples;
DROP TABLE track_embeddings;
DROP TABLE entities;
DROP TABLE clip_descriptions;
DROP TABLE transcripts;
DROP TABLE observations;
DROP TABLE tracks;
DROP TABLE derived_files;
DROP TABLE processor_runs;
DROP TABLE jobs;
DROP TABLE workers;
DROP TABLE coverage_records;
DROP TABLE revocations;
DROP TABLE ingest_receipts;
DROP TABLE media_assets;
DROP TABLE source_events;
DROP TABLE cameras;
DROP TABLE settings;
