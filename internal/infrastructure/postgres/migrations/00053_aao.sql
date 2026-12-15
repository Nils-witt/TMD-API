-- +goose Up
-- AAO (Alarm- und Ausrückeordnung): which unit types a mission type needs,
-- and which types may stand in for which. A unit's type is the unit type
-- whose function code equals the function code of the unit's tactical name,
-- so a code belongs to at most one live type. The whole installation shares
-- one AAO; scopes only filter which units are proposed.

-- Every table has the entity meta columns in the shape migration 00052 gave
-- them.
CREATE TABLE unit_types (
    id            uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name          text NOT NULL CHECK (btrim(name) <> '' AND char_length(name) <= 200),
    description   text NOT NULL DEFAULT '' CHECK (char_length(description) <= 2000),
    -- Stored as entered: matching is exact, so " 83" is not "83".
    function_code text NOT NULL CHECK (function_code <> '' AND char_length(function_code) <= 200),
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
CREATE UNIQUE INDEX unit_types_name_key ON unit_types (lower(name)) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX unit_types_function_code_key ON unit_types (function_code) WHERE deleted_at IS NULL;

-- At most one rule per mission type; no rule means no proposal.
CREATE TABLE aao_rules (
    id             uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    mission_type   uuid NOT NULL REFERENCES mission_types (id),
    max_distance_m integer CHECK (max_distance_m > 0),
    description    text NOT NULL DEFAULT '' CHECK (char_length(description) <= 2000),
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
CREATE UNIQUE INDEX aao_rules_mission_type_key ON aao_rules (mission_type) WHERE deleted_at IS NULL;

-- "count units of unit_type"; position is the display and fill order.
CREATE TABLE aao_rule_items (
    id        uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    rule      uuid NOT NULL REFERENCES aao_rules (id),
    unit_type uuid NOT NULL REFERENCES unit_types (id),
    count     integer NOT NULL CHECK (count BETWEEN 1 AND 999),
    position  integer NOT NULL CHECK (position >= 0),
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
CREATE UNIQUE INDEX aao_rule_items_type_key ON aao_rule_items (rule, unit_type) WHERE deleted_at IS NULL;
CREATE INDEX aao_rule_items_unit_type_idx ON aao_rule_items (unit_type) WHERE deleted_at IS NULL;

-- "unit_type may be replaced by substitute", one unit for one; a NULL rule
-- is a global substitution, used after the rule's own. Lower priorities
-- first.
CREATE TABLE aao_substitutions (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    rule       uuid REFERENCES aao_rules (id),
    unit_type  uuid NOT NULL REFERENCES unit_types (id),
    substitute uuid NOT NULL REFERENCES unit_types (id) CHECK (substitute <> unit_type),
    priority   integer NOT NULL DEFAULT 0 CHECK (priority BETWEEN 0 AND 9999),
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
CREATE UNIQUE INDEX aao_substitutions_key ON aao_substitutions (rule, unit_type, substitute) NULLS NOT DISTINCT
    WHERE deleted_at IS NULL;
CREATE INDEX aao_substitutions_substitute_idx ON aao_substitutions (substitute) WHERE deleted_at IS NULL;

-- The AAO's settings: one row at most, inserted on the first change. Status
-- 5 is a request and 0 and 9 are no statuses, so they cannot be chosen.
CREATE TABLE aao_settings (
    id                  uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    proposable_statuses smallint[] NOT NULL DEFAULT '{1,2}'
        CHECK (proposable_statuses <@ '{1,2,3,4,6,7,8}'::smallint[] AND array_position(proposable_statuses, NULL) IS NULL),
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
CREATE UNIQUE INDEX aao_settings_singleton_key ON aao_settings ((true)) WHERE deleted_at IS NULL;

CREATE TRIGGER unit_types_meta BEFORE INSERT OR UPDATE ON unit_types
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER unit_types_audit AFTER INSERT OR UPDATE OR DELETE ON unit_types
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER aao_rules_meta BEFORE INSERT OR UPDATE ON aao_rules
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER aao_rules_audit AFTER INSERT OR UPDATE OR DELETE ON aao_rules
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER aao_rule_items_meta BEFORE INSERT OR UPDATE ON aao_rule_items
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER aao_rule_items_audit AFTER INSERT OR UPDATE OR DELETE ON aao_rule_items
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER aao_substitutions_meta BEFORE INSERT OR UPDATE ON aao_substitutions
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER aao_substitutions_audit AFTER INSERT OR UPDATE OR DELETE ON aao_substitutions
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
CREATE TRIGGER aao_settings_meta BEFORE INSERT OR UPDATE ON aao_settings
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER aao_settings_audit AFTER INSERT OR UPDATE OR DELETE ON aao_settings
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- Assignments through POST /missions/{id}/aao-assign: aao_substitutes is the
-- required unit type the unit stood in for, so the proposal counts it for
-- that type; NULL when the unit filled its own type.
ALTER TABLE mission_units
    ADD COLUMN aao_assigned    boolean NOT NULL DEFAULT false,
    ADD COLUMN aao_substitutes uuid REFERENCES unit_types (id);

-- +goose Down
ALTER TABLE mission_units DROP COLUMN aao_substitutes, DROP COLUMN aao_assigned;
DROP TABLE aao_settings;
DROP TABLE aao_substitutions;
DROP TABLE aao_rule_items;
DROP TABLE aao_rules;
DROP TABLE unit_types;
