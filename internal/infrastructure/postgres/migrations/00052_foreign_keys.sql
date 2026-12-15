-- +goose Up
-- Every reference to another row of this database is a foreign key.
--
-- Who did something stays recorded by name (created_by, revoked_by, …: the
-- username at the time, or a service actor such as "system" or
-- "workflow:<id>"), and gains the user's ID next to it (created_by_id,
-- revoked_by_id, …) with a foreign key to users. The ID is NULL for service
-- actors and for names no user has. The function and scope IDs of a change
-- (created_function_id, …, audit_log.function_id) become UUIDs referencing
-- user_functions and scopes; NULL for the implicit "All permissions"
-- function, the Global scope and changes without a session, whose names stay
-- in created_function, created_scope, ….
--
-- Usernames that identify a user (sessions, user_preferences, the owner of a
-- dashboard layout) become user IDs; ID lists (the tags of a message, the
-- users a report is shared with, its signatures) become tables.
--
-- None of the referenced rows is ever deleted: users, functions, scopes,
-- tags and UHS are soft-deleted. So the foreign keys need no ON DELETE
-- action and no index on the referencing side.

-- uuid_or_null casts v to a UUID, NULL if it is none (a placeholder such as
-- "all", "system" or "").
-- +goose StatementBegin
CREATE FUNCTION uuid_or_null(v text) RETURNS uuid
LANGUAGE sql IMMUTABLE AS $$
SELECT CASE WHEN v ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN v::uuid END
$$;
-- +goose StatementEnd

-- user_id_of returns the ID of the user named username, deleted or not; NULL
-- for a service actor or an unknown name.
-- +goose StatementBegin
CREATE FUNCTION user_id_of(username text) RETURNS uuid
LANGUAGE sql STABLE AS $$
SELECT u.id FROM users u WHERE u.username = lower(user_id_of.username)
$$;
-- +goose StatementEnd

-- audit_attribution_id returns the transaction's attribution setting name
-- (function_id or scope_id) as a UUID; NULL for a placeholder.
-- +goose StatementBegin
CREATE FUNCTION audit_attribution_id(name text) RETURNS uuid
LANGUAGE sql STABLE AS $$
SELECT uuid_or_null(audit_attribution(name))
$$;
-- +goose StatementEnd

-- The entity tables: the user IDs of their actors, and their function and
-- scope IDs as foreign keys. Triggers are off while the rows are filled in,
-- so that neither their metadata nor the audit log changes.
-- +goose StatementBegin
DO $$
DECLARE
    t text;
