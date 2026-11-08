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
// Lookups of unknown (or soft-deleted) users must return an error wrapping
// domain.ErrUserNotFound. Writes are attributed to the actor in the context
// (domain.WithActor) and fail with domain.ErrNoActor without one.
type UserRepository interface {
	GetByUsername(ctx context.Context, username string) (domain.User, error)
	// GetByID returns the user with the UUID id.
	GetByID(ctx context.Context, id string) (domain.User, error)
	// Upsert inserts or updates u by DirectoryID, clears Disabled and returns
	// the user's ID. A username held by another user is moved to u. Upserting
	// a soft-deleted user fails with domain.ErrUserNotFound.
	Upsert(ctx context.Context, u domain.User) (id string, err error)
	// List returns all users ordered by username (users without a username
	// last).
	List(ctx context.Context) ([]domain.User, error)
	// SetDisabled sets the disabled flag of the user with the UUID id.
	SetDisabled(ctx context.Context, id string, disabled bool) error
}

// UserDirectory is the authoritative source of users (LDAP). Returned users
// carry DirectoryID (not ID), and their groups carry DN (not ID).
// Lookups of unknown users must return an error wrapping domain.ErrUserNotFound.
type UserDirectory interface {
	FindByUsername(ctx context.Context, username string) (domain.User, error)
	// FindByID returns the user with the directory identifier id.
	FindByID(ctx context.Context, id string) (domain.User, error)
}

// GroupRepository reads persisted groups and their memberships.
// Lookups of unknown groups must return an error wrapping
// domain.ErrGroupNotFound.
type GroupRepository interface {
	// List returns all groups with at least one member, ordered by name.
	List(ctx context.Context) ([]domain.Group, error)
	// Get returns the group with the UUID id.
	Get(ctx context.Context, id string) (domain.Group, error)
	// Members returns the users (enabled and disabled) in the group with the
	// UUID id, ordered by username. Their Groups field is not populated.
	// An unknown group yields an empty list.
	Members(ctx context.Context, id string) ([]domain.User, error)
}

// AuditLogRepository reads the audit log.
type AuditLogRepository interface {
	// List returns the entries matching f, newest first, at most f.Limit.
	List(ctx context.Context, f domain.AuditFilter) ([]domain.AuditEntry, error)
}
