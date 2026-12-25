-- +goose Up
ALTER TABLE observations ADD COLUMN object_track_id TEXT REFERENCES tracks(id) ON DELETE CASCADE;
-- Anonymous turn label within one clip; it never identifies anyone.
ALTER TABLE transcripts ADD COLUMN speaker TEXT;

-- +goose Down
ALTER TABLE transcripts DROP COLUMN speaker;
ALTER TABLE observations DROP COLUMN object_track_id;
