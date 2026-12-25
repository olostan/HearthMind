-- +goose Up
-- A day told as a story, derived from clip descriptions. Rows are revisions; the
-- newest of a date is shown. Names are references, filled in when read.
CREATE TABLE day_stories (
    id TEXT PRIMARY KEY,
    day TEXT NOT NULL,
    paragraphs TEXT NOT NULL,
    fingerprint TEXT NOT NULL, -- of the exact input text and version
    version TEXT NOT NULL,
    model TEXT NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX day_stories_day ON day_stories(day, created_at);

-- A person asked for a day's story now.
CREATE TABLE story_requests (
    day TEXT PRIMARY KEY,
    created_at INTEGER NOT NULL,
    failed INTEGER NOT NULL DEFAULT 0
) STRICT;

-- +goose Down
DROP TABLE story_requests;
DROP TABLE day_stories;
