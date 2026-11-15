-- +goose Up
-- Static tokens users create for MCP clients (POST /api/v1/mcp only). A token
-- acts as its owner, limited to the permissions listed in scopes. Tokens are
-- immutable: revoking one sets deleted_at. NULL expires_at never expires.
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
    deleted_at timestamptz
);
CREATE INDEX mcp_tokens_user_idx ON mcp_tokens (user_id) WHERE deleted_at IS NULL;

CREATE TRIGGER mcp_tokens_meta BEFORE INSERT OR UPDATE ON mcp_tokens
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER mcp_tokens_audit AFTER INSERT OR UPDATE OR DELETE ON mcp_tokens
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- The SHA-256 of each token's secret and when it was last used, apart from
-- mcp_tokens and without an audit trigger: audit_row_change records every
-- column, and usage updates would flood the audit log.
CREATE TABLE mcp_token_secrets (
    token_id     uuid PRIMARY KEY REFERENCES mcp_tokens (id),
    token_hash   bytea NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    last_used_at timestamptz
);

-- +goose Down
DROP TABLE mcp_token_secrets;
DROP TABLE mcp_tokens;
