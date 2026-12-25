-- +goose Up
CREATE TABLE push_subscriptions (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    endpoint TEXT NOT NULL UNIQUE,
    created_at INTEGER NOT NULL
) STRICT;
CREATE TABLE notification_prefs (
    user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    quiet_from TEXT NOT NULL DEFAULT '22:00',
    quiet_to TEXT NOT NULL DEFAULT '08:00',
    muted TEXT NOT NULL DEFAULT '[]',
    digest_time TEXT NOT NULL DEFAULT ''  -- '' = no digest
) STRICT;
-- One row per person and subject: a subject is announced at most once.
CREATE TABLE notifications (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    class TEXT NOT NULL CHECK (class IN ('insight','alert','digest')),
    kind TEXT NOT NULL,
    ref TEXT NOT NULL DEFAULT '',
    dedup_key TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','sent','suppressed')),
    created_at INTEGER NOT NULL,
    sent_at INTEGER,
    UNIQUE (user_id, dedup_key)
) STRICT;
CREATE INDEX notifications_pending ON notifications(status, created_at);

-- +goose Down
DROP TABLE notifications;
DROP TABLE notification_prefs;
DROP TABLE push_subscriptions;
