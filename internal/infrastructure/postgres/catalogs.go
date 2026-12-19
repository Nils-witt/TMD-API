package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// CatalogRepository implements usecase.CatalogRepository. Each catalog kind
// is a table of the same name.
type CatalogRepository struct {
	pool *pgxpool.Pool
}

var (
	_ usecase.CatalogRepository = (*CatalogRepository)(nil)
	_ usecase.ScopeTypeReader   = (*CatalogRepository)(nil)
	_ usecase.ScopeTreeReader   = (*CatalogRepository)(nil)
)

// NewCatalogRepository creates a CatalogRepository.
func NewCatalogRepository(pool *pgxpool.Pool) *CatalogRepository {
	return &CatalogRepository{pool: pool}
}

// catalogTable returns the table of kind; only known kinds reach SQL.
func catalogTable(kind domain.CatalogKind) (string, error) {
	switch kind {
	case domain.CatalogMissionTypeGroups, domain.CatalogLogbookTypes, domain.CatalogFileTypes, domain.CatalogScopes,
		domain.CatalogTransmissionWays:
		return string(kind), nil
	default:
		return "", fmt.Errorf("unknown catalog %q", kind)
	}
}

func selectCatalog(table string) string {
	// Only scopes have the chat flag, a type and a parent.
	extra := "false, '', ''"
	if table == string(domain.CatalogScopes) {
		extra = "c.chat_enabled, c.type, coalesce(c.parent::text, '')"
	}

	return `SELECT c.id::text, c.name, ` + extra + `, ` + metaColumns("c") + ` FROM ` + table + ` c WHERE c.deleted_at IS NULL`
}

func scanCatalogEntry(row pgx.Row) (domain.CatalogEntry, error) {
	var e domain.CatalogEntry
	if err := row.Scan(append([]any{&e.ID, &e.Name, &e.ChatEnabled, &e.Type, &e.ParentID}, metaDest(&e.Meta)...)...); err != nil {
		return domain.CatalogEntry{}, fmt.Errorf("scanning catalog entry: %w", err)
	}

	return e, nil
}

// List returns a page of active entries, newest first.
func (r *CatalogRepository) List(ctx context.Context, kind domain.CatalogKind, p domain.Page) ([]domain.CatalogEntry, error) {
	table, err := catalogTable(kind)
	if err != nil {
		return nil, err
	}

	rows, err := r.pool.Query(ctx, selectCatalog(table)+`
  AND ($1::uuid IS NULL OR c.id < $1)
ORDER BY c.id DESC LIMIT $2`, nullIfEmpty(p.Before), p.Limit)

	return collect(rows, err, scanCatalogEntry, table)
}

// Get returns the active entry with the UUID id.
func (r *CatalogRepository) Get(ctx context.Context, kind domain.CatalogKind, id string) (domain.CatalogEntry, error) {
	table, err := catalogTable(kind)
	if err != nil {
		return domain.CatalogEntry{}, err
	}

	return scanOne(r.pool.QueryRow(ctx, selectCatalog(table)+` AND c.id = $1::uuid`, id), scanCatalogEntry, table, id)
}

// ScopeType returns the type of the scope id, deleted or not.
func (r *CatalogRepository) ScopeType(ctx context.Context, id string) (domain.ScopeType, error) {
	return scanOne(r.pool.QueryRow(ctx, `SELECT type FROM scopes WHERE id = $1::uuid`, id),
		func(row pgx.Row) (domain.ScopeType, error) {
			var t domain.ScopeType
			if err := row.Scan(&t); err != nil {
				return "", fmt.Errorf("scanning scope type: %w", err)
			}

			return t, nil
		}, "scope", id)
}

// Create inserts e and returns the stored entry.
func (r *CatalogRepository) Create(ctx context.Context, kind domain.CatalogKind, e domain.CatalogEntry) (domain.CatalogEntry, error) {
	table, err := catalogTable(kind)
	if err != nil {
		return domain.CatalogEntry{}, err
	}

	var out domain.CatalogEntry

	err = writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		var (
			id  string
			err error
		)

		if kind == domain.CatalogScopes {
			if e.ParentID != "" {
				if e.Type, err = checkScopeParent(ctx, tx, "", e.ParentID, e.Type); err != nil {
					return err
				}
			}

			err = tx.QueryRow(ctx, `INSERT INTO scopes (name, chat_enabled, type, parent) VALUES ($1, $2, $3, $4::uuid) RETURNING id::text`,
				e.Name, e.ChatEnabled, e.Type, nullIfEmpty(e.ParentID)).Scan(&id)
		} else {
			err = tx.QueryRow(ctx, `INSERT INTO `+table+` (name) VALUES ($1) RETURNING id::text`, e.Name).Scan(&id)
		}

		if err != nil {
			return mapWriteErr(err)
		}

		out, err = scanOne(tx.QueryRow(ctx, selectCatalog(table)+` AND c.id = $1::uuid`, id), scanCatalogEntry, table, id)

		return err
	})

	return out, err
}

