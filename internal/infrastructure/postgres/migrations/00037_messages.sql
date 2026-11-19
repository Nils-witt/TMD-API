-- +goose Up
-- In-application chat: messages written within a mission scope from the
-- sender's user function to one or more receiving functions. The admin turns
-- the chat on per scope (scopes.chat_enabled, message_settings for the
-- implicit Global scope).

ALTER TABLE scopes ADD COLUMN chat_enabled boolean NOT NULL DEFAULT false;

-- Only a function that can receive messages may be addressed; an always-CC
-- function is added as CC to every message of every scope.
ALTER TABLE user_functions
    ADD COLUMN can_receive_messages boolean NOT NULL DEFAULT false,
    ADD COLUMN always_cc            boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT user_functions_always_cc_check CHECK (NOT always_cc OR can_receive_messages);

-- A single active row, as map_settings: the display labels of the priorities
-- I-IV (stored as 1-4) and whether the chat is on in the Global scope.
CREATE TABLE message_settings (
    id                  uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    priority_labels     text[] NOT NULL DEFAULT '{I,II,III,IV}' CHECK (
        cardinality(priority_labels) = 4 AND array_position(priority_labels, NULL) IS NULL),
    global_chat_enabled boolean NOT NULL DEFAULT false,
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
CREATE UNIQUE INDEX message_settings_singleton_key ON message_settings ((true)) WHERE deleted_at IS NULL;

CREATE TRIGGER message_settings_meta BEFORE INSERT OR UPDATE ON message_settings
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER message_settings_audit AFTER INSERT OR UPDATE OR DELETE ON message_settings
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- Tags of messages. A global tag (global, without a scope) is offered in
-- every scope and changed by admins only; a scope tag belongs to one scope
-- (NULL = Global). Names are unique among the active tags a scope sees on
-- its own; deleting is soft, so messages keep showing the name.
CREATE TABLE message_tags (
    id     uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name   text NOT NULL CHECK (btrim(name) <> '' AND char_length(name) <= 100),
    color  text NOT NULL CHECK (color ~ '^#[0-9a-f]{6}$'),
    global boolean NOT NULL DEFAULT false,
    scope  uuid REFERENCES scopes (id),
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
    deleted_at timestamptz,
    CHECK (NOT global OR scope IS NULL)
);
-- Global tags form one group, each scope's tags (Global's: NULL) another.
CREATE UNIQUE INDEX message_tags_name_key
    ON message_tags (global, COALESCE(scope, '00000000-0000-0000-0000-000000000000'::uuid), lower(name))
    WHERE deleted_at IS NULL;

CREATE TRIGGER message_tags_meta BEFORE INSERT OR UPDATE ON message_tags
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER message_tags_audit AFTER INSERT OR UPDATE OR DELETE ON message_tags
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- A message of the sender's session scope (NULL = Global). The sender is
-- the session's function: its ID (a UUID or "all", hence text) and its name
-- when sent. Only the tags may change.
CREATE TABLE messages (
    id                   uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    scope                uuid REFERENCES scopes (id),
    sender_function_id   text NOT NULL CHECK (sender_function_id <> ''),
    sender_function_name text NOT NULL,
    priority             smallint NOT NULL CHECK (priority BETWEEN 1 AND 4),
    text                 text NOT NULL CHECK (btrim(text) <> '' AND char_length(text) <= 4000),
    tags                 uuid[] NOT NULL DEFAULT '{}' CHECK (array_position(tags, NULL) IS NULL),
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
CREATE INDEX messages_scope_idx
    ON messages (COALESCE(scope, '00000000-0000-0000-0000-000000000000'::uuid), id DESC) WHERE deleted_at IS NULL;
CREATE INDEX messages_sender_idx ON messages (sender_function_id, id DESC) WHERE deleted_at IS NULL;

CREATE TRIGGER messages_meta BEFORE INSERT OR UPDATE ON messages
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER messages_audit AFTER INSERT OR UPDATE OR DELETE ON messages
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- The receivers of a message: each To or CC function (a function is one or
-- the other) with its name when sent. Each To function acknowledges the
-- message once, for itself. The rows are inserted with the message and
-- never deleted; the message's meta covers them, and the audit log records
-- them under the message's ID. function has no foreign key, like the
-- sender: the use case checks it, and the name snapshot outlives the
-- function.
CREATE TABLE message_receivers (
    message         uuid NOT NULL REFERENCES messages (id),
    function        uuid NOT NULL,
    function_name   text NOT NULL,
    kind            text NOT NULL CHECK (kind IN ('to', 'cc')),
    acknowledged_at timestamptz,
    acknowledged_by text,
    PRIMARY KEY (message, function),
    CHECK ((acknowledged_at IS NULL) = (acknowledged_by IS NULL)),
    CHECK (kind = 'to' OR acknowledged_at IS NULL)
);
CREATE INDEX message_receivers_function_idx ON message_receivers (function, message);

CREATE TRIGGER message_receivers_audit AFTER INSERT OR UPDATE OR DELETE ON message_receivers
    FOR EACH ROW EXECUTE FUNCTION audit_row_change('message');

-- message_immutable lets only the tags (and the update metadata) of a
-- message change, and no message be deleted. A second line of defense
-- behind the use case.
-- +goose StatementBegin
CREATE FUNCTION message_immutable() RETURNS trigger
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

CREATE TRIGGER messages_immutable BEFORE UPDATE ON messages
    FOR EACH ROW EXECUTE FUNCTION message_immutable();

-- message_receiver_guard allows only acknowledging a To receiver, once, and
-- no receiver to be deleted.
-- +goose StatementBegin
CREATE FUNCTION message_receiver_guard() RETURNS trigger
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

CREATE TRIGGER message_receivers_guard BEFORE UPDATE OR DELETE ON message_receivers
    FOR EACH ROW EXECUTE FUNCTION message_receiver_guard();

-- The default settings, recorded as changed by "migration".
SELECT set_config('app.actor', 'migration', true);
INSERT INTO message_settings DEFAULT VALUES;

-- +goose Down
DROP TABLE message_receivers;
DROP TABLE messages;
DROP TABLE message_tags;
DROP TABLE message_settings;
DROP FUNCTION message_receiver_guard();
DROP FUNCTION message_immutable();
ALTER TABLE user_functions
    DROP CONSTRAINT user_functions_always_cc_check, DROP COLUMN always_cc, DROP COLUMN can_receive_messages;
ALTER TABLE scopes DROP COLUMN chat_enabled;
