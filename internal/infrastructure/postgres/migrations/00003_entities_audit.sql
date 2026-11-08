-- +goose Up
-- Entity convention (see CLAUDE.md): UUIDv7 primary keys, created_by /
-- updated_by usernames, created_at / updated_at timestamps, soft deletion via
-- deleted_at, and every change recorded in audit_log by triggers.
--
-- Writers must set the acting username per transaction:
--   SELECT set_config('app.actor', '<username>', true);
-- Writes without an actor fail.

-- gen_uuid_v7 returns an RFC 9562 version 7 UUID (Unix ms timestamp prefix).
-- PostgreSQL 18 ships uuidv7(); this keeps PostgreSQL 17 supported.
-- +goose StatementBegin
CREATE FUNCTION gen_uuid_v7() RETURNS uuid
LANGUAGE sql VOLATILE AS $$
SELECT encode(
    set_bit(set_bit(
        overlay(uuid_send(gen_random_uuid())
                PLACING substring(int8send(floor(extract(epoch FROM clock_timestamp()) * 1000)::bigint) FROM 3)
                FROM 1 FOR 6),
    52, 1), 53, 1),
    'hex')::uuid
$$;
-- +goose StatementEnd

-- audit_actor returns the acting username of the current transaction and
-- raises if none is set, so no change can go unattributed.
-- +goose StatementBegin
CREATE FUNCTION audit_actor() RETURNS text
LANGUAGE plpgsql STABLE AS $$
DECLARE
    actor text := current_setting('app.actor', true);
BEGIN
    IF actor IS NULL OR actor = '' THEN
        RAISE EXCEPTION 'app.actor is not set: writes to audited tables need an acting user'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN actor;
END
$$;
-- +goose StatementEnd

CREATE TABLE audit_log (
    id          uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    occurred_at timestamptz NOT NULL DEFAULT now(),
    actor       text NOT NULL,
    entity_type text NOT NULL,
    entity_id   uuid NOT NULL,
    action      text NOT NULL CHECK (action IN ('create', 'update', 'delete')),
    -- {"<column>": {"old": <json>, "new": <json>}, ...}
    changes     jsonb NOT NULL
);
CREATE INDEX audit_log_entity_idx ON audit_log (entity_type, entity_id, id);
CREATE INDEX audit_log_actor_idx ON audit_log (actor, id);

-- entity_meta maintains created_* / updated_* (BEFORE INSERT OR UPDATE). An
-- update that changes no other column keeps the previous metadata, so
-- idempotent writes (e.g. the periodic LDAP sync) leave no trace.
-- +goose StatementBegin
CREATE FUNCTION entity_meta() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    meta constant text[] := ARRAY['created_at', 'created_by', 'updated_at', 'updated_by'];
    actor text := audit_actor();
BEGIN
    IF TG_OP = 'INSERT' THEN
        NEW.created_by := actor;
        NEW.created_at := now();
        NEW.updated_by := actor;
        NEW.updated_at := now();
        RETURN NEW;
    END IF;
    NEW.created_by := OLD.created_by;
    NEW.created_at := OLD.created_at;
    IF (to_jsonb(NEW) - meta) IS DISTINCT FROM (to_jsonb(OLD) - meta) THEN
        NEW.updated_by := actor;
        NEW.updated_at := now();
    ELSE
        NEW.updated_by := OLD.updated_by;
        NEW.updated_at := OLD.updated_at;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- audit_row_change records a row change in audit_log (AFTER INSERT OR UPDATE
-- OR DELETE, FOR EACH ROW). TG_ARGV[0] names the column holding the entity
-- id (default "id"); the table name is the entity type. Metadata columns are
-- not recorded as changes, and updates without changes are skipped. Setting
-- deleted_at is recorded as a delete.
-- +goose StatementBegin
CREATE FUNCTION audit_row_change() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    meta constant text[] := ARRAY['created_at', 'created_by', 'updated_at', 'updated_by'];
    id_col text := coalesce(TG_ARGV[0], 'id');
    old_row jsonb;
    new_row jsonb;
    changes jsonb := '{}';
    action text;
    k text;
