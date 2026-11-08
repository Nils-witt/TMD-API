-- +goose Up
-- Missions, their logbook and tasks, and the catalogs they reference (see
-- entities.md). All tables follow the entity convention of migration 00003:
-- UUIDv7 ids, created_* / updated_* maintained by entity_meta(), soft
-- deletion via deleted_at and every change recorded by audit_row_change().
-- Catalog names are unique case-insensitively among active rows.

CREATE TABLE mission_type_groups (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name       text NOT NULL CHECK (btrim(name) <> ''),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX mission_type_groups_name_key ON mission_type_groups (lower(name)) WHERE deleted_at IS NULL;

CREATE TABLE mission_types (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name       text NOT NULL CHECK (btrim(name) <> ''),
    group_id   uuid NOT NULL REFERENCES mission_type_groups (id),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX mission_types_name_key ON mission_types (group_id, lower(name)) WHERE deleted_at IS NULL;

CREATE TABLE logbook_types (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name       text NOT NULL CHECK (btrim(name) <> ''),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX logbook_types_name_key ON logbook_types (lower(name)) WHERE deleted_at IS NULL;

CREATE TABLE file_types (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name       text NOT NULL CHECK (btrim(name) <> ''),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX file_types_name_key ON file_types (lower(name)) WHERE deleted_at IS NULL;

CREATE TABLE missions (
    id                   uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    occurred_event       text NOT NULL CHECK (btrim(occurred_event) <> ''),
    status               text NOT NULL DEFAULT 'draft'
                         CHECK (status IN ('draft', 'open', 'in-progress', 'done', 'closed')),
    -- Sorted and without duplicates (maintained by the application).
    tags                 text[] NOT NULL DEFAULT '{}',
    mission_type         uuid REFERENCES mission_types (id),
    address_street       text NOT NULL DEFAULT '',
    address_house_number text NOT NULL DEFAULT '',
    address_city         text NOT NULL DEFAULT '',
    address_district     text NOT NULL DEFAULT '',
    address_object_name  text NOT NULL DEFAULT '',
    -- {"lat": <number>, "lon": <number>} (WGS 84), one value so that it is
    -- audited as one field.
    address_coordinates  jsonb CHECK (address_coordinates IS NULL OR (
                             jsonb_typeof(address_coordinates -> 'lat') = 'number' AND
                             jsonb_typeof(address_coordinates -> 'lon') = 'number')),
    callee               text NOT NULL DEFAULT '',
    callee_phone         text NOT NULL DEFAULT '',
    created_by           text NOT NULL,
    updated_by           text NOT NULL,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    deleted_at           timestamptz
);
CREATE INDEX missions_tags_idx ON missions USING gin (tags);

-- Log entries and files are immutable; they can only be revoked (revoke_*
-- and deleted_at set together).
CREATE TABLE log_entries (
    id            uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    mission       uuid NOT NULL REFERENCES missions (id),
    -- NULL means a free-text type.
    type_id       uuid REFERENCES logbook_types (id),
    text          text NOT NULL CHECK (btrim(text) <> ''),
    sender        text NOT NULL DEFAULT '',
    receiver      text NOT NULL DEFAULT '',
    revoke_reason text,
    revoked_by    text,
    created_by    text NOT NULL,
    updated_by    text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    deleted_at    timestamptz,
    CHECK ((deleted_at IS NULL) = (revoke_reason IS NULL) AND (deleted_at IS NULL) = (revoked_by IS NULL))
);
CREATE INDEX log_entries_mission_idx ON log_entries (mission, id);

CREATE TABLE log_files (
    id            uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    mission       uuid NOT NULL REFERENCES missions (id),
    entry         uuid NOT NULL REFERENCES log_entries (id),
    name          text NOT NULL CHECK (btrim(name) <> ''),
    content_text  text NOT NULL DEFAULT '',
    type          uuid NOT NULL REFERENCES file_types (id),
    media_type    text NOT NULL,
    size          bigint NOT NULL CHECK (size >= 0),
    -- Lowercase hex SHA-256 of the blob content.
    digest        text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    revoke_reason text,
    revoked_by    text,
    created_by    text NOT NULL,
    updated_by    text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    deleted_at    timestamptz,
    CHECK ((deleted_at IS NULL) = (revoke_reason IS NULL) AND (deleted_at IS NULL) = (revoked_by IS NULL))
);
CREATE INDEX log_files_mission_idx ON log_files (mission, id);
CREATE INDEX log_files_entry_idx ON log_files (entry, id);

-- Tasks are never deleted (deleted_at stays NULL); archiving hides them.
CREATE TABLE tasks (
    id           uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    mission      uuid NOT NULL REFERENCES missions (id),
    name         text NOT NULL CHECK (btrim(name) <> '' AND char_length(name) <= 200),
    description  text NOT NULL DEFAULT '' CHECK (char_length(description) <= 5000),
    scheduled_at timestamptz,
    done_at      timestamptz,
    done_by      text NOT NULL DEFAULT '',
    archived_at  timestamptz,
    archived_by  text NOT NULL DEFAULT '',
    created_by   text NOT NULL,
    updated_by   text NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    deleted_at   timestamptz CHECK (deleted_at IS NULL)
);
CREATE INDEX tasks_mission_idx ON tasks (mission, id);

-- log_immutable rejects any change of a log entry or file other than its
-- revocation (BEFORE UPDATE).
-- +goose StatementBegin
CREATE FUNCTION log_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    mutable constant text[] := ARRAY['revoke_reason', 'revoked_by', 'deleted_at',
                                     'created_at', 'created_by', 'updated_at', 'updated_by'];
BEGIN
    IF OLD.deleted_at IS NOT NULL THEN
        RAISE EXCEPTION '% % is revoked', TG_TABLE_NAME, OLD.id USING ERRCODE = 'check_violation';
    END IF;
    IF (to_jsonb(NEW) - mutable) IS DISTINCT FROM (to_jsonb(OLD) - mutable) THEN
        RAISE EXCEPTION '% rows are immutable', TG_TABLE_NAME USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER log_entries_immutable BEFORE UPDATE ON log_entries
    FOR EACH ROW EXECUTE FUNCTION log_immutable();
CREATE TRIGGER log_files_immutable BEFORE UPDATE ON log_files
    FOR EACH ROW EXECUTE FUNCTION log_immutable();

CREATE TRIGGER mission_type_groups_meta BEFORE INSERT OR UPDATE ON mission_type_groups
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER mission_type_groups_audit AFTER INSERT OR UPDATE OR DELETE ON mission_type_groups
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER mission_types_meta BEFORE INSERT OR UPDATE ON mission_types
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER mission_types_audit AFTER INSERT OR UPDATE OR DELETE ON mission_types
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER logbook_types_meta BEFORE INSERT OR UPDATE ON logbook_types
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER logbook_types_audit AFTER INSERT OR UPDATE OR DELETE ON logbook_types
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER file_types_meta BEFORE INSERT OR UPDATE ON file_types
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER file_types_audit AFTER INSERT OR UPDATE OR DELETE ON file_types
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER missions_meta BEFORE INSERT OR UPDATE ON missions
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER missions_audit AFTER INSERT OR UPDATE OR DELETE ON missions
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER log_entries_meta BEFORE INSERT OR UPDATE ON log_entries
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER log_entries_audit AFTER INSERT OR UPDATE OR DELETE ON log_entries
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER log_files_meta BEFORE INSERT OR UPDATE ON log_files
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER log_files_audit AFTER INSERT OR UPDATE OR DELETE ON log_files
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER tasks_meta BEFORE INSERT OR UPDATE ON tasks
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER tasks_audit AFTER INSERT OR UPDATE OR DELETE ON tasks
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- +goose Down
DROP TABLE tasks;
DROP TABLE log_files;
DROP TABLE log_entries;
DROP FUNCTION log_immutable();
DROP TABLE missions;
DROP TABLE file_types;
DROP TABLE logbook_types;
DROP TABLE mission_types;
DROP TABLE mission_type_groups;
