package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// UserRepository implements usecase.UserRepository. Soft-deleted users are
// invisible to all lookups.
type UserRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.UserRepository = (*UserRepository)(nil)

// NewUserRepository creates a UserRepository.
func NewUserRepository(pool *pgxpool.Pool) *UserRepository {
	return &UserRepository{pool: pool}
}

// selectUsers selects active users with their active groups (as a JSON array
// ordered by name). Append conditions with AND and ORDER clauses on u.
const selectUsers = `
SELECT u.id::text, u.directory_id, coalesce(u.username, ''), u.email, u.name, u.disabled,
       u.created_at, u.created_by, u.updated_at, u.updated_by,
       coalesce((
           SELECT json_agg(json_build_object(
                      'ID', g.id, 'DN', g.dn, 'Name', g.name,
                      'CreatedAt', g.created_at, 'CreatedBy', g.created_by,
                      'UpdatedAt', g.updated_at, 'UpdatedBy', g.updated_by)
                  ORDER BY g.name, g.dn)
           FROM user_groups ug JOIN groups g ON g.id = ug.group_id
           WHERE ug.user_id = u.id AND g.deleted_at IS NULL
       ), '[]')
FROM users u
WHERE u.deleted_at IS NULL`

// GetByUsername returns the user with the exact username.
func (r *UserRepository) GetByUsername(ctx context.Context, username string) (domain.User, error) {
	row := r.pool.QueryRow(ctx, selectUsers+` AND u.username = $1`, username)

	u, err := scanUser(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, fmt.Errorf("%w: %q", domain.ErrUserNotFound, username)
	}

	if err != nil {
		return domain.User{}, fmt.Errorf("selecting user %q: %w", username, err)
	}

	return u, nil
}

// GetByEmail returns the user with email, ignoring case. An enabled user wins
// over disabled ones, whose address may have passed on to them; of several
// enabled ones none is returned, but domain.ErrUserAmbiguous.
func (r *UserRepository) GetByEmail(ctx context.Context, email string) (domain.User, error) {
	rows, err := r.pool.Query(ctx, selectUsers+` AND u.email <> '' AND lower(u.email) = lower($1) ORDER BY u.disabled LIMIT 2`, email)
	if err != nil {
		return domain.User{}, fmt.Errorf("selecting user by email: %w", err)
	}

	users, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.User, error) { return scanUser(row) })
	if err != nil {
		return domain.User{}, fmt.Errorf("selecting user by email: %w", err)
	}

	if len(users) == 0 {
		return domain.User{}, fmt.Errorf("%w: email %q", domain.ErrUserNotFound, email)
	}

	if len(users) > 1 && !users[1].Disabled {
		return domain.User{}, fmt.Errorf("%w: email %q", domain.ErrUserAmbiguous, email)
	}

	return users[0], nil
}

// GetByID returns the user with the UUID id.
func (r *UserRepository) GetByID(ctx context.Context, id string) (domain.User, error) {
	row := r.pool.QueryRow(ctx, selectUsers+` AND u.id = $1::uuid`, id)

	u, err := scanUser(row)
	if notFound(err) {
		return domain.User{}, fmt.Errorf("%w: id %q", domain.ErrUserNotFound, id)
	}

	if err != nil {
		return domain.User{}, fmt.Errorf("selecting user %q: %w", id, err)
	}

	return u, nil
}

// GetByDirectoryID returns the user with the directory ID id.
func (r *UserRepository) GetByDirectoryID(ctx context.Context, id string) (domain.User, error) {
	row := r.pool.QueryRow(ctx, selectUsers+` AND u.directory_id = $1`, id)

	u, err := scanUser(row)
	if notFound(err) {
		return domain.User{}, fmt.Errorf("%w: directory id %q", domain.ErrUserNotFound, id)
	}

	if err != nil {
		return domain.User{}, fmt.Errorf("selecting user %q: %w", id, err)
	}

	return u, nil
}

// Upsert inserts or updates u by DirectoryID, re-enables it and moves its
// username away from any other row holding it. u's groups are upserted (by
// DN, updating their names) and replace its previous memberships. It returns
// the user's ID.
func (r *UserRepository) Upsert(ctx context.Context, u domain.User) (string, error) {
	dns, names := splitGroups(u.Groups)

	var id string

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`UPDATE users SET username = NULL WHERE username = $1 AND directory_id <> $2`,
			u.Username, u.DirectoryID); err != nil {
			return fmt.Errorf("releasing username %q: %w", u.Username, err)
		}

		err := tx.QueryRow(ctx, `
INSERT INTO users (directory_id, username, email, name, disabled)
VALUES ($1, $2, $3, $4, false)
ON CONFLICT (directory_id) DO UPDATE SET
    username = EXCLUDED.username,
    email = EXCLUDED.email,
    name = EXCLUDED.name,
    disabled = false
WHERE users.deleted_at IS NULL
RETURNING id::text`,
			u.DirectoryID, u.Username, u.Email, u.Name).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: directory id %q is deleted", domain.ErrUserNotFound, u.DirectoryID)
		}

		if err != nil {
			return fmt.Errorf("upserting user %q: %w", u.DirectoryID, err)
		}

		return replaceGroups(ctx, tx, id, dns, names)
	})
	if err != nil {
		return "", fmt.Errorf("upserting user %q: %w", u.DirectoryID, err)
	}

	return id, nil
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

