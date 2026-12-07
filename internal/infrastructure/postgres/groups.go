package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// GroupRepository implements usecase.GroupRepository. Groups are written by
// UserRepository.Upsert together with their memberships. Soft-deleted groups
// and users are invisible.
type GroupRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.GroupRepository = (*GroupRepository)(nil)

// NewGroupRepository creates a GroupRepository.
func NewGroupRepository(pool *pgxpool.Pool) *GroupRepository {
	return &GroupRepository{pool: pool}
}

const groupColumns = `g.id::text, g.dn, g.name, g.created_at, g.created_by, g.updated_at, g.updated_by`

// List returns all groups with at least one active member, ordered by name.
func (r *GroupRepository) List(ctx context.Context) ([]domain.Group, error) {
	rows, err := r.pool.Query(ctx, `
SELECT `+groupColumns+` FROM groups g
WHERE g.deleted_at IS NULL AND EXISTS (
    SELECT 1 FROM user_groups ug JOIN users u ON u.id = ug.user_id
    WHERE ug.group_id = g.id AND u.deleted_at IS NULL)
ORDER BY g.name, g.dn`)
	if err != nil {
		return nil, fmt.Errorf("listing groups: %w", err)
	}

	groups, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Group, error) {
		return scanGroup(row)
	})
	if err != nil {
		return nil, fmt.Errorf("scanning groups: %w", err)
	}

	return groups, nil
}

// Get returns the group with the UUID id.
func (r *GroupRepository) Get(ctx context.Context, id string) (domain.Group, error) {
	row := r.pool.QueryRow(ctx, `SELECT `+groupColumns+` FROM groups g WHERE g.id = $1::uuid AND g.deleted_at IS NULL`, id)

	g, err := scanGroup(row)
	if notFound(err) {
		return domain.Group{}, fmt.Errorf("%w: %q", domain.ErrGroupNotFound, id)
	}

	if err != nil {
		return domain.Group{}, fmt.Errorf("selecting group %q: %w", id, err)
	}

	return g, nil
}

// Members returns the active users in the group with the UUID id, ordered by
// username (users without a username last).
func (r *GroupRepository) Members(ctx context.Context, id string) ([]domain.User, error) {
	rows, err := r.pool.Query(ctx, `
SELECT u.id::text, u.directory_id, coalesce(u.username, ''), u.email, u.name, u.disabled,
       u.created_at, u.created_by, u.updated_at, u.updated_by
FROM user_groups ug JOIN users u ON u.id = ug.user_id
WHERE ug.group_id = $1::uuid AND u.deleted_at IS NULL
ORDER BY u.username NULLS LAST, u.id`, id)
	if err != nil {
		return nil, fmt.Errorf("listing members of group %q: %w", id, err)
	}

	users, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.User, error) {
		var u domain.User
		if err := row.Scan(&u.ID, &u.DirectoryID, &u.Username, &u.Email, &u.Name, &u.Disabled,
			&u.CreatedAt, &u.CreatedBy, &u.UpdatedAt, &u.UpdatedBy); err != nil {
			return domain.User{}, fmt.Errorf("scanning member: %w", err)
		}

		return u, nil
	})
	if notFound(err) { // id is not a UUID
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("scanning members of group %q: %w", id, err)
	}

	return users, nil
}

func scanGroup(row pgx.Row) (domain.Group, error) {
	var g domain.Group
	if err := row.Scan(&g.ID, &g.DN, &g.Name, &g.CreatedAt, &g.CreatedBy, &g.UpdatedAt, &g.UpdatedBy); err != nil {
		return domain.Group{}, fmt.Errorf("scanning group: %w", err)
	}

	return g, nil
}
