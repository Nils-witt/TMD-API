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

const userColumns = `id, coalesce(username, ''), email, name, groups, disabled`

// GetByUsername returns the user with the exact username.
func (r *UserRepository) GetByUsername(ctx context.Context, username string) (domain.User, error) {
	row := r.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE username = $1`, username)
	u, err := scanUser(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, fmt.Errorf("%w: %q", domain.ErrUserNotFound, username)
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("selecting user %q: %w", username, err)
	}
	return u, nil
}

// Upsert inserts or updates u, re-enables it and moves its username away
// from any other row holding it.
func (r *UserRepository) Upsert(ctx context.Context, u domain.User) error {
	groups := u.Groups
	if groups == nil {
		groups = []string{}
	}
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`UPDATE users SET username = NULL, updated_at = now() WHERE username = $1 AND id <> $2`,
			u.Username, u.ID); err != nil {
			return fmt.Errorf("releasing username %q: %w", u.Username, err)
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO users (id, username, email, name, groups, disabled)
VALUES ($1, $2, $3, $4, $5, false)
ON CONFLICT (id) DO UPDATE SET
    username = EXCLUDED.username,
    email = EXCLUDED.email,
    name = EXCLUDED.name,
    groups = EXCLUDED.groups,
    disabled = false,
    updated_at = now()`,
			u.ID, u.Username, u.Email, u.Name, groups); err != nil {
			return fmt.Errorf("upserting user %q: %w", u.ID, err)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("upsert transaction: %w", err)
	}
	return nil
}

// List returns all users.
func (r *UserRepository) List(ctx context.Context) ([]domain.User, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+userColumns+` FROM users ORDER BY id`)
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

func scanUser(row pgx.Row) (domain.User, error) {
	var u domain.User
	if err := row.Scan(&u.ID, &u.Username, &u.Email, &u.Name, &u.Groups, &u.Disabled); err != nil {
		return domain.User{}, fmt.Errorf("scanning user: %w", err)
	}
	return u, nil
}
