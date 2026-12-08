-- +goose Up
-- The static tokens move to tmd-kit (unification plan §4.1, D40): the API's
-- own MCP tokens stop working and are dropped, not carried over, and users
-- issue new ones. tmd-kit's migrations (tokens.Migrate, run right after
-- these) then create api_tokens, mcp_tokens and mcp_token_scopes, so the
-- old tables must be gone first.
DROP TABLE mcp_token_secrets;
DROP TABLE mcp_tokens;

-- Nobody manages other users' tokens any more (D43): the grants of the
-- permission doing so are dropped, recorded as changed by "migration".
SELECT set_config('app.actor', 'migration', true);
UPDATE group_permissions SET deleted_at = now()
WHERE deleted_at IS NULL AND permission = 'mcp-tokens.manage';
UPDATE user_permissions SET deleted_at = now()
WHERE deleted_at IS NULL AND permission = 'mcp-tokens.manage';

-- +goose Down
-- Back to the API's own token tables as migration 00047 left them, empty:
-- the tokens issued since are gone, the old ones were dropped for good, and
-- the dropped grants stay dropped. tmd-kit's tables go with their version
-- table, so that tokens.Migrate creates them afresh after the next Up.
DROP TABLE mcp_token_scopes;
DROP TABLE mcp_tokens;
DROP TABLE api_tokens;
DROP TABLE tmd_kit_tokens_goose_db_version;

CREATE TABLE mcp_tokens (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    user_id    uuid NOT NULL REFERENCES users (id),
    name       text NOT NULL CHECK (btrim(name) <> ''),
    scopes     text[] NOT NULL DEFAULT '{}' CHECK (array_position(scopes, NULL) IS NULL),
    expires_at timestamptz,
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    function   uuid REFERENCES user_functions (id),
    scope      uuid REFERENCES scopes (id),
    created_function_id text NOT NULL DEFAULT '',
    created_function    text NOT NULL DEFAULT '',
    created_scope_id    text NOT NULL DEFAULT '',
    created_scope       text NOT NULL DEFAULT '',
    updated_function_id text NOT NULL DEFAULT '',
    updated_function    text NOT NULL DEFAULT '',
    updated_scope_id    text NOT NULL DEFAULT '',
    updated_scope       text NOT NULL DEFAULT '',
    CHECK (function IS NOT NULL OR scope IS NULL)
);
CREATE INDEX mcp_tokens_user_idx ON mcp_tokens (user_id) WHERE deleted_at IS NULL;

CREATE TRIGGER mcp_tokens_meta BEFORE INSERT OR UPDATE ON mcp_tokens
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER mcp_tokens_audit AFTER INSERT OR UPDATE OR DELETE ON mcp_tokens
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

CREATE TABLE mcp_token_secrets (
    token_id     uuid PRIMARY KEY REFERENCES mcp_tokens (id),
    token_hash   bytea NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    last_used_at timestamptz
);
