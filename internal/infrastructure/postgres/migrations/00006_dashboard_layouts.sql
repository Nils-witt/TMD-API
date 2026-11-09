-- +goose Up
-- The SPA's dashboard layouts. Global ones are seen by everyone and written by
-- the admin group; user ones only exist for their owner (a normalised
-- username). The monitors and channels are the SPA's JSON, checked by the
-- application; the database only requires their outer shape.
CREATE TABLE dashboard_layouts (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name       text NOT NULL CHECK (btrim(name) <> ''),
    scope      text NOT NULL CHECK (scope IN ('global', 'user')),
    owner      text CHECK (owner = lower(owner)),
    monitors   jsonb NOT NULL CHECK (jsonb_typeof(monitors) = 'array' AND jsonb_array_length(monitors) > 0),
    channels   jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(channels) = 'array'),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    CHECK ((scope = 'user') = (owner IS NOT NULL))
);
CREATE INDEX dashboard_layouts_owner_idx ON dashboard_layouts (owner, id) WHERE deleted_at IS NULL;

CREATE TRIGGER dashboard_layouts_meta BEFORE INSERT OR UPDATE ON dashboard_layouts
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER dashboard_layouts_audit AFTER INSERT OR UPDATE OR DELETE ON dashboard_layouts
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- Per-user settings of the SPA, keyed by the normalised username rather than
-- users.id: callers authenticated by a client certificate need not have a
-- synced users row. A row is created on the first change.
CREATE TABLE user_preferences (
    id                uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    username          text NOT NULL CHECK (username = lower(username) AND username <> ''),
    -- The layout shown by default in every browser; null for the built-in
    -- one. A deleted layout reads as null.
    default_layout_id uuid REFERENCES dashboard_layouts (id),
    created_by        text NOT NULL,
    updated_by        text NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    deleted_at        timestamptz
);
CREATE UNIQUE INDEX user_preferences_username_key ON user_preferences (username) WHERE deleted_at IS NULL;

CREATE TRIGGER user_preferences_meta BEFORE INSERT OR UPDATE ON user_preferences
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER user_preferences_audit AFTER INSERT OR UPDATE OR DELETE ON user_preferences
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- +goose Down
DROP TABLE user_preferences;
DROP TABLE dashboard_layouts;
