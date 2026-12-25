package usecase

import (
	"context"
	"time"

	"nilswitt.dev/tmd-kit/screentoken"

	"nilswitt.dev/tmd-api/internal/domain"
)

// ScreenRepository persists the screens. A missing one is domain.ErrNotFound.
// Every change but Touch is announced on the change feed. The screens it
// returns may have a link that expired (domain.Screen.Current).
type ScreenRepository interface {
	// Register stores a new screen that is not linked. It fails with
	// domain.ErrDuplicate when the name is taken and with
	// domain.ErrTooManyScreens when maxUnlinked screens wait already.
	Register(ctx context.Context, r ScreenRegistration, maxUnlinked int) (domain.Screen, error)
	// ByCredential finds the screen with the SHA-256 of a credential.
	ByCredential(ctx context.Context, hash [32]byte) (domain.Screen, error)
	// List returns the screens without a link at now, and those linked to the
	// scope scopeID (empty for Global), by name.
	List(ctx context.Context, scopeID string, now time.Time) ([]domain.Screen, error)
	// Update changes the link of the screen id to what change returns for the
	// current one (nil for none, which is also given for one expired at now),
	// and records the change in the audit log where the instance has one of
	// its own. An error of change is returned and changes nothing.
	Update(ctx context.Context, id string, now time.Time, change func(*domain.ScreenLink) (*domain.ScreenLink, error)) (domain.Screen, error)
	// Touch sets the screen's last use to now unless it was set less than
	// every ago.
	Touch(ctx context.Context, id string, now time.Time, every time.Duration) error
	// Sweep clears the links expired at now and deletes the screens without a
	// link last seen before staleBefore.
	Sweep(ctx context.Context, now, staleBefore time.Time) error
}

// ScreenRegistration is a new screen.
type ScreenRegistration struct {
	Name           string
	CredentialHash [32]byte
	UserAgent      string
}

// ScreenTokenIssuer issues the tokens screens load overlays with
// (screentoken.Issuer of tmd-kit).
type ScreenTokenIssuer interface {
	Issue(g screentoken.Grant) (raw string, expires time.Time, err error)
}

// ScreenAccess resolves what a screen may read (IdentityService).
type ScreenAccess interface {
	Resolve(ctx context.Context, p domain.Principal, sessionID string) (domain.PermissionSet, *domain.Session, error)
}

// ScreenMissions loads the mission sent to a screen (MissionService).
type ScreenMissions interface {
	Get(ctx context.Context, id string) (domain.Mission, error)
}
