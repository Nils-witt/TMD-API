-- +goose Up
-- The SPA loads the overlays from the tile server itself now, which decides
-- who sees which map; the API's grants and the permission to change them
-- are gone.
DROP TABLE overlay_access;

UPDATE group_permissions SET deleted_at = now()
WHERE deleted_at IS NULL AND permission = 'overlays.manage';
UPDATE user_permissions SET deleted_at = now()
WHERE deleted_at IS NULL AND permission = 'overlays.manage';
UPDATE user_function_permissions SET deleted_at = now()
WHERE deleted_at IS NULL AND permission = 'overlays.manage';

-- +goose Down
-- The grants are not restored: without them overlays are seen by admins only.
CREATE TABLE overlay_access (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    overlay_id uuid NOT NULL,
    everyone   boolean NOT NULL DEFAULT false,
    users      uuid[] NOT NULL DEFAULT '{}' CHECK (array_position(users, NULL) IS NULL),
    groups     text[] NOT NULL DEFAULT '{}' CHECK (array_position(groups, NULL) IS NULL),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    -- Added to every entity table by 00027.
    created_function_id text NOT NULL DEFAULT '',
    created_function    text NOT NULL DEFAULT '',
    created_scope_id    text NOT NULL DEFAULT '',
    created_scope       text NOT NULL DEFAULT '',
    updated_function_id text NOT NULL DEFAULT '',
    updated_function    text NOT NULL DEFAULT '',
    updated_scope_id    text NOT NULL DEFAULT '',
    updated_scope       text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX overlay_access_overlay_key ON overlay_access (overlay_id) WHERE deleted_at IS NULL;

CREATE TRIGGER overlay_access_meta BEFORE INSERT OR UPDATE ON overlay_access
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER overlay_access_audit AFTER INSERT OR UPDATE OR DELETE ON overlay_access
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
