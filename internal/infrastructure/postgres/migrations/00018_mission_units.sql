-- +goose Up
-- Units of the units server assigned to missions. A unit is on at most one
-- mission at a time (mission_units_active_unit); releasing it keeps the row
-- as history, so assignments are never deleted. unit_name and
-- unit_call_sign, unit_function are a snapshot from the assignment: the units live on the
-- units server and may change or disappear.
CREATE TABLE mission_units (
    id             uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    mission        uuid NOT NULL REFERENCES missions (id),
    unit_id        text NOT NULL CHECK (btrim(unit_id) <> '' AND char_length(unit_id) <= 200),
    unit_name      text NOT NULL DEFAULT '' CHECK (char_length(unit_name) <= 500),
    unit_call_sign text NOT NULL DEFAULT '' CHECK (char_length(unit_call_sign) <= 500),
    unit_function  text NOT NULL DEFAULT '' CHECK (char_length(unit_function) <= 100),
    released_at    timestamptz,
    released_by    text NOT NULL DEFAULT '',
    created_by     text NOT NULL,
    updated_by     text NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    deleted_at     timestamptz CHECK (deleted_at IS NULL),
    CHECK ((released_at IS NULL) = (released_by = ''))
);
CREATE UNIQUE INDEX mission_units_active_unit ON mission_units (unit_id) WHERE released_at IS NULL;
CREATE INDEX mission_units_mission_idx ON mission_units (mission, id);

CREATE TRIGGER mission_units_meta BEFORE INSERT OR UPDATE ON mission_units
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER mission_units_audit AFTER INSERT OR UPDATE OR DELETE ON mission_units
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- Closing a mission releases its units, in the same transaction, however it
-- is closed (a request or a workflow).
-- +goose StatementBegin
CREATE FUNCTION release_mission_units() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status = 'closed' AND OLD.status IS DISTINCT FROM 'closed' THEN
        UPDATE mission_units SET released_at = now(), released_by = audit_actor()
        WHERE mission = NEW.id AND released_at IS NULL;
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER missions_release_units AFTER UPDATE ON missions
    FOR EACH ROW EXECUTE FUNCTION release_mission_units();

-- +goose Down
DROP TRIGGER missions_release_units ON missions;
DROP FUNCTION release_mission_units();
DROP TABLE mission_units;
