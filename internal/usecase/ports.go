// Package usecase contains the application's use cases and the ports
// (interfaces) they depend on. Infrastructure implements these ports.
package usecase

import (
	"context"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// TokenVerifier validates a raw bearer access token and returns the caller.
// Implementations must return an error wrapping domain.ErrUnauthenticated for
// any invalid token.
type TokenVerifier interface {
	Verify(ctx context.Context, rawToken string) (domain.Principal, error)
}

// UserRepository persists locally known users.
// Lookups of unknown users must return an error wrapping domain.ErrUserNotFound.
type UserRepository interface {
	GetByUsername(ctx context.Context, username string) (domain.User, error)
	// Upsert inserts or updates u by ID and clears Disabled. A username held by
	// another user is moved to u.
	Upsert(ctx context.Context, u domain.User) error
	List(ctx context.Context) ([]domain.User, error)
	SetDisabled(ctx context.Context, id string, disabled bool) error
}

// UserDirectory is the authoritative source of users (LDAP).
// Lookups of unknown users must return an error wrapping domain.ErrUserNotFound.
type UserDirectory interface {
	FindByUsername(ctx context.Context, username string) (domain.User, error)
	FindByID(ctx context.Context, id string) (domain.User, error)
}
