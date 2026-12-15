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
	// Only scopes have the chat flag and a type.
	extra := "false, ''"
	if table == string(domain.CatalogScopes) {
		extra = "c.chat_enabled, c.type"
	}

	return `SELECT c.id::text, c.name, ` + extra + `, ` + metaColumns("c") + ` FROM ` + table + ` c WHERE c.deleted_at IS NULL`
}

func scanCatalogEntry(row pgx.Row) (domain.CatalogEntry, error) {
	var e domain.CatalogEntry
	if err := row.Scan(append([]any{&e.ID, &e.Name, &e.ChatEnabled, &e.Type}, metaDest(&e.Meta)...)...); err != nil {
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
			err = tx.QueryRow(ctx, `INSERT INTO scopes (name, chat_enabled, type) VALUES ($1, $2, $3) RETURNING id::text`,
				e.Name, e.ChatEnabled, e.Type).Scan(&id)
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

		if err := fn(&e); err != nil {
			return err
		}

		if kind == domain.CatalogScopes {
			_, err = tx.Exec(ctx, `UPDATE scopes SET name = $2, chat_enabled = $3, type = $4 WHERE id = $1::uuid`,
				id, e.Name, e.ChatEnabled, e.Type)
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

	return writeTx(ctx, r.pool, func(tx pgx.Tx) error { return softDelete(ctx, tx, table, id) })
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
