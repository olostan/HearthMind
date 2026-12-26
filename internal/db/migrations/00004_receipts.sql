-- +goose Up
-- A receipt picture is evidence of a purchase as printed; the items are
-- proposals until a person confirms them as a user_notes record.
CREATE TABLE receipts (
    id TEXT PRIMARY KEY,
    author_id TEXT NOT NULL REFERENCES users(id),
    volume TEXT NOT NULL,
    rel_key TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    content_type TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','read','confirmed','failed','erasing')),
    items TEXT NOT NULL DEFAULT '[]',
    model TEXT NOT NULL DEFAULT '',
    purchased_at INTEGER,
    note_id TEXT,
    created_at INTEGER NOT NULL
) STRICT;

-- +goose Down
DROP TABLE receipts;
