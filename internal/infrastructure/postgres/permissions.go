package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/slicesx"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// GroupPermissionRepository implements usecase.GroupPermissionRepository.
type GroupPermissionRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.GroupPermissionRepository = (*GroupPermissionRepository)(nil)

// NewGroupPermissionRepository creates a GroupPermissionRepository.
func NewGroupPermissionRepository(pool *pgxpool.Pool) *GroupPermissionRepository {
	return &GroupPermissionRepository{pool: pool}
}

// ForGroupNames returns the distinct active permissions of the active groups
// named names.
func (r *GroupPermissionRepository) ForGroupNames(ctx context.Context, names []string) ([]string, error) {
	rows, err := r.pool.Query(ctx, `
SELECT DISTINCT gp.permission FROM group_permissions gp JOIN groups g ON g.id = gp.group_id
WHERE gp.deleted_at IS NULL AND g.deleted_at IS NULL AND g.name = ANY($1)
ORDER BY gp.permission`, names)

	return collectStrings(rows, err, "permissions of groups")
}

// ForGroup returns the active permissions of the group with the UUID id.
func (r *GroupPermissionRepository) ForGroup(ctx context.Context, groupID string) ([]string, error) {
	rows, err := r.pool.Query(ctx, `
SELECT permission FROM group_permissions
WHERE group_id = $1::uuid AND deleted_at IS NULL ORDER BY permission`, groupID)

	return collectStrings(rows, err, "permissions of group")
}

// ReplaceForGroup revokes (soft-deletes) the grants of the group not in perms
// and grants the missing ones, in one transaction.
func (r *GroupPermissionRepository) ReplaceForGroup(ctx context.Context, groupID string, perms []string) error {
	perms = slicesx.NonNil(perms)

	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		// Serialises concurrent replacements of the same group.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM groups WHERE id = $1::uuid FOR UPDATE`, groupID); err != nil {
			return fmt.Errorf("locking group %q: %w", groupID, err)
		}

		if _, err := tx.Exec(ctx, `
UPDATE group_permissions SET deleted_at = now()
WHERE group_id = $1::uuid AND deleted_at IS NULL AND NOT (permission = ANY($2))`, groupID, perms); err != nil {
			return fmt.Errorf("revoking permissions of group %q: %w", groupID, err)
		}

		if _, err := tx.Exec(ctx, `
INSERT INTO group_permissions (group_id, permission)
SELECT $1::uuid, p FROM unnest($2::text[]) p
WHERE NOT EXISTS (SELECT 1 FROM group_permissions gp
                  WHERE gp.group_id = $1::uuid AND gp.permission = p AND gp.deleted_at IS NULL)`, groupID, perms); err != nil {
			return fmt.Errorf("granting permissions of group %q: %w", groupID, err)
		}

		return nil
	})
}

func collectStrings(rows pgx.Rows, err error, what string) ([]string, error) {
	if err != nil {
		return nil, fmt.Errorf("listing %s: %w", what, err)
	}

	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("scanning %s: %w", what, err)
	}

	return out, nil
}