// Disable marks the user with the UUID id as disabled and adds the event
// to deliver to disabled_user_events, in one transaction, so it is never
// lost. Disabling the user again, after they came back, starts the event's
// delivery over.
func (r *UserRepository) Disable(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		var directoryID string

		err := tx.QueryRow(ctx,
			`UPDATE users SET disabled = true WHERE id = $1::uuid AND deleted_at IS NULL RETURNING directory_id`,
			id).Scan(&directoryID)
		if notFound(err) {
			return fmt.Errorf("%w: id %q", domain.ErrUserNotFound, id)
		}

		if err != nil {
			return fmt.Errorf("updating user %q: %w", id, err)
		}

		if _, err := tx.Exec(ctx, `
INSERT INTO disabled_user_events (directory_id, disabled_at) VALUES ($1, now())
ON CONFLICT (directory_id) DO UPDATE SET disabled_at = EXCLUDED.disabled_at, revoked_at = NULL`,
			directoryID); err != nil {
			return fmt.Errorf("recording that user %q was disabled: %w", id, err)
		}

		return nil
	})
}

// replaceGroups upserts the groups with the given DNs and names and makes
// them the only memberships of userID.
func replaceGroups(ctx context.Context, tx pgx.Tx, userID string, dns, names []string) error {
	if _, err := tx.Exec(ctx, `
INSERT INTO groups (dn, name)
SELECT * FROM unnest($1::text[], $2::text[])
ON CONFLICT (dn) DO UPDATE SET name = EXCLUDED.name
WHERE groups.name IS DISTINCT FROM EXCLUDED.name`,
		dns, names); err != nil {
		return fmt.Errorf("upserting groups of user %q: %w", userID, err)
	}

	if _, err := tx.Exec(ctx, `
DELETE FROM user_groups ug USING groups g
WHERE ug.user_id = $1::uuid AND g.id = ug.group_id AND NOT (g.dn = ANY($2::text[]))`,
		userID, dns); err != nil {
		return fmt.Errorf("removing stale memberships of user %q: %w", userID, err)
	}

	if _, err := tx.Exec(ctx, `
INSERT INTO user_groups (user_id, group_id)
SELECT $1::uuid, g.id FROM groups g WHERE g.dn = ANY($2::text[])
ON CONFLICT DO NOTHING`,
		userID, dns); err != nil {
		return fmt.Errorf("adding memberships of user %q: %w", userID, err)
	}

	return nil
}

// splitGroups returns the DNs and names of groups as parallel slices,
// dropping repeated DNs (the first occurrence wins). Both are never nil.
func splitGroups(groups []domain.Group) (dns, names []string) {
	dns, names = make([]string, 0, len(groups)), make([]string, 0, len(groups))

	seen := make(map[string]bool, len(groups))
	for _, g := range groups {
		if seen[g.DN] {
			continue
		}

		seen[g.DN] = true
		dns = append(dns, g.DN)
		names = append(names, g.Name)
	}

	return dns, names
}

// jsonGroup is a group as aggregated (to JSON) by selectUsers.
type jsonGroup struct {
	ID, DN, Name         string
	CreatedBy, UpdatedBy string
	CreatedAt, UpdatedAt time.Time
}

func scanUser(row pgx.Row) (domain.User, error) {
	var (
		u      domain.User
		groups []jsonGroup
	)
	if err := row.Scan(&u.ID, &u.DirectoryID, &u.Username, &u.Email, &u.Name, &u.Disabled,
		&u.CreatedAt, &u.CreatedBy, &u.UpdatedAt, &u.UpdatedBy, &groups); err != nil {
		return domain.User{}, fmt.Errorf("scanning user: %w", err)
	}

	u.Groups = make([]domain.Group, 0, len(groups))
	for _, g := range groups {
		u.Groups = append(u.Groups, domain.Group{
			ID: g.ID, DN: g.DN, Name: g.Name,
			CreatedAt: g.CreatedAt.UTC(), CreatedBy: g.CreatedBy,
			UpdatedAt: g.UpdatedAt.UTC(), UpdatedBy: g.UpdatedBy,
		})
	}

	return u, nil
}
