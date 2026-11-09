-- +goose Up
-- Layouts shared with groups: scope 'group' is seen by the members of the
-- named groups (group names as in Principal.Groups) and written by the admin
-- group, like a global layout. Other scopes name no groups.
ALTER TABLE dashboard_layouts ADD COLUMN groups text[] NOT NULL DEFAULT '{}';
ALTER TABLE dashboard_layouts DROP CONSTRAINT dashboard_layouts_scope_check;
ALTER TABLE dashboard_layouts ADD CONSTRAINT dashboard_layouts_scope_check
    CHECK (scope IN ('global', 'group', 'user'));
ALTER TABLE dashboard_layouts ADD CONSTRAINT dashboard_layouts_groups_check
    CHECK ((scope = 'group') = (cardinality(groups) > 0));
CREATE INDEX dashboard_layouts_groups_idx ON dashboard_layouts USING gin (groups) WHERE deleted_at IS NULL;

-- +goose Down
UPDATE dashboard_layouts SET scope = 'global', groups = '{}' WHERE scope = 'group';
DROP INDEX dashboard_layouts_groups_idx;
ALTER TABLE dashboard_layouts DROP CONSTRAINT dashboard_layouts_groups_check;
ALTER TABLE dashboard_layouts DROP CONSTRAINT dashboard_layouts_scope_check;
ALTER TABLE dashboard_layouts ADD CONSTRAINT dashboard_layouts_scope_check
    CHECK (scope IN ('global', 'user'));
ALTER TABLE dashboard_layouts DROP COLUMN groups;
