-- +goose Up
-- A stay ends by a move to another UHS (no reason), a removal (the patient
-- was assigned in error or never came: release_reason) or a checkout: the
-- patient was there and left (checked_out_by, who checked it out). Only an
-- arrived patient can be checked out.
ALTER TABLE patient_uhs ADD COLUMN checked_out_by text;
ALTER TABLE patient_uhs ADD CONSTRAINT patient_uhs_checked_out
    CHECK (checked_out_by IS NULL
           OR (released_at IS NOT NULL AND arrived_at IS NOT NULL AND release_reason IS NULL));

-- A stay is never rewritten: only its arrival and its end (with the reason
-- or the checkout) are set, each once. Replaces patient_uhs_guard (00032).
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION patient_uhs_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NOT EXISTS (SELECT 1 FROM uhs u WHERE u.id = NEW.uhs AND u.active AND u.deleted_at IS NULL) THEN
            RAISE EXCEPTION 'UHS % is inactive or deleted', NEW.uhs USING ERRCODE = 'check_violation';
        END IF;
        IF NEW.checked_out_by IS NOT NULL THEN
            RAISE EXCEPTION 'a new stay cannot be checked out' USING ERRCODE = 'check_violation';
        END IF;
        RETURN NEW;
    END IF;
    IF NEW.patient <> OLD.patient OR NEW.uhs <> OLD.uhs OR NEW.assigned_at <> OLD.assigned_at
       OR (OLD.released_at IS NOT NULL AND (NEW.released_at IS DISTINCT FROM OLD.released_at
                                            OR NEW.release_reason IS DISTINCT FROM OLD.release_reason
                                            OR NEW.checked_out_by IS DISTINCT FROM OLD.checked_out_by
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
ALTER TABLE patient_uhs DROP CONSTRAINT patient_uhs_checked_out;
ALTER TABLE patient_uhs DROP COLUMN checked_out_by;