// Update changes the active entry with the UUID id as fn decides.
func (r *CatalogRepository) Update(ctx context.Context, kind domain.CatalogKind, id string, fn func(*domain.CatalogEntry) error) (domain.CatalogEntry, error) {
	table, err := catalogTable(kind)
	if err != nil {
		return domain.CatalogEntry{}, err
	}

	var out domain.CatalogEntry

	err = writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		e, err := scanOne(tx.QueryRow(ctx, selectCatalog(table)+` AND c.id = $1::uuid FOR UPDATE`, id), scanCatalogEntry, table, id)
		if err != nil {
			return err
		}

		oldParent := e.ParentID
		if err := fn(&e); err != nil {
			return err
		}

		if kind == domain.CatalogScopes {
			if e.ParentID != oldParent && e.ParentID != "" {
				if _, err := checkScopeParent(ctx, tx, id, e.ParentID, e.Type); err != nil {
					return err
				}
			}

			_, err = tx.Exec(ctx, `UPDATE scopes SET name = $2, chat_enabled = $3, type = $4, parent = $5::uuid WHERE id = $1::uuid`,
				id, e.Name, e.ChatEnabled, e.Type, nullIfEmpty(e.ParentID))
		} else {
			_, err = tx.Exec(ctx, `UPDATE `+table+` SET name = $2 WHERE id = $1::uuid`, id, e.Name)
		}

		if err != nil {
			return mapWriteErr(err)
		}

		out, err = scanOne(tx.QueryRow(ctx, selectCatalog(table)+` AND c.id = $1::uuid`, id), scanCatalogEntry, table, id)

		return err
	})

	return out, err
}

// Delete soft-deletes the active entry with the UUID id.
func (r *CatalogRepository) Delete(ctx context.Context, kind domain.CatalogKind, id string) error {
	table, err := catalogTable(kind)
	if err != nil {
		return err
	}

	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if kind == domain.CatalogScopes {
			if err := requireNoSubScopes(ctx, tx, id); err != nil {
				return err
			}
		}

		return softDelete(ctx, tx, table, id)
	})
}

// SubScopes returns the IDs of the scopes below the scope id at any depth,
// deleted ones included.
func (r *CatalogRepository) SubScopes(ctx context.Context, id string) ([]string, error) {
	rows, err := r.pool.Query(ctx, `SELECT s FROM scope_subtree($1) s WHERE s <> $1`, id)
	if err != nil {
		return nil, fmt.Errorf("listing the sub scopes of %q: %w", id, err)
	}

	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("listing the sub scopes of %q: %w", id, err)
	}

	return ids, nil
}

