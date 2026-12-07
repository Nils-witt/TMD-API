package usecase

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/slicesx"
)

// List page sizes.
const (
	DefaultPageLimit = 50
	MaxPageLimit     = 200
)

// Field is an optional value of a partial update: Set reports whether the
// field is to be changed.
type Field[T any] struct {
	Value T
	Set   bool
}

// Set returns a Field that changes the value to v.
func Set[T any](v T) Field[T] { return Field[T]{Value: v, Set: true} }

// apply stores the value in dst if the field is set.
func (f Field[T]) apply(dst *T) {
	if f.Set {
		*dst = f.Value
	}
}

// normalizePage validates p and applies the default and maximum limit. It asks
// for one extra entity so that pageOf can tell whether another page exists.
func normalizePage(p domain.Page) (domain.Page, int, error) {
	switch {
	case p.Limit < 0:
		return p, 0, fmt.Errorf("%w: negative limit", ErrInvalidFilter)
	case p.Limit == 0:
		p.Limit = DefaultPageLimit
	case p.Limit > MaxPageLimit:
		p.Limit = MaxPageLimit
	}

	if p.Before != "" && !validID(p.Before) {
		return p, 0, fmt.Errorf("%w: before is not a UUID", ErrInvalidFilter)
	}

	want := p.Limit
	p.Limit++

	return p, want, nil
}

// pageOf cuts items (fetched with normalizePage) to want and returns the
// cursor of the next page, empty on the last one. The result is never nil.
func pageOf[T any](items []T, want int, id func(T) string) ([]T, string) {
	var next string

	if len(items) > want {
		items = items[:want]
		next = id(items[want-1])
	}

	items = slicesx.NonNil(items)

	return items, next
}

// requireID returns an error wrapping domain.ErrNotFound unless id is a UUID.
func requireID(id string) error {
	if !validID(id) {
		return fmt.Errorf("%w: invalid id %q", domain.ErrNotFound, id)
	}

	return nil
}

// checkRef validates an optional reference: empty or a UUID.
func checkRef(field, id string) error {
	if id != "" && !validID(id) {
		return fmt.Errorf("%w: %s is not a UUID", domain.ErrInvalid, field)
	}

	return nil
}

// checkRequiredRef validates a required reference.
func checkRequiredRef(field, id string) error {
	if id == "" {
		return fmt.Errorf("%w: %s is required", domain.ErrInvalid, field)
	}

	return checkRef(field, id)
}

// checkNotBlank requires s to contain a non-whitespace character.
func checkNotBlank(field, s string) error {
	if strings.TrimSpace(s) == "" {
		return fmt.Errorf("%w: %s must not be blank", domain.ErrInvalid, field)
	}

	return nil
}

// checkMaxLen limits s to max characters.
func checkMaxLen(field, s string, maxLen int) error {
	if utf8.RuneCountInString(s) > maxLen {
		return fmt.Errorf("%w: %s is longer than %d characters", domain.ErrInvalid, field, maxLen)
	}

	return nil
}

// requireMissionAccess checks that the caller of ctx may read m and
// everything belonging to it: m must be in the session's scope (else it does
// not exist, domain.ErrNotFound), the caller needs
// domain.PermissionMissionsView, and a mission closed long ago
// (domain.Mission.ClosedLongAgo) needs domain.PermissionMissionsHistoryView
// too (else domain.ErrForbidden).
func requireMissionAccess(ctx context.Context, m domain.Mission) error {
	if !domain.InScope(ctx, m.ScopeID) {
		return fmt.Errorf("%w: mission %q", domain.ErrNotFound, m.ID)
	}

	if err := requirePermission(ctx, domain.PermissionMissionsView); err != nil {
		return err
	}

	if m.ClosedLongAgo(time.Now()) && !domain.PermissionsFrom(ctx).Has(domain.PermissionMissionsHistoryView) {
		return fmt.Errorf("%w: mission %q was closed more than %s ago (needs permission %s)",
			domain.ErrForbidden, m.ID, domain.ClosedMissionRetention, domain.PermissionMissionsHistoryView)
	}

	return nil
}

// openAndAccessible is the MissionGuard of the writes below a mission that
// need domain.PermissionMissionsEdit (openAndWritable).
func openAndAccessible(ctx context.Context) MissionGuard {
	return openAndWritable(ctx, domain.PermissionMissionsEdit)
}

// openAndWritable is the MissionGuard of a write below a mission needing the
// permission perm: the caller must have access to the mission
// (requireMissionAccess), hold perm, and the mission must be open
// (requireOpen), in this order.
func openAndWritable(ctx context.Context, perm string) MissionGuard {
	return func(m domain.Mission) error {
		if err := requireMissionAccess(ctx, m); err != nil {
			return err
		}

		if err := requirePermission(ctx, perm); err != nil {
			return err
		}

		return requireOpen(m)
	}
}

// loadAccessibleMission loads the mission missionID through repo and checks
// requireMissionAccess.
func loadAccessibleMission(ctx context.Context, repo MissionRepository, missionID string) error {
	_, err := loadReadableMission(ctx, repo, missionID)
	return err
}

// loadReadableMission loads the mission missionID through repo and checks
// requireMissionAccess.
func loadReadableMission(ctx context.Context, repo MissionRepository, missionID string) (domain.Mission, error) {
	m, err := repo.Get(ctx, missionID)
	if err != nil {
		return domain.Mission{}, fmt.Errorf("loading mission %q: %w", missionID, err)
	}

	if err := requireMissionAccess(ctx, m); err != nil {
		return domain.Mission{}, err
	}

	return m, nil
}

// requireOpen fails with domain.ErrMissionClosed if m is closed.
func requireOpen(m domain.Mission) error {
	if m.Status == domain.MissionClosed {
		return domain.ErrMissionClosed
	}

	return nil
}

// actorOf returns the acting username of ctx, or domain.ErrNoActor.
func actorOf(ctx context.Context) (string, error) {
	actor, ok := domain.ActorFrom(ctx)
	if !ok {
		return "", domain.ErrNoActor
	}

	return actor, nil
}
