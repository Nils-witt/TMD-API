-- +goose Up
-- Tactical sketches: one per mission scope (scope NULL for Global), made of
-- shapes and DV 102 signs drawn on the map and of groups holding them.
-- Writes to a scope's sketch are serialised by an advisory lock (see
-- SketchRepository), as each one also records the drawing history and the
-- timeline.

-- Every table has the entity meta columns in the shape migration 00052 gave
-- them.
CREATE TABLE sketch_groups (
    id        uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    scope     uuid REFERENCES scopes (id),
    parent_id uuid REFERENCES sketch_groups (id),
    name      text NOT NULL CHECK (btrim(name) <> '' AND char_length(name) <= 80),
    created_by    text NOT NULL,
    updated_by    text NOT NULL,
    created_by_id uuid REFERENCES users (id),
    updated_by_id uuid REFERENCES users (id),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    created_function_id uuid REFERENCES user_functions (id),
    created_function    text NOT NULL DEFAULT '',
    created_scope_id    uuid REFERENCES scopes (id),
    created_scope       text NOT NULL DEFAULT '',
    updated_function_id uuid REFERENCES user_functions (id),
    updated_function    text NOT NULL DEFAULT '',
    updated_scope_id    uuid REFERENCES scopes (id),
    updated_scope       text NOT NULL DEFAULT '',
    deleted_at    timestamptz
);
CREATE INDEX sketch_groups_scope_idx ON sketch_groups (scope) WHERE deleted_at IS NULL;

-- The client chooses a shape's id (its GeoJSON id from the moment it is
-- drawn), so the default only serves rows written otherwise.
CREATE TABLE sketch_shapes (
    id       uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    scope    uuid REFERENCES scopes (id),
    group_id uuid REFERENCES sketch_groups (id),
    name     text NOT NULL CHECK (btrim(name) <> '' AND char_length(name) <= 200),
    kind     text NOT NULL CHECK (kind IN ('point', 'line', 'polygon', 'rectangle', 'circle', 'freehand', 'sign')),
    geometry jsonb NOT NULL CHECK (jsonb_typeof(geometry) = 'object'),
    color    text NOT NULL CHECK (color ~ '^#[0-9a-f]{6}$'),
    fill     boolean NOT NULL DEFAULT false,
    -- A circle's radius in metres.
    radius   double precision CHECK (radius >= 0),
    -- A sign's parts (the taktische-zeichen fields).
    sign     jsonb CHECK (jsonb_typeof(sign) = 'object'),
    created_by    text NOT NULL,
    updated_by    text NOT NULL,
    created_by_id uuid REFERENCES users (id),
    updated_by_id uuid REFERENCES users (id),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    created_function_id uuid REFERENCES user_functions (id),
    created_function    text NOT NULL DEFAULT '',
    created_scope_id    uuid REFERENCES scopes (id),
    created_scope       text NOT NULL DEFAULT '',
    updated_function_id uuid REFERENCES user_functions (id),
    updated_function    text NOT NULL DEFAULT '',
    updated_scope_id    uuid REFERENCES scopes (id),
    updated_scope       text NOT NULL DEFAULT '',
    deleted_at    timestamptz,
    CHECK ((kind = 'sign') = (sign IS NOT NULL)),
    CHECK ((kind = 'circle') = (radius IS NOT NULL))
);
CREATE INDEX sketch_shapes_scope_idx ON sketch_shapes (scope) WHERE deleted_at IS NULL;
CREATE INDEX sketch_shapes_group_idx ON sketch_shapes (group_id) WHERE deleted_at IS NULL;

CREATE TRIGGER sketch_groups_meta BEFORE INSERT OR UPDATE ON sketch_groups
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER sketch_groups_audit AFTER INSERT OR UPDATE OR DELETE ON sketch_groups
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER sketch_shapes_meta BEFORE INSERT OR UPDATE ON sketch_shapes
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER sketch_shapes_audit AFTER INSERT OR UPDATE OR DELETE ON sketch_shapes
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- The drawing history and the timeline are records of the writes above,
-- kept apart from the audit log (whose rows they would repeat, snapshots
-- included) and trimmed to the latest entries per scope. They change in the
-- same transactions as the shapes and groups, whose events announce them.
CREATE TABLE sketch_history (
    id            uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    scope         uuid REFERENCES scopes (id),
    action        text NOT NULL,
    description   text NOT NULL DEFAULT '' CHECK (char_length(description) <= 500),
    changes       jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(changes) = 'array'),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    created_by    text NOT NULL,
    created_by_id uuid REFERENCES users (id)
);
CREATE INDEX sketch_history_scope_idx ON sketch_history (scope, id DESC);

CREATE TABLE sketch_timeline (
    id            uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    scope         uuid REFERENCES scopes (id),
    description   text NOT NULL DEFAULT '' CHECK (char_length(description) <= 500),
    changes       jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(changes) = 'array'),
    -- A committed change group, into which later writes never merge.
    sealed        boolean NOT NULL DEFAULT false,
    shape_count   integer NOT NULL CHECK (shape_count >= 0),
    group_count   integer NOT NULL CHECK (group_count >= 0),
    snapshot      jsonb NOT NULL CHECK (jsonb_typeof(snapshot) = 'object'),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    created_by    text NOT NULL,
    created_by_id uuid REFERENCES users (id)
);
CREATE INDEX sketch_timeline_scope_idx ON sketch_timeline (scope, id DESC);

CREATE TRIGGER sketch_history_actor_ids BEFORE INSERT OR UPDATE ON sketch_history
    FOR EACH ROW EXECUTE FUNCTION actor_user_ids('created_by');
CREATE TRIGGER sketch_timeline_actor_ids BEFORE INSERT OR UPDATE ON sketch_timeline
    FOR EACH ROW EXECUTE FUNCTION actor_user_ids('created_by');

-- +goose Down
DROP TABLE sketch_timeline;
DROP TABLE sketch_history;
DROP TABLE sketch_shapes;
DROP TABLE sketch_groups;
