-- +goose Up
CREATE TABLE chat_messages (
    id INTEGER PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES chat_sessions(id) ON DELETE CASCADE,
    at INTEGER NOT NULL,
    question TEXT NOT NULL,
    answer TEXT NOT NULL
) STRICT;
CREATE INDEX chat_messages_session ON chat_messages(session_id);
-- Exactly what was sent to an external provider.
CREATE TABLE cloud_dispatches (
    id INTEGER PRIMARY KEY,
    at INTEGER NOT NULL,
    model TEXT NOT NULL,
    sent TEXT NOT NULL
) STRICT;

-- +goose Down
DROP TABLE cloud_dispatches;
DROP TABLE chat_messages;