BEGIN
    FOR t IN SELECT c.relname FROM pg_trigger tg
             JOIN pg_class c ON c.oid = tg.tgrelid
             JOIN pg_proc p ON p.oid = tg.tgfoid
             WHERE p.proname = 'entity_meta' AND tg.tgname = c.relname || '_meta' AND NOT tg.tgisinternal
    LOOP
        EXECUTE format('ALTER TABLE %I DISABLE TRIGGER USER', t);
        EXECUTE format('ALTER TABLE %1$I
            ADD COLUMN created_by_id uuid REFERENCES users (id),
            ADD COLUMN updated_by_id uuid REFERENCES users (id),
            ALTER COLUMN created_function_id DROP DEFAULT, ALTER COLUMN created_function_id DROP NOT NULL,
            ALTER COLUMN created_function_id TYPE uuid USING uuid_or_null(created_function_id),
            ALTER COLUMN created_scope_id DROP DEFAULT, ALTER COLUMN created_scope_id DROP NOT NULL,
            ALTER COLUMN created_scope_id TYPE uuid USING uuid_or_null(created_scope_id),
            ALTER COLUMN updated_function_id DROP DEFAULT, ALTER COLUMN updated_function_id DROP NOT NULL,
            ALTER COLUMN updated_function_id TYPE uuid USING uuid_or_null(updated_function_id),
            ALTER COLUMN updated_scope_id DROP DEFAULT, ALTER COLUMN updated_scope_id DROP NOT NULL,
            ALTER COLUMN updated_scope_id TYPE uuid USING uuid_or_null(updated_scope_id)', t);
        EXECUTE format('UPDATE %1$I x SET
            created_by_id = user_id_of(x.created_by),
            updated_by_id = user_id_of(x.updated_by),
            created_function_id = (SELECT f.id FROM user_functions f WHERE f.id = x.created_function_id),
            created_scope_id = (SELECT s.id FROM scopes s WHERE s.id = x.created_scope_id),
            updated_function_id = (SELECT f.id FROM user_functions f WHERE f.id = x.updated_function_id),
            updated_scope_id = (SELECT s.id FROM scopes s WHERE s.id = x.updated_scope_id)', t);
        EXECUTE format('ALTER TABLE %1$I
            ADD CONSTRAINT %2$I FOREIGN KEY (created_function_id) REFERENCES user_functions (id),
            ADD CONSTRAINT %3$I FOREIGN KEY (created_scope_id) REFERENCES scopes (id),
            ADD CONSTRAINT %4$I FOREIGN KEY (updated_function_id) REFERENCES user_functions (id),
            ADD CONSTRAINT %5$I FOREIGN KEY (updated_scope_id) REFERENCES scopes (id)',
            t, t || '_created_function_id_fkey', t || '_created_scope_id_fkey',
            t || '_updated_function_id_fkey', t || '_updated_scope_id_fkey');
        EXECUTE format('ALTER TABLE %I ENABLE TRIGGER USER', t);
    END LOOP;
END
$$;
-- +goose StatementEnd

ALTER TABLE audit_log
    ADD COLUMN actor_id uuid REFERENCES users (id),
    ALTER COLUMN function_id DROP DEFAULT, ALTER COLUMN function_id DROP NOT NULL,
    ALTER COLUMN function_id TYPE uuid USING uuid_or_null(function_id),
    ALTER COLUMN scope_id DROP DEFAULT, ALTER COLUMN scope_id DROP NOT NULL,
    ALTER COLUMN scope_id TYPE uuid USING uuid_or_null(scope_id);
UPDATE audit_log a SET
    actor_id = user_id_of(a.actor),
    function_id = (SELECT f.id FROM user_functions f WHERE f.id = a.function_id),
    scope_id = (SELECT s.id FROM scopes s WHERE s.id = a.scope_id);
ALTER TABLE audit_log
    ADD CONSTRAINT audit_log_function_id_fkey FOREIGN KEY (function_id) REFERENCES user_functions (id),
    ADD CONSTRAINT audit_log_scope_id_fkey FOREIGN KEY (scope_id) REFERENCES scopes (id);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entity_meta() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    meta constant text[] := ARRAY['created_at', 'created_by', 'created_by_id', 'updated_at', 'updated_by', 'updated_by_id',
        'created_function_id', 'created_function', 'created_scope_id', 'created_scope',
        'updated_function_id', 'updated_function', 'updated_scope_id', 'updated_scope'];
    actor text := audit_actor();
    if_match text;
BEGIN
    IF TG_OP = 'INSERT' THEN
        NEW.created_by := actor;
        NEW.created_by_id := user_id_of(actor);
        NEW.created_at := now();
        NEW.created_function_id := audit_attribution_id('function_id');
        NEW.created_function := audit_attribution('function');
        NEW.created_scope_id := audit_attribution_id('scope_id');
        NEW.created_scope := audit_attribution('scope');
        NEW.updated_by := actor;
        NEW.updated_by_id := NEW.created_by_id;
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
    NEW.created_by_id := OLD.created_by_id;
    NEW.created_at := OLD.created_at;
    NEW.created_function_id := OLD.created_function_id;
    NEW.created_function := OLD.created_function;
    NEW.created_scope_id := OLD.created_scope_id;
    NEW.created_scope := OLD.created_scope;
    IF (to_jsonb(NEW) - meta) IS DISTINCT FROM (to_jsonb(OLD) - meta) THEN
        NEW.updated_by := actor;
        NEW.updated_by_id := user_id_of(actor);
        NEW.updated_at := now();
        NEW.updated_function_id := audit_attribution_id('function_id');
        NEW.updated_function := audit_attribution('function');
        NEW.updated_scope_id := audit_attribution_id('scope_id');
        NEW.updated_scope := audit_attribution('scope');
    ELSE
        NEW.updated_by := OLD.updated_by;
        NEW.updated_by_id := OLD.updated_by_id;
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

-- The user IDs of actors are derived from their names, so a change records
-- the name only.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION audit_row_change() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    meta constant text[] := ARRAY['created_at', 'created_by', 'created_by_id', 'updated_at', 'updated_by', 'updated_by_id',
        'created_function_id', 'created_function', 'created_scope_id', 'created_scope',
        'updated_function_id', 'updated_function', 'updated_scope_id', 'updated_scope',
        'revoked_by_id', 'pinned_by_id', 'acknowledged_by_id', 'released_by_id', 'arrived_by_id',
        'checked_out_by_id', 'signed_by_id', 'done_by_id', 'archived_by_id'];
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
    INSERT INTO audit_log (actor, actor_id, entity_type, entity_id, action, changes, function_id, function, scope_id, scope)
    VALUES (audit_actor(), user_id_of(audit_actor()), TG_TABLE_NAME, (coalesce(new_row, old_row) ->> id_col)::uuid,
            action, changes, audit_attribution_id('function_id'), audit_attribution('function'),
            audit_attribution_id('scope_id'), audit_attribution('scope'));
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- actor_user_ids sets the user ID column <name>_id of each actor column
-- <name> given as argument when the actor changes: NULL for a service actor
-- or an unknown name.
-- +goose StatementBegin
CREATE FUNCTION actor_user_ids() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    new_row constant jsonb := to_jsonb(NEW);
    ids jsonb := '{}';
    col text;
BEGIN
    FOREACH col IN ARRAY TG_ARGV LOOP
        IF TG_OP = 'INSERT' OR new_row -> col IS DISTINCT FROM to_jsonb(OLD) -> col THEN
            ids := ids || jsonb_build_object(col || '_id', user_id_of(new_row ->> col));
        END IF;
    END LOOP;
    RETURN jsonb_populate_record(NEW, ids);
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION log_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    mutable constant text[] := ARRAY['revoke_reason', 'revoked_by', 'revoked_by_id', 'deleted_at',
        'pinned_at', 'pinned_by', 'pinned_by_id',
        'created_at', 'created_by', 'created_by_id', 'updated_at', 'updated_by', 'updated_by_id',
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

-- The tags of a message moved to message_tag_links, so a message no longer
-- changes at all.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION message_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    mutable constant text[] := ARRAY['updated_at', 'updated_by', 'updated_by_id', 'updated_function_id',
        'updated_function', 'updated_scope_id', 'updated_scope'];
BEGIN
    IF (to_jsonb(NEW) - mutable) IS DISTINCT FROM (to_jsonb(OLD) - mutable) THEN
        RAISE EXCEPTION 'messages cannot change' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION message_receiver_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    ack constant text[] := ARRAY['acknowledged_at', 'acknowledged_by', 'acknowledged_by_id'];
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'message receivers cannot be deleted' USING ERRCODE = 'check_violation';
    END IF;
    IF OLD.kind <> 'to' OR OLD.acknowledged_at IS NOT NULL OR NEW.acknowledged_at IS NULL
        OR (to_jsonb(NEW) - ack) IS DISTINCT FROM (to_jsonb(OLD) - ack) THEN
        RAISE EXCEPTION 'a message receiver can only be acknowledged, once, as a To receiver'
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- The other actor columns. Each table's actor_ids trigger fires before its
-- guards and meta trigger (triggers fire by name).
-- +goose StatementBegin
DO $$
DECLARE
    actors constant jsonb := '{
        "log_entries": ["revoked_by"],
        "log_files": ["revoked_by", "pinned_by"],
        "message_receivers": ["acknowledged_by"],
        "mission_units": ["released_by"],
        "patient_uhs": ["arrived_by", "checked_out_by"],
        "reports": ["signed_by"],
        "tasks": ["done_by", "archived_by"]
    }';
    t text;
    cols text[];
    col text;
BEGIN
    FOR t IN SELECT jsonb_object_keys(actors) LOOP
        cols := ARRAY(SELECT jsonb_array_elements_text(actors -> t));
        EXECUTE format('ALTER TABLE %I DISABLE TRIGGER USER', t);
        FOREACH col IN ARRAY cols LOOP
            EXECUTE format('ALTER TABLE %1$I ADD COLUMN %2$I uuid REFERENCES users (id)', t, col || '_id');
            EXECUTE format('UPDATE %1$I SET %2$I = user_id_of(%3$I) WHERE %3$I IS NOT NULL', t, col || '_id', col);
        END LOOP;
        EXECUTE format('ALTER TABLE %I ENABLE TRIGGER USER', t);
        EXECUTE format('CREATE TRIGGER %I BEFORE INSERT OR UPDATE ON %I FOR EACH ROW EXECUTE FUNCTION actor_user_ids(%s)',
            t || '_actor_ids', t, (SELECT string_agg(quote_literal(c), ', ') FROM unnest(cols) c));
    END LOOP;
END
$$;
-- +goose StatementEnd

-- The sender function of a message: NULL for "All permissions", like the
-- function of a session.
ALTER TABLE messages DISABLE TRIGGER USER;
ALTER TABLE messages DROP CONSTRAINT messages_sender_function_id_check,
    ALTER COLUMN sender_function_id DROP NOT NULL,
    ALTER COLUMN sender_function_id TYPE uuid USING uuid_or_null(sender_function_id);
UPDATE messages m SET sender_function_id = NULL
WHERE sender_function_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM user_functions f WHERE f.id = m.sender_function_id);
ALTER TABLE messages ADD CONSTRAINT messages_sender_function_id_fkey
    FOREIGN KEY (sender_function_id) REFERENCES user_functions (id);

-- The tags of a message in their order (position). Like the receivers they
-- are covered by the message's meta, and the audit log records them under
-- the message's ID.
CREATE TABLE message_tag_links (
    message  uuid NOT NULL REFERENCES messages (id),
    tag      uuid NOT NULL REFERENCES message_tags (id),
    position integer NOT NULL CHECK (position >= 0),
    PRIMARY KEY (message, tag)
);
CREATE INDEX message_tag_links_tag_idx ON message_tag_links (tag, message);
INSERT INTO message_tag_links (message, tag, position)
SELECT m.id, t.tag, min(t.ord) - 1
FROM messages m
CROSS JOIN LATERAL unnest(m.tags) WITH ORDINALITY AS t (tag, ord)
WHERE EXISTS (SELECT 1 FROM message_tags g WHERE g.id = t.tag)
GROUP BY m.id, t.tag;
ALTER TABLE messages DROP COLUMN tags;
ALTER TABLE messages ENABLE TRIGGER USER;
CREATE TRIGGER message_tag_links_audit AFTER INSERT OR UPDATE OR DELETE ON message_tag_links
    FOR EACH ROW EXECUTE FUNCTION audit_row_change('message');

-- Functions are never deleted, so the receivers can reference them.
ALTER TABLE message_receivers ADD CONSTRAINT message_receivers_function_fkey
    FOREIGN KEY (function) REFERENCES user_functions (id);

-- Sessions: the user by ID, and the UHS. Sessions of users without a row
-- (none since every caller is imported on sign-in) cannot be resumed and
-- are dropped.
ALTER TABLE sessions ADD COLUMN user_id uuid REFERENCES users (id);
UPDATE sessions s SET user_id = user_id_of(s.username);
DELETE FROM sessions WHERE user_id IS NULL;
UPDATE sessions s SET uhs = NULL WHERE uhs IS NOT NULL AND NOT EXISTS (SELECT 1 FROM uhs u WHERE u.id = s.uhs);
DROP INDEX sessions_active;
ALTER TABLE sessions
    ALTER COLUMN user_id SET NOT NULL,
    DROP COLUMN username,
    ADD CONSTRAINT sessions_uhs_fkey FOREIGN KEY (uhs) REFERENCES uhs (id);
CREATE INDEX sessions_active ON sessions (user_id) WHERE ended_at IS NULL;

-- Dashboard layouts and preferences: their user by ID. User layouts and
-- preferences of users without a row are dropped.
ALTER TABLE dashboard_layouts DISABLE TRIGGER USER;
ALTER TABLE user_preferences DISABLE TRIGGER USER;
ALTER TABLE dashboard_layouts ADD COLUMN owner_id uuid REFERENCES users (id);
UPDATE dashboard_layouts l SET owner_id = user_id_of(l.owner) WHERE l.owner IS NOT NULL;
UPDATE user_preferences p SET default_layout_id = NULL
WHERE p.default_layout_id IN (SELECT id FROM dashboard_layouts WHERE owner IS NOT NULL AND owner_id IS NULL);
DELETE FROM dashboard_layouts WHERE owner IS NOT NULL AND owner_id IS NULL;
DROP INDEX dashboard_layouts_owner_idx;
ALTER TABLE dashboard_layouts DROP COLUMN owner,
    ADD CONSTRAINT dashboard_layouts_owner_check CHECK ((scope = 'user') = (owner_id IS NOT NULL));
CREATE INDEX dashboard_layouts_owner_idx ON dashboard_layouts (owner_id, id) WHERE deleted_at IS NULL;

ALTER TABLE user_preferences ADD COLUMN user_id uuid REFERENCES users (id);
UPDATE user_preferences p SET user_id = user_id_of(p.username);
DELETE FROM user_preferences WHERE user_id IS NULL;
ALTER TABLE user_preferences ALTER COLUMN user_id SET NOT NULL, DROP COLUMN username;
CREATE UNIQUE INDEX user_preferences_user_key ON user_preferences (user_id) WHERE deleted_at IS NULL;
ALTER TABLE dashboard_layouts ENABLE TRIGGER USER;
ALTER TABLE user_preferences ENABLE TRIGGER USER;

-- Reports: the users they are shared with and their signatures (in order;
-- user_id NULL for a signer who is no user) as tables. The groups they are
-- shared with stay names: they come from the token's groups claim, not from
-- the groups table.
CREATE TABLE report_shared_users (
    report  uuid NOT NULL REFERENCES reports (id),
    user_id uuid NOT NULL REFERENCES users (id),
    PRIMARY KEY (report, user_id)
);
CREATE INDEX report_shared_users_user_idx ON report_shared_users (user_id, report);
CREATE TABLE report_signatures (
    report    uuid NOT NULL REFERENCES reports (id),
    position  integer NOT NULL CHECK (position >= 0),
    user_id   uuid REFERENCES users (id),
    name      text NOT NULL,
    signed_at timestamptz NOT NULL,
    PRIMARY KEY (report, position)
);
CREATE INDEX report_signatures_user_idx ON report_signatures (user_id, report) WHERE user_id IS NOT NULL;
INSERT INTO report_shared_users (report, user_id)
SELECT DISTINCT r.id, u.id FROM reports r CROSS JOIN LATERAL unnest(r.shared_users) AS s (id) JOIN users u ON u.id = s.id;
INSERT INTO report_signatures (report, position, user_id, name, signed_at)
SELECT r.id, s.ord - 1, (SELECT u.id FROM users u WHERE u.id = uuid_or_null(s.sig ->> 'user_id')),
       s.sig ->> 'name', (s.sig ->> 'signed_at')::timestamptz
FROM reports r CROSS JOIN LATERAL jsonb_array_elements(r.signatures) WITH ORDINALITY AS s (sig, ord)
WHERE r.signatures IS NOT NULL;
-- Dropping signatures drops the check of the signed columns with it.
ALTER TABLE reports DROP COLUMN shared_users, DROP COLUMN signatures,
    ADD CONSTRAINT reports_signed_check CHECK ((signed_digest IS NULL) = (signed_size IS NULL)
       AND (signed_digest IS NULL) = (signed_note IS NULL)
       AND (signed_digest IS NULL) = (signed_by IS NULL)
       AND (signed_digest IS NULL) = (signed_at IS NULL));
CREATE TRIGGER report_shared_users_audit AFTER INSERT OR UPDATE OR DELETE ON report_shared_users
    FOR EACH ROW EXECUTE FUNCTION audit_row_change('report');
CREATE TRIGGER report_signatures_audit AFTER INSERT OR UPDATE OR DELETE ON report_signatures
    FOR EACH ROW EXECUTE FUNCTION audit_row_change('report');

-- +goose Down
DROP TRIGGER report_signatures_audit ON report_signatures;
DROP TRIGGER report_shared_users_audit ON report_shared_users;
ALTER TABLE reports DISABLE TRIGGER USER;
ALTER TABLE reports DROP CONSTRAINT reports_signed_check,
    ADD COLUMN shared_users uuid[] NOT NULL DEFAULT '{}',
    ADD COLUMN signatures jsonb CHECK (signatures IS NULL OR jsonb_typeof(signatures) = 'array');
UPDATE reports r SET shared_users = coalesce((SELECT array_agg(s.user_id ORDER BY s.user_id)
                                             FROM report_shared_users s WHERE s.report = r.id), '{}');
UPDATE reports r SET signatures = coalesce((SELECT jsonb_agg(jsonb_build_object(
        'user_id', s.user_id, 'name', s.name, 'signed_at', s.signed_at) ORDER BY s.position)
    FROM report_signatures s WHERE s.report = r.id), '[]')
WHERE r.signed_digest IS NOT NULL;
ALTER TABLE reports ADD CHECK ((signed_digest IS NULL) = (signed_size IS NULL)
       AND (signed_digest IS NULL) = (signatures IS NULL)
       AND (signed_digest IS NULL) = (signed_note IS NULL)
       AND (signed_digest IS NULL) = (signed_by IS NULL)
       AND (signed_digest IS NULL) = (signed_at IS NULL));
CREATE INDEX reports_signatures_idx ON reports USING gin (signatures jsonb_path_ops);
CREATE INDEX reports_shared_users_idx ON reports USING gin (shared_users);
ALTER TABLE reports ENABLE TRIGGER USER;
DROP TABLE report_signatures;
DROP TABLE report_shared_users;

ALTER TABLE dashboard_layouts DISABLE TRIGGER USER;
ALTER TABLE user_preferences DISABLE TRIGGER USER;
DROP INDEX user_preferences_user_key;
ALTER TABLE user_preferences ADD COLUMN username text;
UPDATE user_preferences p SET username = (SELECT u.username FROM users u WHERE u.id = p.user_id);
DELETE FROM user_preferences WHERE username IS NULL;
ALTER TABLE user_preferences DROP COLUMN user_id,
    ALTER COLUMN username SET NOT NULL,
    ADD CHECK (username = lower(username) AND username <> '');
CREATE UNIQUE INDEX user_preferences_username_key ON user_preferences (username) WHERE deleted_at IS NULL;
DROP INDEX dashboard_layouts_owner_idx;
ALTER TABLE dashboard_layouts ADD COLUMN owner text CHECK (owner = lower(owner));
UPDATE dashboard_layouts l SET owner = (SELECT u.username FROM users u WHERE u.id = l.owner_id);
ALTER TABLE dashboard_layouts DROP CONSTRAINT dashboard_layouts_owner_check, DROP COLUMN owner_id,
    ADD CONSTRAINT dashboard_layouts_owner_check CHECK ((scope = 'user') = (owner IS NOT NULL));
CREATE INDEX dashboard_layouts_owner_idx ON dashboard_layouts (owner, id) WHERE deleted_at IS NULL;
ALTER TABLE dashboard_layouts ENABLE TRIGGER USER;
ALTER TABLE user_preferences ENABLE TRIGGER USER;

DROP INDEX sessions_active;
ALTER TABLE sessions DROP CONSTRAINT sessions_uhs_fkey, ADD COLUMN username text;
UPDATE sessions s SET username = (SELECT u.username FROM users u WHERE u.id = s.user_id);
ALTER TABLE sessions DROP COLUMN user_id,
    ALTER COLUMN username SET NOT NULL,
    ADD CHECK (btrim(username) <> '');
CREATE INDEX sessions_active ON sessions (username) WHERE ended_at IS NULL;

ALTER TABLE message_receivers DROP CONSTRAINT message_receivers_function_fkey;

DROP TRIGGER message_tag_links_audit ON message_tag_links;
ALTER TABLE messages DISABLE TRIGGER USER;
ALTER TABLE messages ADD COLUMN tags uuid[] NOT NULL DEFAULT '{}' CHECK (array_position(tags, NULL) IS NULL);
UPDATE messages m SET tags = coalesce((SELECT array_agg(t.tag ORDER BY t.position, t.tag)
                                      FROM message_tag_links t WHERE t.message = m.id), '{}');
DROP TABLE message_tag_links;
ALTER TABLE messages DROP CONSTRAINT messages_sender_function_id_fkey,
    ALTER COLUMN sender_function_id TYPE text USING coalesce(sender_function_id::text, 'all'),
    ALTER COLUMN sender_function_id SET NOT NULL,
    ADD CONSTRAINT messages_sender_function_id_check CHECK (sender_function_id <> '');
ALTER TABLE messages ENABLE TRIGGER USER;

-- +goose StatementBegin
DO $$
DECLARE
    actors constant jsonb := '{
        "log_entries": ["revoked_by"],
        "log_files": ["revoked_by", "pinned_by"],
        "message_receivers": ["acknowledged_by"],
        "mission_units": ["released_by"],
        "patient_uhs": ["arrived_by", "checked_out_by"],
        "reports": ["signed_by"],
        "tasks": ["done_by", "archived_by"]
    }';
    t text;
    col text;
