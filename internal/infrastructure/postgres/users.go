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

// UserRepository implements usecase.UserRepository.
type UserRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.UserRepository = (*UserRepository)(nil)

// NewUserRepository creates a UserRepository.
func NewUserRepository(pool *pgxpool.Pool) *UserRepository {
	return &UserRepository{pool: pool}
}

// selectUsers selects users with their groups (as a JSON array of
// {"id","name"} objects, ordered by name). Append WHERE/ORDER clauses on u.
const selectUsers = `
SELECT u.id, coalesce(u.username, ''), u.email, u.name, u.disabled,
       coalesce((
           SELECT json_agg(json_build_object('id', g.id, 'name', g.name) ORDER BY g.name, g.id)
           FROM user_groups ug JOIN groups g ON g.id = ug.group_id
           WHERE ug.user_id = u.id
       ), '[]')
FROM users u`

// GetByUsername returns the user with the exact username.
func (r *UserRepository) GetByUsername(ctx context.Context, username string) (domain.User, error) {
	row := r.pool.QueryRow(ctx, selectUsers+` WHERE u.username = $1`, username)
	u, err := scanUser(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, fmt.Errorf("%w: %q", domain.ErrUserNotFound, username)
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("selecting user %q: %w", username, err)
	}
	return u, nil
}

// GetByID returns the user with id.
func (r *UserRepository) GetByID(ctx context.Context, id string) (domain.User, error) {
	row := r.pool.QueryRow(ctx, selectUsers+` WHERE u.id = $1`, id)
	u, err := scanUser(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, fmt.Errorf("%w: id %q", domain.ErrUserNotFound, id)
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("selecting user %q: %w", id, err)
	}
	return u, nil
}

// Upsert inserts or updates u, re-enables it and moves its username away
// from any other row holding it. u's groups are upserted (by ID, updating
// their names) and replace its previous memberships.
func (r *UserRepository) Upsert(ctx context.Context, u domain.User) error {
	groupIDs, groupNames := splitGroups(u.Groups)
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`UPDATE users SET username = NULL, updated_at = now() WHERE username = $1 AND id <> $2`,
			u.Username, u.ID); err != nil {
			return fmt.Errorf("releasing username %q: %w", u.Username, err)
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO users (id, username, email, name, disabled)
VALUES ($1, $2, $3, $4, false)
ON CONFLICT (id) DO UPDATE SET
    username = EXCLUDED.username,
    email = EXCLUDED.email,
    name = EXCLUDED.name,
    disabled = false,
    updated_at = now()`,
			u.ID, u.Username, u.Email, u.Name); err != nil {
			return fmt.Errorf("upserting user %q: %w", u.ID, err)
		}
		return replaceGroups(ctx, tx, u.ID, groupIDs, groupNames)
	})
	if err != nil {
		return fmt.Errorf("upsert transaction: %w", err)
	}
	return nil
}

// List returns all users ordered by username (users without a username
// last).
func (r *UserRepository) List(ctx context.Context) ([]domain.User, error) {
	rows, err := r.pool.Query(ctx, selectUsers+` ORDER BY u.username NULLS LAST, u.id`)
	if err != nil {
		return nil, fmt.Errorf("listing users: %w", err)
	}
	users, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.User, error) {
		return scanUser(row)
	})
	if err != nil {
		return nil, fmt.Errorf("scanning users: %w", err)
	}
	return users, nil
}

// SetDisabled sets the disabled flag of the user with id.
func (r *UserRepository) SetDisabled(ctx context.Context, id string, disabled bool) error {
	tag, err := r.pool.Exec(ctx, `UPDATE users SET disabled = $2, updated_at = now() WHERE id = $1`, id, disabled)
	if err != nil {
		return fmt.Errorf("updating user %q: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: id %q", domain.ErrUserNotFound, id)
	}
	return nil
}

// replaceGroups upserts the given groups and makes them the only memberships
// of userID.
func replaceGroups(ctx context.Context, tx pgx.Tx, userID string, ids, names []string) error {
	if _, err := tx.Exec(ctx, `
INSERT INTO groups (id, name)
SELECT * FROM unnest($1::text[], $2::text[])
ON CONFLICT (id) DO UPDATE SET
    name = EXCLUDED.name,
    updated_at = now()
WHERE groups.name IS DISTINCT FROM EXCLUDED.name`,
		ids, names); err != nil {
		return fmt.Errorf("upserting groups of user %q: %w", userID, err)
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM user_groups WHERE user_id = $1 AND NOT (group_id = ANY($2::text[]))`,
		userID, ids); err != nil {
		return fmt.Errorf("removing stale memberships of user %q: %w", userID, err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO user_groups (user_id, group_id)
SELECT $1, unnest($2::text[])
ON CONFLICT DO NOTHING`,
		userID, ids); err != nil {
		return fmt.Errorf("adding memberships of user %q: %w", userID, err)
	}
	return nil
}

// splitGroups returns the IDs and names of groups as parallel slices,
// dropping repeated IDs (the first occurrence wins). Both are never nil.
func splitGroups(groups []domain.Group) (ids, names []string) {
	ids, names = make([]string, 0, len(groups)), make([]string, 0, len(groups))
	seen := make(map[string]bool, len(groups))
	for _, g := range groups {
		if seen[g.ID] {
			continue
		}
		seen[g.ID] = true
		ids = append(ids, g.ID)
		names = append(names, g.Name)
	}
	return ids, names
}

func scanUser(row pgx.Row) (domain.User, error) {
	var u domain.User
	if err := row.Scan(&u.ID, &u.Username, &u.Email, &u.Name, &u.Disabled, &u.Groups); err != nil {
		return domain.User{}, fmt.Errorf("scanning user: %w", err)
	}
	return u, nil
}
