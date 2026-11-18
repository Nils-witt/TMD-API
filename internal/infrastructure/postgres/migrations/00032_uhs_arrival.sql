-- +goose Up
-- A patient assigned to an UHS from a mission is inbound until the UHS staff
-- mark its arrival (arrived_at, arrived_by); a walk-in arrives with its
-- first stay. Stays from before this migration count as arrived when they
-- started.
ALTER TABLE patient_uhs ADD COLUMN arrived_at timestamptz;
ALTER TABLE patient_uhs ADD COLUMN arrived_by text;
-- The constraints go in before the backfill: the UPDATE queues events for the
-- deferred patient_uhs_has_place trigger, and no ALTER TABLE may follow it in
-- this transaction (SQLSTATE 55006).
ALTER TABLE patient_uhs ADD CONSTRAINT patient_uhs_arrived_after_assigned
    CHECK (arrived_at >= assigned_at AND (released_at IS NULL OR arrived_at <= released_at));
ALTER TABLE patient_uhs ADD CONSTRAINT patient_uhs_arrived_by_set
    CHECK ((arrived_at IS NULL) = (arrived_by IS NULL));
SELECT set_config('app.actor', 'migration', true);
UPDATE patient_uhs SET arrived_at = assigned_at, arrived_by = created_by;

-- A stay is never rewritten: only its arrival and its end (with the reason)
-- are set, each once. Replaces patient_uhs_guard (00031).
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION patient_uhs_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NOT EXISTS (SELECT 1 FROM uhs u WHERE u.id = NEW.uhs AND u.active AND u.deleted_at IS NULL) THEN
            RAISE EXCEPTION 'UHS % is inactive or deleted', NEW.uhs USING ERRCODE = 'check_violation';
        END IF;
        RETURN NEW;
    END IF;
    IF NEW.patient <> OLD.patient OR NEW.uhs <> OLD.uhs OR NEW.assigned_at <> OLD.assigned_at
       OR (OLD.released_at IS NOT NULL AND (NEW.released_at IS DISTINCT FROM OLD.released_at
                                            OR NEW.release_reason IS DISTINCT FROM OLD.release_reason
                                            OR NEW.arrived_at IS DISTINCT FROM OLD.arrived_at))
       OR (OLD.arrived_at IS NOT NULL AND (NEW.arrived_at IS DISTINCT FROM OLD.arrived_at
                                           OR NEW.arrived_by IS DISTINCT FROM OLD.arrived_by)) THEN
        RAISE EXCEPTION 'stay % cannot change', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION patient_uhs_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NOT EXISTS (SELECT 1 FROM uhs u WHERE u.id = NEW.uhs AND u.active AND u.deleted_at IS NULL) THEN
            RAISE EXCEPTION 'UHS % is inactive or deleted', NEW.uhs USING ERRCODE = 'check_violation';
        END IF;
        RETURN NEW;
    END IF;
    IF NEW.patient <> OLD.patient OR NEW.uhs <> OLD.uhs OR NEW.assigned_at <> OLD.assigned_at
       OR (OLD.released_at IS NOT NULL AND (NEW.released_at IS DISTINCT FROM OLD.released_at
                                            OR NEW.release_reason IS DISTINCT FROM OLD.release_reason)) THEN
        RAISE EXCEPTION 'stay % cannot change', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
ALTER TABLE patient_uhs DROP CONSTRAINT patient_uhs_arrived_by_set;
ALTER TABLE patient_uhs DROP CONSTRAINT patient_uhs_arrived_after_assigned;
ALTER TABLE patient_uhs DROP COLUMN arrived_by;
ALTER TABLE patient_uhs DROP COLUMN arrived_at;