BEGIN
    FOR t IN SELECT jsonb_object_keys(actors) LOOP
        EXECUTE format('DROP TRIGGER %I ON %I', t || '_actor_ids', t);
        FOR col IN SELECT jsonb_array_elements_text(actors -> t) LOOP
            EXECUTE format('ALTER TABLE %I DROP COLUMN %I', t, col || '_id');
        END LOOP;
    END LOOP;
END
$$;
-- +goose StatementEnd
DROP FUNCTION actor_user_ids();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION message_receiver_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'message receivers cannot be deleted' USING ERRCODE = 'check_violation';
    END IF;
    IF OLD.kind <> 'to' OR OLD.acknowledged_at IS NOT NULL OR NEW.acknowledged_at IS NULL
        OR (to_jsonb(NEW) - ARRAY['acknowledged_at', 'acknowledged_by'])
            IS DISTINCT FROM (to_jsonb(OLD) - ARRAY['acknowledged_at', 'acknowledged_by']) THEN
        RAISE EXCEPTION 'a message receiver can only be acknowledged, once, as a To receiver'
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION message_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    mutable constant text[] := ARRAY['tags', 'updated_at', 'updated_by', 'updated_function_id',
        'updated_function', 'updated_scope_id', 'updated_scope'];
BEGIN
    IF (to_jsonb(NEW) - mutable) IS DISTINCT FROM (to_jsonb(OLD) - mutable) THEN
        RAISE EXCEPTION 'only the tags of a message may change' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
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

