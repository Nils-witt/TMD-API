package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// GroupRepository implements usecase.GroupRepository. Groups are written by
// UserRepository.Upsert together with their memberships.
type GroupRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.GroupRepository = (*GroupRepository)(nil)

// NewGroupRepository creates a GroupRepository.
func NewGroupRepository(pool *pgxpool.Pool) *GroupRepository {
	return &GroupRepository{pool: pool}
}

// List returns all groups with at least one member, ordered by name.
func (r *GroupRepository) List(ctx context.Context) ([]domain.Group, error) {
	rows, err := r.pool.Query(ctx, `
SELECT g.id, g.name FROM groups g
WHERE EXISTS (SELECT 1 FROM user_groups ug WHERE ug.group_id = g.id)
ORDER BY g.name, g.id`)
	if err != nil {
		return nil, fmt.Errorf("listing groups: %w", err)
	}
	groups, err := pgx.CollectRows(rows, pgx.RowToStructByPos[domain.Group])
	if err != nil {
		return nil, fmt.Errorf("scanning groups: %w", err)
	}
	return groups, nil
}

// Get returns the group with id.
func (r *GroupRepository) Get(ctx context.Context, id string) (domain.Group, error) {
	var g domain.Group
	err := r.pool.QueryRow(ctx, `SELECT id, name FROM groups WHERE id = $1`, id).Scan(&g.ID, &g.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Group{}, fmt.Errorf("%w: %q", domain.ErrGroupNotFound, id)
	}
	if err != nil {
		return domain.Group{}, fmt.Errorf("selecting group %q: %w", id, err)
	}
	return g, nil
}

// Members returns the users in the group with id, ordered by username (users
// without a username last).
func (r *GroupRepository) Members(ctx context.Context, id string) ([]domain.User, error) {
	rows, err := r.pool.Query(ctx, `
SELECT u.id, coalesce(u.username, ''), u.email, u.name, u.disabled
FROM user_groups ug JOIN users u ON u.id = ug.user_id
WHERE ug.group_id = $1
ORDER BY u.username NULLS LAST, u.id`, id)
	if err != nil {
		return nil, fmt.Errorf("listing members of group %q: %w", id, err)
	}
	users, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.User, error) {
		var u domain.User
		if err := row.Scan(&u.ID, &u.Username, &u.Email, &u.Name, &u.Disabled); err != nil {
			return domain.User{}, fmt.Errorf("scanning member: %w", err)
		}
		return u, nil
	})
	if err != nil {
		return nil, fmt.Errorf("scanning members of group %q: %w", id, err)
	}
	return users, nil
}
