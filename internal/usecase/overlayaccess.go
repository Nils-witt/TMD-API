package usecase

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

const (
	// maxOverlayUsers and maxOverlayGroups bound the users and groups an
	// overlay is granted to.
	maxOverlayUsers  = 256
	maxOverlayGroups = 64
)

// OverlayAccessService manages who may see which overlay, and answers it for
// the overlay routes. An overlay is seen by the admin group only until it
// grants others access.
type OverlayAccessService struct {
	repo  OverlayAccessRepository
	users UserRepository
}

// NewOverlayAccessService creates an OverlayAccessService.
func NewOverlayAccessService(repo OverlayAccessRepository, users UserRepository) *OverlayAccessService {
	return &OverlayAccessService{repo: repo, users: users}
}

// OverlayCaller is the caller asking for overlays: their group names and
// whether they are in the admin group. Their username is the context's
// actor.
type OverlayCaller struct {
	Groups  []string
	IsAdmin bool
}

// List returns every grant, ordered by overlay ID.
func (s *OverlayAccessService) List(ctx context.Context) ([]domain.OverlayAccess, error) {
	list, err := s.repo.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing overlay access: %w", err)
	}
	slices.SortFunc(list, func(a, b domain.OverlayAccess) int { return strings.Compare(a.OverlayID, b.OverlayID) })
	return list, nil
}

// Grant lets every caller (everyone), or the users (users.id) and members of
// the groups (group names) given, see the overlay with the UUID overlayID,
// replacing its previous grant. Users and groups are trimmed, sorted and
// deduplicated; users added must be known, enabled users
// (domain.ErrInvalidReference), users granted already may stay. A grant of
// nobody leaves the overlay to the admin group, as Revoke does. The overlay is not checked against the tile
// server, which may be unreachable.
func (s *OverlayAccessService) Grant(ctx context.Context, overlayID string, everyone bool, users, groups []string) (domain.OverlayAccess, error) {
	if !validID(overlayID) {
		return domain.OverlayAccess{}, fmt.Errorf("%w: overlay ID is not a UUID", domain.ErrInvalid)
	}
	overlayID = strings.ToLower(overlayID)
	prev, err := s.repo.Get(ctx, overlayID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return domain.OverlayAccess{}, fmt.Errorf("loading overlay access %q: %w", overlayID, err)
	}
	if users, err = s.validateUsers(ctx, prev.Users, users); err != nil {
		return domain.OverlayAccess{}, err
	}
	if groups, err = validateOverlayGroups(groups); err != nil {
		return domain.OverlayAccess{}, err
	}
	a, err := s.repo.Put(ctx, domain.OverlayAccess{OverlayID: overlayID, Everyone: everyone, Users: users, Groups: groups})
	if err != nil {
		return domain.OverlayAccess{}, fmt.Errorf("granting access to overlay %q: %w", overlayID, err)
	}
	return a, nil
}

// Revoke removes the grant of the overlay with the UUID overlayID, so only
// the admin group sees it. Revoking an overlay without a grant changes
// nothing.
func (s *OverlayAccessService) Revoke(ctx context.Context, overlayID string) error {
	if !validID(overlayID) {
		return fmt.Errorf("%w: overlay ID is not a UUID", domain.ErrInvalid)
	}
	if err := s.repo.Delete(ctx, strings.ToLower(overlayID)); err != nil {
		return fmt.Errorf("revoking access to overlay %q: %w", overlayID, err)
	}
	return nil
}

// Visible returns the overlays of list that c may see, in order.
func (s *OverlayAccessService) Visible(ctx context.Context, c OverlayCaller, list []domain.Overlay) ([]domain.Overlay, error) {
	if c.IsAdmin {
		return list, nil
	}
	rules, err := s.repo.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing overlay access: %w", err)
	}
	if len(rules) == 0 {
		return []domain.Overlay{}, nil
	}
	byID := make(map[string]domain.OverlayAccess, len(rules))
	for _, r := range rules {
		byID[r.OverlayID] = r
	}
	v := lazyViewer{s: s, c: c}
	out := make([]domain.Overlay, 0, len(list))
	for _, o := range list {
		r, granted := byID[strings.ToLower(o.ID)]
		if !granted {
			continue
		}
		ok, err := v.allows(ctx, r)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, o)
		}
	}
	return out, nil
}

