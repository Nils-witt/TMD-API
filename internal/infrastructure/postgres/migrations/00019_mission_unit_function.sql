-- +goose Up
-- Snapshot of the unit's function at assignment, like unit_name and
-- unit_call_sign; empty when the units server reports none.
ALTER TABLE mission_units ADD COLUMN unit_function text NOT NULL DEFAULT ''
    CHECK (char_length(unit_function) <= 100);

-- +goose Down
ALTER TABLE mission_units DROP COLUMN unit_function;
