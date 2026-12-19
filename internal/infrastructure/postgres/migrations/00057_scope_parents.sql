-- +goose Up
-- Sub scopes: a mission scope may sit below another one (NULL = top level).
-- The repository keeps the tree at most domain.MaxScopeDepth levels deep,
-- free of cycles and of one type throughout, with the table locked while it
-- checks, so concurrent moves cannot break those rules together.
ALTER TABLE scopes ADD COLUMN parent uuid REFERENCES scopes (id) CHECK (parent <> id);
CREATE INDEX scopes_parent_idx ON scopes (parent) WHERE parent IS NOT NULL;

-- scope_subtree returns the scope root (a UUID as text) and every scope below
-- it, deleted ones included, so data in a deleted sub scope stays visible
-- from above. A root that is not a scope's id ('global' among them) yields
-- nothing. UNION, not UNION ALL, ends the walk even on a cycle.
-- +goose StatementBegin
CREATE FUNCTION scope_subtree(root text) RETURNS SETOF text
    LANGUAGE sql STABLE AS $$
    WITH RECURSIVE tree(id) AS (
        SELECT s.id FROM scopes s WHERE s.id::text = root
        UNION
        SELECT s.id FROM scopes s JOIN tree ON s.parent = tree.id
    )
    SELECT id::text FROM tree
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION scope_subtree(text);
ALTER TABLE scopes DROP COLUMN parent;
