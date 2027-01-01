-- +goose Up
-- Restrictions about one subject; they win over any camera permission.
ALTER TABLE entities ADD COLUMN no_identify INTEGER NOT NULL DEFAULT 0;
ALTER TABLE entities ADD COLUMN no_routines INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE entities DROP COLUMN no_identify;
ALTER TABLE entities DROP COLUMN no_routines;
