-- +goose Up
-- The triage category of a patient; not_set until one is given.
ALTER TABLE patients ADD COLUMN critical_category text NOT NULL DEFAULT 'not_set'
    CHECK (critical_category IN ('red', 'yellow', 'green', 'not_set'));

-- +goose Down
ALTER TABLE patients DROP COLUMN critical_category;
