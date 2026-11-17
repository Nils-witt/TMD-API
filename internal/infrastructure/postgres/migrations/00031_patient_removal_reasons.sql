-- +goose Up
-- Patients, their mission links and their UHS stays are never removed from
-- the database: a patient or a link is soft-deleted and a stay released,
-- each with a reason (a stay ended by a move to another UHS has none). The
-- reason constraints are NOT VALID, as rows removed before this migration
-- have no reason; they still apply to every new removal.
ALTER TABLE patients ADD COLUMN deleted_reason text
    CHECK (btrim(deleted_reason) <> '' AND char_length(deleted_reason) <= 500);
ALTER TABLE patients ADD CONSTRAINT patients_deleted_reason_set
    CHECK ((deleted_at IS NULL) = (deleted_reason IS NULL)) NOT VALID;

ALTER TABLE patient_missions ADD COLUMN deleted_reason text
    CHECK (btrim(deleted_reason) <> '' AND char_length(deleted_reason) <= 500);
ALTER TABLE patient_missions ADD CONSTRAINT patient_missions_deleted_reason_set
    CHECK ((deleted_at IS NULL) = (deleted_reason IS NULL)) NOT VALID;

ALTER TABLE patient_uhs ADD COLUMN release_reason text
    CHECK (btrim(release_reason) <> '' AND char_length(release_reason) <= 500);
ALTER TABLE patient_uhs ADD CONSTRAINT patient_uhs_release_reason_released
    CHECK (release_reason IS NULL OR released_at IS NOT NULL);

-- A stay is never rewritten: only its end (and the reason) is set, once.
-- Replaces patient_uhs_guard (00029).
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

-- +goose StatementBegin
CREATE FUNCTION patient_no_delete() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'rows of % are soft-deleted with a reason, never deleted', TG_TABLE_NAME
        USING ERRCODE = 'restrict_violation';
END
$$;
-- +goose StatementEnd

CREATE TRIGGER patients_no_delete BEFORE DELETE ON patients
    FOR EACH ROW EXECUTE FUNCTION patient_no_delete();
CREATE TRIGGER patient_missions_no_delete BEFORE DELETE ON patient_missions
    FOR EACH ROW EXECUTE FUNCTION patient_no_delete();
CREATE TRIGGER patient_uhs_no_delete BEFORE DELETE ON patient_uhs
    FOR EACH ROW EXECUTE FUNCTION patient_no_delete();

-- +goose Down
DROP TRIGGER patient_uhs_no_delete ON patient_uhs;
DROP TRIGGER patient_missions_no_delete ON patient_missions;
DROP TRIGGER patients_no_delete ON patients;
DROP FUNCTION patient_no_delete();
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
       OR (OLD.released_at IS NOT NULL AND NEW.released_at IS DISTINCT FROM OLD.released_at) THEN
        RAISE EXCEPTION 'stay % cannot change', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
ALTER TABLE patient_uhs DROP COLUMN release_reason;
ALTER TABLE patient_missions DROP COLUMN deleted_reason;
ALTER TABLE patients DROP COLUMN deleted_reason;
