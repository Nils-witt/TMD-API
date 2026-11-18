-- +goose Up
-- Medical categories: an admin defined list of what a patient is cared for,
-- e.g. "Trauma" with "Fracture" below it. A category may have a parent
-- (NULL = top level); names are unique among the siblings.
CREATE TABLE medical_categories (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name       text NOT NULL CHECK (btrim(name) <> '' AND char_length(name) <= 200),
    parent     uuid REFERENCES medical_categories (id) CHECK (parent <> id),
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
-- COALESCE makes the top level (NULL) one group of siblings too.
CREATE UNIQUE INDEX medical_categories_name_key
    ON medical_categories (COALESCE(parent, '00000000-0000-0000-0000-000000000000'::uuid), lower(name))
    WHERE deleted_at IS NULL;

CREATE TRIGGER medical_categories_meta BEFORE INSERT OR UPDATE ON medical_categories
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER medical_categories_audit AFTER INSERT OR UPDATE OR DELETE ON medical_categories
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- A deleted category stays on the patients that have it.
ALTER TABLE patients ADD COLUMN medical_category uuid REFERENCES medical_categories (id);

-- +goose Down
ALTER TABLE patients DROP COLUMN medical_category;
DROP TABLE medical_categories;
