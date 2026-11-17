-- +goose Up
-- Patients and the missions they are linked to. Every field of a patient is
-- optional (NULL = unknown), so an unknown patient can be recorded. A patient
-- that is not deleted is always linked to at least one mission; the links to
-- a closed mission are frozen.
CREATE TABLE patients (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    first_name text CHECK (char_length(first_name) BETWEEN 1 AND 200),
    last_name  text CHECK (char_length(last_name) BETWEEN 1 AND 200),
    birth_date date,
    event      text CHECK (char_length(event) BETWEEN 1 AND 200),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);

CREATE TABLE patient_missions (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    patient    uuid NOT NULL REFERENCES patients (id),
    mission    uuid NOT NULL REFERENCES missions (id),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX patient_missions_key ON patient_missions (patient, mission) WHERE deleted_at IS NULL;
CREATE INDEX patient_missions_mission_idx ON patient_missions (mission) WHERE deleted_at IS NULL;

-- The name and event filters of GET /api/v1/patients are case-insensitive
-- substring matches (ILIKE '%…%'), like the mission search (00023).
CREATE INDEX patients_first_name_trgm_idx ON patients USING gin (first_name gin_trgm_ops) WHERE deleted_at IS NULL;
CREATE INDEX patients_last_name_trgm_idx ON patients USING gin (last_name gin_trgm_ops) WHERE deleted_at IS NULL;
CREATE INDEX patients_event_trgm_idx ON patients USING gin (event gin_trgm_ops) WHERE deleted_at IS NULL;

CREATE TRIGGER patients_meta BEFORE INSERT OR UPDATE ON patients
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER patients_audit AFTER INSERT OR UPDATE OR DELETE ON patients
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER patient_missions_meta BEFORE INSERT OR UPDATE ON patient_missions
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER patient_missions_audit AFTER INSERT OR UPDATE OR DELETE ON patient_missions
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- A patient that is not deleted has at least one link that is not deleted.
-- Checked at commit, so a patient and its first link are created, and a link
-- replaced, in one transaction.
-- +goose StatementBegin
CREATE FUNCTION patient_has_mission() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    pid uuid;
BEGIN
    -- NEW / OLD are of the trigger's table: only the branch of that table
    -- may name its columns.
    IF TG_TABLE_NAME = 'patients' THEN
        IF TG_OP = 'DELETE' THEN
            pid := OLD.id;
        ELSE
            pid := NEW.id;
        END IF;
    ELSIF TG_OP = 'DELETE' THEN
        pid := OLD.patient;
    ELSE
        pid := NEW.patient;
    END IF;
    IF EXISTS (SELECT 1 FROM patients p WHERE p.id = pid AND p.deleted_at IS NULL)
       AND NOT EXISTS (SELECT 1 FROM patient_missions pm WHERE pm.patient = pid AND pm.deleted_at IS NULL) THEN
        RAISE EXCEPTION 'patient % must be linked to at least one mission', pid
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE CONSTRAINT TRIGGER patients_has_mission AFTER INSERT OR UPDATE OR DELETE ON patients
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION patient_has_mission();
CREATE CONSTRAINT TRIGGER patient_missions_has_mission AFTER INSERT OR UPDATE OR DELETE ON patient_missions
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION patient_has_mission();

-- The links to a closed mission are frozen: none is added or removed, except
-- removing those of a patient being deleted.
-- +goose StatementBegin
CREATE FUNCTION patient_mission_frozen() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' AND NEW.deleted_at IS NOT NULL THEN
        RETURN NEW;
    END IF;
    IF TG_OP = 'UPDATE' THEN
        IF NOT (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL) THEN
            RETURN NEW;
        END IF;
        IF EXISTS (SELECT 1 FROM patients p WHERE p.id = NEW.patient AND p.deleted_at IS NOT NULL) THEN
            RETURN NEW;
        END IF;
    END IF;
    IF EXISTS (SELECT 1 FROM missions m WHERE m.id = NEW.mission AND m.status = 'closed') THEN
        RAISE EXCEPTION 'mission % is closed: its patient links are frozen', NEW.mission
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER patient_missions_frozen BEFORE INSERT OR UPDATE ON patient_missions
    FOR EACH ROW EXECUTE FUNCTION patient_mission_frozen();

-- +goose Down
DROP TABLE patient_missions;
DROP TABLE patients;
DROP FUNCTION patient_mission_frozen();
DROP FUNCTION patient_has_mission();
