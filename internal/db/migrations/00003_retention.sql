-- +goose Up
-- 0 keeps originals forever. Only an administrator enables eviction (I-24).
ALTER TABLE cameras ADD COLUMN retain_days INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE cameras DROP COLUMN retain_days;