BEGIN
    IF TG_OP <> 'INSERT' THEN
        old_row := to_jsonb(OLD) - meta;
    END IF;
    IF TG_OP <> 'DELETE' THEN
        new_row := to_jsonb(NEW) - meta;
    END IF;

    FOR k IN SELECT jsonb_object_keys(coalesce(new_row, old_row)) LOOP
        IF coalesce(old_row -> k, 'null') IS DISTINCT FROM coalesce(new_row -> k, 'null') THEN
            changes := changes || jsonb_build_object(k, jsonb_build_object(
                'old', coalesce(old_row -> k, 'null'),
                'new', coalesce(new_row -> k, 'null')));
        END IF;
    END LOOP;
    IF changes = '{}' THEN
        RETURN NULL;
    END IF;

    action := CASE
        WHEN TG_OP = 'INSERT' THEN 'create'
        WHEN TG_OP = 'DELETE' THEN 'delete'
        WHEN old_row ->> 'deleted_at' IS NULL AND new_row ->> 'deleted_at' IS NOT NULL THEN 'delete'
        ELSE 'update'
    END;
    INSERT INTO audit_log (actor, entity_type, entity_id, action, changes)
    VALUES (audit_actor(), TG_TABLE_NAME, (coalesce(new_row, old_row) ->> id_col)::uuid, action, changes);
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- Groups and memberships are recreated; the next login or LDAP sync of each
-- user repopulates them.
DROP TABLE user_groups;
DROP TABLE groups;

-- Users keep their rows: the LDAP sync only refreshes known users. The
-- directory identifier moves to directory_id; id becomes a UUIDv7.
ALTER TABLE users DROP CONSTRAINT users_pkey;
ALTER TABLE users RENAME COLUMN id TO directory_id;
ALTER TABLE users ADD CONSTRAINT users_directory_id_key UNIQUE (directory_id);
ALTER TABLE users ADD COLUMN id uuid NOT NULL DEFAULT gen_uuid_v7();
ALTER TABLE users ADD PRIMARY KEY (id);
ALTER TABLE users
    ADD COLUMN created_by text NOT NULL DEFAULT 'system',
    ADD COLUMN updated_by text NOT NULL DEFAULT 'system',
    ADD COLUMN deleted_at timestamptz;
ALTER TABLE users
    ALTER COLUMN created_by DROP DEFAULT,
    ALTER COLUMN updated_by DROP DEFAULT;

CREATE TABLE groups (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    dn         text NOT NULL UNIQUE CHECK (dn = lower(dn)),
    name       text NOT NULL,
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);

CREATE TABLE user_groups (
    user_id  uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    group_id uuid NOT NULL REFERENCES groups (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, group_id)
);
CREATE INDEX user_groups_group_id_idx ON user_groups (group_id);

CREATE TRIGGER users_meta BEFORE INSERT OR UPDATE ON users
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER users_audit AFTER INSERT OR UPDATE OR DELETE ON users
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER groups_meta BEFORE INSERT OR UPDATE ON groups
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER groups_audit AFTER INSERT OR UPDATE OR DELETE ON groups
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
-- Memberships are recorded under the user's id.
CREATE TRIGGER user_groups_audit AFTER INSERT OR UPDATE OR DELETE ON user_groups
    FOR EACH ROW EXECUTE FUNCTION audit_row_change('user_id');

-- +goose Down
DROP TABLE user_groups;
DROP TABLE groups;

DROP TRIGGER users_audit ON users;
DROP TRIGGER users_meta ON users;
ALTER TABLE users DROP CONSTRAINT users_pkey;
ALTER TABLE users DROP COLUMN id, DROP COLUMN created_by, DROP COLUMN updated_by, DROP COLUMN deleted_at;
ALTER TABLE users DROP CONSTRAINT users_directory_id_key;
ALTER TABLE users RENAME COLUMN directory_id TO id;
ALTER TABLE users ADD PRIMARY KEY (id);

CREATE TABLE groups (
    id         text PRIMARY KEY CHECK (id = lower(id)),
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE user_groups (
    user_id  text NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    group_id text NOT NULL REFERENCES groups (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, group_id)
);
CREATE INDEX user_groups_group_id_idx ON user_groups (group_id);

DROP TABLE audit_log;
DROP FUNCTION audit_row_change();
DROP FUNCTION entity_meta();
DROP FUNCTION audit_actor();
DROP FUNCTION gen_uuid_v7();