// Allowed reports whether c may see the overlay with the ID overlayID. It
// runs for every tile, so the caller's user is only looked up when the grant
// is not for everyone and names no group of theirs.
func (s *OverlayAccessService) Allowed(ctx context.Context, c OverlayCaller, overlayID string) (bool, error) {
	if c.IsAdmin {
		return true, nil
	}
	if !validID(overlayID) {
		return false, nil
	}
	r, err := s.repo.Get(ctx, strings.ToLower(overlayID))
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("loading overlay access %q: %w", overlayID, err)
	}
	v := lazyViewer{s: s, c: c}
	return v.allows(ctx, r)
}

// lazyViewer looks the caller's user up once, the first time a grant needs
// it.
type lazyViewer struct {
	s      *OverlayAccessService
	c      OverlayCaller
	loaded bool
	userID string
}

func (v *lazyViewer) allows(ctx context.Context, r domain.OverlayAccess) (bool, error) {
	if r.Allows(domain.OverlayViewer{Groups: v.c.Groups}) {
		return true, nil
	}
	if len(r.Users) == 0 {
		return false, nil
	}
	if !v.loaded {
		id, err := v.s.callerID(ctx)
		if err != nil {
			return false, err
		}
		v.userID, v.loaded = id, true
	}
	return r.Allows(domain.OverlayViewer{UserID: v.userID}), nil
}

// callerID returns the users.id of the context's actor, empty without a
// synced user.
func (s *OverlayAccessService) callerID(ctx context.Context) (string, error) {
	username, _ := domain.ActorFrom(ctx)
	if username == "" {
		return "", nil
	}
	u, err := s.users.GetByUsername(ctx, username)
	switch {
	case errors.Is(err, domain.ErrUserNotFound):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("loading user %q: %w", username, err)
	}
	return u.ID, nil
}

// validateUsers returns the user IDs of ids, sorted and deduplicated, or the
// problem with them. IDs in kept need not be enabled any more.
func (s *OverlayAccessService) validateUsers(ctx context.Context, kept, ids []string) ([]string, error) {
	users := make([]string, 0, len(ids))
	for _, id := range ids {
		users = append(users, strings.ToLower(strings.TrimSpace(id)))
	}
	slices.Sort(users)
	users = slices.Compact(users)
	if len(users) > maxOverlayUsers {
		return nil, fmt.Errorf("%w: users has more than %d entries", domain.ErrInvalid, maxOverlayUsers)
	}
	for _, id := range users {
		if slices.Contains(kept, id) {
			continue
		}
		if !validID(id) {
			return nil, fmt.Errorf("%w: user %q does not exist", domain.ErrInvalidReference, id)
		}
		u, err := s.users.GetByID(ctx, id)
		if errors.Is(err, domain.ErrUserNotFound) || (err == nil && u.Disabled) {
			return nil, fmt.Errorf("%w: user %q does not exist", domain.ErrInvalidReference, id)
		}
		if err != nil {
			return nil, fmt.Errorf("loading user %q: %w", id, err)
		}
	}
	return users, nil
}

func validateOverlayGroups(groups []string) ([]string, error) {
	groups = normalizeGroups(groups)
	if len(groups) > maxOverlayGroups {
		return nil, fmt.Errorf("%w: groups has more than %d entries", domain.ErrInvalid, maxOverlayGroups)
	}
	for _, g := range groups {
		if err := checkNotBlank("group name", g); err != nil {
			return nil, err
		}
		if err := checkMaxLen("group name", g, maxGroupName); err != nil {
			return nil, err
		}
	}
	return groups, nil
}
