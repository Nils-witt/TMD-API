-- +goose Up
-- Tells dispatchers when to pick the type; empty when there is none.
ALTER TABLE mission_types ADD COLUMN description text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE mission_types DROP COLUMN description;