// checkScopeParent checks that the scope id (empty for a new one) of type
// typ may sit below parent, and returns its type: the parent's for an empty
// typ. parent must be active, of the same type and not below id, and the
// tree must stay within domain.MaxScopeDepth levels with all of id's active
// sub scopes. It locks the table against concurrent writes first, so two
// moves cannot together form a cycle or exceed the depth.
func checkScopeParent(ctx context.Context, tx pgx.Tx, id, parent string, typ domain.ScopeType) (domain.ScopeType, error) {
	if _, err := tx.Exec(ctx, `LOCK TABLE scopes IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return "", fmt.Errorf("locking scopes: %w", err)
	}

	if err := requireActive(ctx, tx, "scopes", "parent_id", parent); err != nil {
		return "", err
	}

	// The walks stop past the limit, so a corrupt cycle cannot run forever.
	var (
		parentType  domain.ScopeType
		parentDepth int
		height      int
		cycle       bool
	)
	if err := tx.QueryRow(ctx, `
WITH RECURSIVE up(id, parent, depth) AS (
    SELECT id, parent, 1 FROM scopes WHERE id = $1::uuid
    UNION ALL
    SELECT s.id, s.parent, up.depth + 1 FROM scopes s JOIN up ON s.id = up.parent WHERE up.depth <= $3
), down(id, height) AS (
    SELECT id, 1 FROM scopes WHERE id::text = $2
    UNION ALL
    SELECT s.id, down.height + 1 FROM scopes s JOIN down ON s.parent = down.id
    WHERE s.deleted_at IS NULL AND down.height <= $3
)
SELECT (SELECT type FROM scopes WHERE id = $1::uuid),
       (SELECT max(depth) FROM up),
       coalesce((SELECT max(height) FROM down), 1),
       EXISTS (SELECT 1 FROM up WHERE id::text = $2)`,
		parent, id, domain.MaxScopeDepth).Scan(&parentType, &parentDepth, &height, &cycle); err != nil {
		return "", fmt.Errorf("checking the parents of scope %q: %w", parent, err)
	}

	parentType = domain.CatalogEntry{Type: parentType}.ScopeType()

	switch {
	case cycle:
		return "", fmt.Errorf("%w: parent_id is the scope itself or below it", domain.ErrInvalid)
	case typ != "" && typ != parentType:
		return "", fmt.Errorf("%w: a %s scope cannot sit below a %s scope", domain.ErrInvalid, typ, parentType)
	case parentDepth+height > domain.MaxScopeDepth:
		return "", fmt.Errorf("%w: scopes nest at most %d levels deep", domain.ErrInvalid, domain.MaxScopeDepth)
	}

	return parentType, nil
}

// requireNoSubScopes fails with domain.ErrConflict while the scope id has
// active sub scopes. It locks the scope first: adding or moving a sub scope
// below it checks the parent FOR SHARE, which that lock blocks.
func requireNoSubScopes(ctx context.Context, tx pgx.Tx, id string) error {
	var children bool
	if err := tx.QueryRow(ctx, `
WITH locked AS (SELECT id FROM scopes WHERE id = $1::uuid FOR UPDATE)
SELECT EXISTS (SELECT 1 FROM scopes s JOIN locked ON s.parent = locked.id WHERE s.deleted_at IS NULL)`,
		id).Scan(&children); err != nil {
		return fmt.Errorf("checking the sub scopes of %q: %w", id, err)
	}

	if children {
		return fmt.Errorf("%w: the scope has sub scopes", domain.ErrConflict)
	}

	return nil
}

// MissionTypeRepository implements usecase.MissionTypeRepository.
type MissionTypeRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.MissionTypeRepository = (*MissionTypeRepository)(nil)

// NewMissionTypeRepository creates a MissionTypeRepository.
func NewMissionTypeRepository(pool *pgxpool.Pool) *MissionTypeRepository {
	return &MissionTypeRepository{pool: pool}
}

const selectMissionTypes = `SELECT t.id::text, t.name, t.group_id::text, t.description, t.transport_request, t.created_at, t.created_by, t.updated_at, t.updated_by` +
	` FROM mission_types t WHERE t.deleted_at IS NULL`

func scanMissionType(row pgx.Row) (domain.MissionType, error) {
	var t domain.MissionType
	if err := row.Scan(append([]any{&t.ID, &t.Name, &t.GroupID, &t.Description, &t.TransportRequest}, metaDest(&t.Meta)...)...); err != nil {
		return domain.MissionType{}, fmt.Errorf("scanning mission type: %w", err)
	}

	return t, nil
}

// List returns a page of active mission types, newest first.
func (r *MissionTypeRepository) List(ctx context.Context, p domain.Page) ([]domain.MissionType, error) {
	rows, err := r.pool.Query(ctx, selectMissionTypes+`
  AND ($1::uuid IS NULL OR t.id < $1)
ORDER BY t.id DESC LIMIT $2`, nullIfEmpty(p.Before), p.Limit)

	return collect(rows, err, scanMissionType, "mission types")
}

// Get returns the active mission type with the UUID id.
func (r *MissionTypeRepository) Get(ctx context.Context, id string) (domain.MissionType, error) {
	return scanOne(r.pool.QueryRow(ctx, selectMissionTypes+` AND t.id = $1::uuid`, id), scanMissionType, "mission type", id)
}

// Create inserts t into its (active) group.
func (r *MissionTypeRepository) Create(ctx context.Context, t domain.MissionType) (domain.MissionType, error) {
	var out domain.MissionType

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := requireActive(ctx, tx, "mission_type_groups", "group_id", t.GroupID); err != nil {
			return err
		}

		var id string
		if err := tx.QueryRow(ctx, `
INSERT INTO mission_types (name, group_id, description, transport_request) VALUES ($1, $2::uuid, $3, $4) RETURNING id::text`,
			t.Name, t.GroupID, t.Description, t.TransportRequest).Scan(&id); err != nil {
			return mapWriteErr(err)
		}

		var err error

		out, err = scanOne(tx.QueryRow(ctx, selectMissionTypes+` AND t.id = $1::uuid`, id), scanMissionType, "mission type", id)

		return err
	})

	return out, err
}

// Update changes the active mission type with the UUID id as fn decides. A
// new group must be active.
func (r *MissionTypeRepository) Update(ctx context.Context, id string, fn func(*domain.MissionType) error) (domain.MissionType, error) {
	var out domain.MissionType

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		t, err := scanOne(tx.QueryRow(ctx, selectMissionTypes+` AND t.id = $1::uuid FOR UPDATE`, id), scanMissionType, "mission type", id)
		if err != nil {
			return err
		}

		oldGroup := t.GroupID
		if err := fn(&t); err != nil {
			return err
		}

		if t.GroupID != oldGroup {
			if err := requireActive(ctx, tx, "mission_type_groups", "group_id", t.GroupID); err != nil {
				return err
			}
		}

		if _, err := tx.Exec(ctx, `
UPDATE mission_types SET name = $2, group_id = $3::uuid, description = $4, transport_request = $5 WHERE id = $1::uuid`,
			id, t.Name, t.GroupID, t.Description, t.TransportRequest); err != nil {
			return mapWriteErr(err)
		}

		out, err = scanOne(tx.QueryRow(ctx, selectMissionTypes+` AND t.id = $1::uuid`, id), scanMissionType, "mission type", id)

		return err
	})

	return out, err
}

// Delete soft-deletes the active mission type with the UUID id, and its AAO
// rule with the rule's items and own substitutions.
func (r *MissionTypeRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := softDelete(ctx, tx, "mission_types", id); err != nil {
			return err
		}

		return deleteRuleOfMissionType(ctx, tx, id)
	})
}