ALTER TABLE audit_log DROP CONSTRAINT audit_log_function_id_fkey, DROP CONSTRAINT audit_log_scope_id_fkey,
    DROP COLUMN actor_id,
    ALTER COLUMN function_id TYPE text USING coalesce(function_id::text, ''),
    ALTER COLUMN function_id SET DEFAULT '', ALTER COLUMN function_id SET NOT NULL,
    ALTER COLUMN scope_id TYPE text USING coalesce(scope_id::text, ''),
    ALTER COLUMN scope_id SET DEFAULT '', ALTER COLUMN scope_id SET NOT NULL;

-- +goose StatementBegin
DO $$
DECLARE
    t text;
    c text;
BEGIN
    FOR t IN SELECT c.relname FROM pg_trigger tg
             JOIN pg_class c ON c.oid = tg.tgrelid
             JOIN pg_proc p ON p.oid = tg.tgfoid
             WHERE p.proname = 'entity_meta' AND tg.tgname = c.relname || '_meta' AND NOT tg.tgisinternal
    LOOP
        EXECUTE format('ALTER TABLE %I DROP COLUMN created_by_id, DROP COLUMN updated_by_id', t);
        FOREACH c IN ARRAY ARRAY['created_function_id', 'created_scope_id', 'updated_function_id', 'updated_scope_id'] LOOP
            EXECUTE format('ALTER TABLE %1$I DROP CONSTRAINT %2$I,
                ALTER COLUMN %3$I TYPE text USING coalesce(%3$I::text, ''''),
                ALTER COLUMN %3$I SET DEFAULT '''', ALTER COLUMN %3$I SET NOT NULL', t, t || '_' || c || '_fkey', c);
        END LOOP;
    END LOOP;
END
$$;
-- +goose StatementEnd

DROP FUNCTION audit_attribution_id(text);
DROP FUNCTION user_id_of(text);
DROP FUNCTION uuid_or_null(text);
