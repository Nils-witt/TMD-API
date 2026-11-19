package usecase

import (
	"context"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// UserFunctionRepository persists the user functions with their functional
// permissions and the groups that may choose them. Writes are attributed to
// the actor in the context. A missing function is
// domain.ErrUserFunctionNotFound.
type UserFunctionRepository interface {
	// List returns the active functions, ordered by name.
	List(ctx context.Context) ([]domain.UserFunction, error)
	Get(ctx context.Context, id string) (domain.UserFunction, error)
	// Create stores the name, description and message flags of f.
	Create(ctx context.Context, f domain.UserFunction) (domain.UserFunction, error)
	// Update changes the name, description and message flags of the function with the UUID
	// id through fn.
	Update(ctx context.Context, id string, fn func(*domain.UserFunction) error) (domain.UserFunction, error)
	// Delete soft-deletes the function and its grants.
	Delete(ctx context.Context, id string) error
	// SetPermissions makes perms the permissions of the function.
	SetPermissions(ctx context.Context, id string, perms []string) error
	// SetGroups makes groupIDs (UUIDs of active groups) the groups that may
	// choose the function; an unknown group is domain.ErrInvalidReference.
	SetGroups(ctx context.Context, id string, groupIDs []string) error
	// SetViews makes views and pages (validated) the views and responsive
	// pages of the function.
	SetViews(ctx context.Context, id string, views, pages []string) error
	// ForGroupNames returns the active functions any of the active groups
	// named names (as in domain.Principal.Groups) may choose, ordered by
	// name.
	ForGroupNames(ctx context.Context, names []string) ([]domain.UserFunction, error)
}

// UserPermissionRepository persists the personal permissions granted to
// users directly. Writes are attributed to the actor in the context.
type UserPermissionRepository interface {
	// ForUsername returns the permissions granted to the active user with
	// the username, sorted.
	ForUsername(ctx context.Context, username string) ([]string, error)
	// ForUser returns the permissions granted to the user with the UUID id,
	// sorted.
	ForUser(ctx context.Context, userID string) ([]string, error)
	// ReplaceForUser makes perms the permissions of the user with the UUID
	// id, revoking the others.
	ReplaceForUser(ctx context.Context, userID string, perms []string) error
}

// SessionRepository persists the sessions. A missing one is
// domain.ErrNotFound. Sessions are not entities: their writes need no actor.
type SessionRepository interface {
	// Create stores s and returns it with its ID and timestamps.
	Create(ctx context.Context, s domain.Session) (domain.Session, error)
	Get(ctx context.Context, id string) (domain.Session, error)
	// Touch sets the session's last use to now unless it was set less than
	// every ago.
	Touch(ctx context.Context, id string, now time.Time, every time.Duration) error
	// End ends the active session with the UUID id; ending an ended one
	// changes nothing.
	End(ctx context.Context, id string, reason domain.SessionEndReason, now time.Time) error
	// EndForFunction ends the active sessions of the function functionID.
	EndForFunction(ctx context.Context, functionID string, reason domain.SessionEndReason, now time.Time) error
	// ListActive returns the active sessions of username ("" for every
	// user), newest first.
	ListActive(ctx context.Context, username string) ([]domain.Session, error)
}
