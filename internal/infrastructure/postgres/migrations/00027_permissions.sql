-- +goose Up
-- Permissions are personal (granted to users directly or to groups, always
-- on) or functional (held only through the user function of a session). A
-- session is a user working as one user function in one mission scope; its
-- function and scope are recorded with every change, next to the user.

CREATE TABLE user_functions (
    id          uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name        text NOT NULL CHECK (btrim(name) <> '' AND char_length(name) <= 100),
    description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 1000),
    created_by  text NOT NULL,
    updated_by  text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    deleted_at  timestamptz
);
CREATE UNIQUE INDEX user_functions_name_key ON user_functions (lower(name)) WHERE deleted_at IS NULL;

-- The functional permissions of a function (checked by the use case). A
-- revoked grant is soft-deleted; granting it again inserts a new row.
CREATE TABLE user_function_permissions (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    function   uuid NOT NULL REFERENCES user_functions (id),
    permission text NOT NULL CHECK (btrim(permission) <> ''),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX user_function_permissions_key ON user_function_permissions (function, permission)
    WHERE deleted_at IS NULL;

-- The groups whose members may choose a function.
CREATE TABLE user_function_groups (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    function   uuid NOT NULL REFERENCES user_functions (id),
    group_id   uuid NOT NULL REFERENCES groups (id),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX user_function_groups_key ON user_function_groups (function, group_id) WHERE deleted_at IS NULL;
CREATE INDEX user_function_groups_group ON user_function_groups (group_id) WHERE deleted_at IS NULL;

-- Personal permissions granted to a user directly.
CREATE TABLE user_permissions (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    user_id    uuid NOT NULL REFERENCES users (id),
    permission text NOT NULL CHECK (btrim(permission) <> ''),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX user_permissions_key ON user_permissions (user_id, permission) WHERE deleted_at IS NULL;

-- Sessions are not entities: they change on every use (last_seen) and are
-- never audited themselves; the changes made in them record their function
-- and scope.
CREATE TABLE sessions (
    id            uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    username      text NOT NULL CHECK (btrim(username) <> ''),
    -- NULL is the implicit "All permissions" function of the admin group.
    function      uuid REFERENCES user_functions (id),
    function_name text NOT NULL,
    -- NULL is the implicit Global scope.
    scope         uuid REFERENCES scopes (id),
    scope_name    text NOT NULL,
    user_agent    text NOT NULL DEFAULT '' CHECK (char_length(user_agent) <= 500),
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_seen     timestamptz NOT NULL DEFAULT now(),
    ended_at      timestamptz,
    end_reason    text CHECK (end_reason IN ('logout', 'idle', 'function_revoked', 'switched', 'admin')),
    CHECK ((ended_at IS NULL) = (end_reason IS NULL))
);
CREATE INDEX sessions_active ON sessions (username) WHERE ended_at IS NULL;
CREATE INDEX sessions_function ON sessions (function) WHERE ended_at IS NULL;

-- An MCP token works as a user function in a scope (scope NULL = Global);
-- without a function it holds personal permissions only.
ALTER TABLE mcp_tokens
    ADD COLUMN function uuid REFERENCES user_functions (id),
    ADD COLUMN scope uuid REFERENCES scopes (id),
    ADD CHECK (function IS NOT NULL OR scope IS NULL);

-- The grants of the permissions that became functional, and of the renamed
-- historic ones, are dropped; admins set up user functions instead.
UPDATE group_permissions SET deleted_at = now()
WHERE deleted_at IS NULL
  AND permission IN ('missions.closed.search', 'missions.closed.details', 'missions.closed.view',
                     'patients.view', 'patients.edit', 'patients.archive.view');

-- Attribution of every change to the session's function and scope (ID and
-- name at the time). Writers set them per transaction next to app.actor:
--   app.function_id, app.function, app.scope_id, app.scope
-- Empty when the change was made without a session.
-- +goose StatementBegin
DO $$
DECLARE
    t text;
BEGIN
    FOR t IN SELECT c.relname FROM pg_trigger tg
             JOIN pg_class c ON c.oid = tg.tgrelid
             JOIN pg_proc p ON p.oid = tg.tgfoid
             WHERE p.proname = 'entity_meta' AND NOT tg.tgisinternal
    LOOP
        EXECUTE format('ALTER TABLE %I
            ADD COLUMN created_function_id text NOT NULL DEFAULT '''',
            ADD COLUMN created_function    text NOT NULL DEFAULT '''',
            ADD COLUMN created_scope_id    text NOT NULL DEFAULT '''',
            ADD COLUMN created_scope       text NOT NULL DEFAULT '''',
            ADD COLUMN updated_function_id text NOT NULL DEFAULT '''',
            ADD COLUMN updated_function    text NOT NULL DEFAULT '''',
            ADD COLUMN updated_scope_id    text NOT NULL DEFAULT '''',
            ADD COLUMN updated_scope       text NOT NULL DEFAULT ''''', t);
    END LOOP;
END
$$;
-- +goose StatementEnd

ALTER TABLE audit_log
    ADD COLUMN function_id text NOT NULL DEFAULT '',
    ADD COLUMN function    text NOT NULL DEFAULT '',
    ADD COLUMN scope_id    text NOT NULL DEFAULT '',
    ADD COLUMN scope       text NOT NULL DEFAULT '';

-- audit_attribution returns the transaction's attribution setting name
-- (function_id, function, scope_id or scope), empty if unset.
-- +goose StatementBegin
CREATE FUNCTION audit_attribution(name text) RETURNS text
LANGUAGE sql STABLE AS $$
SELECT coalesce(current_setting('app.' || name, true), '')
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entity_meta() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    meta constant text[] := ARRAY['created_at', 'created_by', 'updated_at', 'updated_by',
        'created_function_id', 'created_function', 'created_scope_id', 'created_scope',
        'updated_function_id', 'updated_function', 'updated_scope_id', 'updated_scope'];
    actor text := audit_actor();
    if_match text;
BEGIN
    IF TG_OP = 'INSERT' THEN
        NEW.created_by := actor;
        NEW.created_at := now();
        NEW.created_function_id := audit_attribution('function_id');
        NEW.created_function := audit_attribution('function');
        NEW.created_scope_id := audit_attribution('scope_id');
        NEW.created_scope := audit_attribution('scope');
        NEW.updated_by := actor;
        NEW.updated_at := now();
        NEW.updated_function_id := NEW.created_function_id;
        NEW.updated_function := NEW.created_function;
        NEW.updated_scope_id := NEW.created_scope_id;
        NEW.updated_scope := NEW.created_scope;
        RETURN NEW;
    END IF;
    if_match := current_setting('app.if_match', true);
    IF if_match IS NOT NULL AND if_match <> '' AND OLD.updated_at <> now() THEN
        IF to_jsonb(OLD) ->> 'id' = split_part(if_match, ' ', 1) THEN
            IF NOT (date_trunc('milliseconds', OLD.updated_at)
                    = ANY (string_to_array(split_part(if_match, ' ', 2), ',')::timestamptz[])) THEN
                RAISE EXCEPTION 'precondition failed: % % was changed', TG_TABLE_NAME, to_jsonb(OLD) ->> 'id'
                    USING ERRCODE = 'UG412';
            END IF;
        END IF;
    END IF;
    NEW.created_by := OLD.created_by;
    NEW.created_at := OLD.created_at;
    NEW.created_function_id := OLD.created_function_id;
    NEW.created_function := OLD.created_function;
    NEW.created_scope_id := OLD.created_scope_id;
    NEW.created_scope := OLD.created_scope;
    IF (to_jsonb(NEW) - meta) IS DISTINCT FROM (to_jsonb(OLD) - meta) THEN
        NEW.updated_by := actor;
        NEW.updated_at := now();
        NEW.updated_function_id := audit_attribution('function_id');
        NEW.updated_function := audit_attribution('function');
        NEW.updated_scope_id := audit_attribution('scope_id');
        NEW.updated_scope := audit_attribution('scope');
    ELSE
        NEW.updated_by := OLD.updated_by;
        NEW.updated_at := OLD.updated_at;
        NEW.updated_function_id := OLD.updated_function_id;
        NEW.updated_function := OLD.updated_function;
        NEW.updated_scope_id := OLD.updated_scope_id;
        NEW.updated_scope := OLD.updated_scope;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION audit_row_change() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    meta constant text[] := ARRAY['created_at', 'created_by', 'updated_at', 'updated_by',
        'created_function_id', 'created_function', 'created_scope_id', 'created_scope',
        'updated_function_id', 'updated_function', 'updated_scope_id', 'updated_scope'];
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
    INSERT INTO audit_log (actor, entity_type, entity_id, action, changes, function_id, function, scope_id, scope)
    VALUES (audit_actor(), TG_TABLE_NAME, (coalesce(new_row, old_row) ->> id_col)::uuid, action, changes,
            audit_attribution('function_id'), audit_attribution('function'),
            audit_attribution('scope_id'), audit_attribution('scope'));
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION log_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    mutable constant text[] := ARRAY['revoke_reason', 'revoked_by', 'deleted_at', 'pinned_at', 'pinned_by',
        'created_at', 'created_by', 'updated_at', 'updated_by',
        'created_function_id', 'created_function', 'created_scope_id', 'created_scope',
        'updated_function_id', 'updated_function', 'updated_scope_id', 'updated_scope'];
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

CREATE TRIGGER user_functions_meta BEFORE INSERT OR UPDATE ON user_functions
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER user_functions_audit AFTER INSERT OR UPDATE OR DELETE ON user_functions
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER user_function_permissions_meta BEFORE INSERT OR UPDATE ON user_function_permissions
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER user_function_permissions_audit AFTER INSERT OR UPDATE OR DELETE ON user_function_permissions
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER user_function_groups_meta BEFORE INSERT OR UPDATE ON user_function_groups
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER user_function_groups_audit AFTER INSERT OR UPDATE OR DELETE ON user_function_groups
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER user_permissions_meta BEFORE INSERT OR UPDATE ON user_permissions
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER user_permissions_audit AFTER INSERT OR UPDATE OR DELETE ON user_permissions
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- The new tables were created before their triggers, so the loop above
-- skipped them.
ALTER TABLE user_functions
    ADD COLUMN created_function_id text NOT NULL DEFAULT '', ADD COLUMN created_function text NOT NULL DEFAULT '',
    ADD COLUMN created_scope_id text NOT NULL DEFAULT '', ADD COLUMN created_scope text NOT NULL DEFAULT '',
    ADD COLUMN updated_function_id text NOT NULL DEFAULT '', ADD COLUMN updated_function text NOT NULL DEFAULT '',
    ADD COLUMN updated_scope_id text NOT NULL DEFAULT '', ADD COLUMN updated_scope text NOT NULL DEFAULT '';
ALTER TABLE user_function_permissions
    ADD COLUMN created_function_id text NOT NULL DEFAULT '', ADD COLUMN created_function text NOT NULL DEFAULT '',
    ADD COLUMN created_scope_id text NOT NULL DEFAULT '', ADD COLUMN created_scope text NOT NULL DEFAULT '',
    ADD COLUMN updated_function_id text NOT NULL DEFAULT '', ADD COLUMN updated_function text NOT NULL DEFAULT '',
    ADD COLUMN updated_scope_id text NOT NULL DEFAULT '', ADD COLUMN updated_scope text NOT NULL DEFAULT '';
ALTER TABLE user_function_groups
    ADD COLUMN created_function_id text NOT NULL DEFAULT '', ADD COLUMN created_function text NOT NULL DEFAULT '',
    ADD COLUMN created_scope_id text NOT NULL DEFAULT '', ADD COLUMN created_scope text NOT NULL DEFAULT '',
    ADD COLUMN updated_function_id text NOT NULL DEFAULT '', ADD COLUMN updated_function text NOT NULL DEFAULT '',
    ADD COLUMN updated_scope_id text NOT NULL DEFAULT '', ADD COLUMN updated_scope text NOT NULL DEFAULT '';
ALTER TABLE user_permissions
    ADD COLUMN created_function_id text NOT NULL DEFAULT '', ADD COLUMN created_function text NOT NULL DEFAULT '',
    ADD COLUMN created_scope_id text NOT NULL DEFAULT '', ADD COLUMN created_scope text NOT NULL DEFAULT '',
    ADD COLUMN updated_function_id text NOT NULL DEFAULT '', ADD COLUMN updated_function text NOT NULL DEFAULT '',
    ADD COLUMN updated_scope_id text NOT NULL DEFAULT '', ADD COLUMN updated_scope text NOT NULL DEFAULT '';

-- +goose Down
DROP TABLE user_permissions;
DROP TABLE sessions;
ALTER TABLE mcp_tokens DROP COLUMN function, DROP COLUMN scope;
DROP TABLE user_function_groups;
DROP TABLE user_function_permissions;
DROP TABLE user_functions;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION log_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    mutable constant text[] := ARRAY['revoke_reason', 'revoked_by', 'deleted_at', 'pinned_at', 'pinned_by',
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

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION audit_row_change() RETURNS trigger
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

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entity_meta() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    meta constant text[] := ARRAY['created_at', 'created_by', 'updated_at', 'updated_by'];
    actor text := audit_actor();
    if_match text;
BEGIN
    IF TG_OP = 'INSERT' THEN
        NEW.created_by := actor;
        NEW.created_at := now();
        NEW.updated_by := actor;
        NEW.updated_at := now();
        RETURN NEW;
    END IF;
    if_match := current_setting('app.if_match', true);
    IF if_match IS NOT NULL AND if_match <> '' AND OLD.updated_at <> now() THEN
        IF to_jsonb(OLD) ->> 'id' = split_part(if_match, ' ', 1) THEN
            IF NOT (date_trunc('milliseconds', OLD.updated_at)
                    = ANY (string_to_array(split_part(if_match, ' ', 2), ',')::timestamptz[])) THEN
                RAISE EXCEPTION 'precondition failed: % % was changed', TG_TABLE_NAME, to_jsonb(OLD) ->> 'id'
                    USING ERRCODE = 'UG412';
            END IF;
        END IF;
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

DROP FUNCTION audit_attribution(text);

ALTER TABLE audit_log DROP COLUMN function_id, DROP COLUMN function, DROP COLUMN scope_id, DROP COLUMN scope;

-- +goose StatementBegin
DO $$
DECLARE
    t text;
BEGIN
    FOR t IN SELECT c.relname FROM pg_trigger tg
             JOIN pg_class c ON c.oid = tg.tgrelid
             JOIN pg_proc p ON p.oid = tg.tgfoid
             WHERE p.proname = 'entity_meta' AND NOT tg.tgisinternal
    LOOP
        EXECUTE format('ALTER TABLE %I
            DROP COLUMN created_function_id, DROP COLUMN created_function,
            DROP COLUMN created_scope_id, DROP COLUMN created_scope,
            DROP COLUMN updated_function_id, DROP COLUMN updated_function,
            DROP COLUMN updated_scope_id, DROP COLUMN updated_scope', t);
    END LOOP;
END
$$;
-- +goose StatementEnd
