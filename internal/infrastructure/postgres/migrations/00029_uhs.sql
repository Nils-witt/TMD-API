-- +goose Up
-- UHS (Unfallhilfsstellen): places patients are cared for, each in one
-- mission scope (NULL = Global). A patient is in at most one UHS at a time;
-- every stay is a row of patient_uhs, so its moves are kept.
CREATE TABLE uhs (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name       text NOT NULL CHECK (btrim(name) <> '' AND char_length(name) <= 100),
    active     boolean NOT NULL DEFAULT true,
    scope      uuid REFERENCES scopes (id),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    created_function_id text NOT NULL DEFAULT '',
    created_function    text NOT NULL DEFAULT '',
    created_scope_id    text NOT NULL DEFAULT '',
    created_scope       text NOT NULL DEFAULT '',
    updated_function_id text NOT NULL DEFAULT '',
    updated_function    text NOT NULL DEFAULT '',
    updated_scope_id    text NOT NULL DEFAULT '',
    updated_scope       text NOT NULL DEFAULT '',
    deleted_at timestamptz
);
-- Unique per scope; COALESCE makes Global (NULL) one group too.
CREATE UNIQUE INDEX uhs_name_key ON uhs (COALESCE(scope, '00000000-0000-0000-0000-000000000000'::uuid), lower(name))
    WHERE deleted_at IS NULL;

-- One row per stay; released_at NULL marks the current one.
CREATE TABLE patient_uhs (
    id          uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    patient     uuid NOT NULL REFERENCES patients (id),
    uhs         uuid NOT NULL REFERENCES uhs (id),
    assigned_at timestamptz NOT NULL DEFAULT now(),
    released_at timestamptz CHECK (released_at >= assigned_at),
    created_by  text NOT NULL,
    updated_by  text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    created_function_id text NOT NULL DEFAULT '',
    created_function    text NOT NULL DEFAULT '',
    created_scope_id    text NOT NULL DEFAULT '',
    created_scope       text NOT NULL DEFAULT '',
    updated_function_id text NOT NULL DEFAULT '',
    updated_function    text NOT NULL DEFAULT '',
    updated_scope_id    text NOT NULL DEFAULT '',
    updated_scope       text NOT NULL DEFAULT '',
    deleted_at  timestamptz
);
CREATE UNIQUE INDEX patient_uhs_current_key ON patient_uhs (patient)
    WHERE released_at IS NULL AND deleted_at IS NULL;
CREATE INDEX patient_uhs_current_uhs_idx ON patient_uhs (uhs)
    WHERE released_at IS NULL AND deleted_at IS NULL;
CREATE INDEX patient_uhs_patient_idx ON patient_uhs (patient, assigned_at) WHERE deleted_at IS NULL;

CREATE TRIGGER uhs_meta BEFORE INSERT OR UPDATE ON uhs
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER uhs_audit AFTER INSERT OR UPDATE OR DELETE ON uhs
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER patient_uhs_meta BEFORE INSERT OR UPDATE ON patient_uhs
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER patient_uhs_audit AFTER INSERT OR UPDATE OR DELETE ON patient_uhs
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- An UHS keeps its scope (its patients' scope follows from it), and is not
-- deleted while patients are in it.
-- +goose StatementBegin
CREATE FUNCTION uhs_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.scope IS DISTINCT FROM OLD.scope THEN
        RAISE EXCEPTION 'the scope of UHS % cannot change', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    IF OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL AND EXISTS (
        SELECT 1 FROM patient_uhs s WHERE s.uhs = OLD.id AND s.released_at IS NULL AND s.deleted_at IS NULL) THEN
        RAISE EXCEPTION 'UHS % still has patients', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER uhs_guard BEFORE UPDATE ON uhs
    FOR EACH ROW EXECUTE FUNCTION uhs_guard();

-- A stay starts in an active UHS and is never rewritten: only its end is set,
-- once (or the row deleted).
-- +goose StatementBegin
CREATE FUNCTION patient_uhs_guard() RETURNS trigger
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

CREATE TRIGGER patient_uhs_guard BEFORE INSERT OR UPDATE ON patient_uhs
    FOR EACH ROW EXECUTE FUNCTION patient_uhs_guard();

-- A patient that is not deleted has a mission link or an UHS stay (a
-- walk-in), checked at commit. Replaces patient_has_mission (00026).
DROP TRIGGER patients_has_mission ON patients;
DROP TRIGGER patient_missions_has_mission ON patient_missions;
DROP FUNCTION patient_has_mission();

-- +goose StatementBegin
CREATE FUNCTION patient_has_place() RETURNS trigger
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
       AND NOT EXISTS (SELECT 1 FROM patient_missions pm WHERE pm.patient = pid AND pm.deleted_at IS NULL)
       AND NOT EXISTS (SELECT 1 FROM patient_uhs s WHERE s.patient = pid AND s.deleted_at IS NULL) THEN
        RAISE EXCEPTION 'patient % must be linked to a mission or have an UHS stay', pid
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE CONSTRAINT TRIGGER patients_has_place AFTER INSERT OR UPDATE OR DELETE ON patients
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION patient_has_place();
CREATE CONSTRAINT TRIGGER patient_missions_has_place AFTER INSERT OR UPDATE OR DELETE ON patient_missions
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION patient_has_place();
CREATE CONSTRAINT TRIGGER patient_uhs_has_place AFTER INSERT OR UPDATE OR DELETE ON patient_uhs
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION patient_has_place();

-- Every UHS has its own user function (created, renamed and deleted with
-- it). Its name follows the UHS's, which is unique only per scope, so UHS
-- functions are left out of the unique function names.
ALTER TABLE user_functions ADD COLUMN uhs uuid REFERENCES uhs (id);
CREATE UNIQUE INDEX user_functions_uhs_key ON user_functions (uhs) WHERE deleted_at IS NULL;
DROP INDEX user_functions_name_key;
CREATE UNIQUE INDEX user_functions_name_key ON user_functions (lower(name)) WHERE deleted_at IS NULL AND uhs IS NULL;

-- The UHS of the session's function when it started.
ALTER TABLE sessions ADD COLUMN uhs uuid;

-- +goose Down
ALTER TABLE sessions DROP COLUMN uhs;
DROP INDEX user_functions_name_key;
CREATE UNIQUE INDEX user_functions_name_key ON user_functions (lower(name)) WHERE deleted_at IS NULL;
DROP INDEX user_functions_uhs_key;
ALTER TABLE user_functions DROP COLUMN uhs;
DROP TRIGGER patients_has_place ON patients;
DROP TRIGGER patient_missions_has_place ON patient_missions;
DROP TABLE patient_uhs;
DROP TABLE uhs;
DROP FUNCTION patient_has_place();
DROP FUNCTION patient_uhs_guard();
DROP FUNCTION uhs_guard();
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
