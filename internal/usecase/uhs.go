package usecase

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// UHSService manages the UHS. Every caller may list the UHS of its session's
// scope; listing every scope's and changing them needs
// domain.PermissionUHSManage. Each UHS has its own user function, created,
// renamed and deleted with it; deactivating or deleting the UHS ends the
// function's sessions.
type UHSService struct {
	repo     UHSRepository
	sessions SessionRepository
	now      func() time.Time
}

// NewUHSService creates a UHSService.
func NewUHSService(repo UHSRepository, sessions SessionRepository) *UHSService {
	return &UHSService{repo: repo, sessions: sessions, now: time.Now}
}

// UHSPatch is a change of an UHS's name, active flag and address.
type UHSPatch struct {
	Name    Field[string]
	Active  Field[bool]
	Address AddressPatch
}

// List returns the UHS of the caller's session scope, or with all those of
// every scope (domain.PermissionUHSManage), ordered by name. activeOnly
// leaves out the inactive ones.
func (s *UHSService) List(ctx context.Context, all, activeOnly bool) ([]domain.UHS, error) {
	f := domain.UHSFilter{ActiveOnly: activeOnly}
	if all {
		if err := requirePermission(ctx, domain.PermissionUHSManage); err != nil {
			return nil, err
		}
	} else {
		f.Scope = domain.ScopeFilterFrom(ctx)
		// Without a session there is no scope to list.
		if f.Scope == "" {
			return []domain.UHS{}, nil
		}
	}
	list, err := s.repo.List(ctx, f)
	if err != nil {
		return nil, fmt.Errorf("listing UHS: %w", err)
	}
	if list == nil {
		list = []domain.UHS{}
	}
	return list, nil
}

// Get returns the UHS with the UUID id: one of the session scope's, or any
// with domain.PermissionUHSManage.
func (s *UHSService) Get(ctx context.Context, id string) (domain.UHS, error) {
	if err := requireID(id); err != nil {
		return domain.UHS{}, err
	}
	u, err := s.repo.Get(ctx, id)
	if err == nil && !domain.InScope(ctx, u.ScopeID) && !domain.PermissionsFrom(ctx).Has(domain.PermissionUHSManage) {
		err = fmt.Errorf("%w: UHS %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return domain.UHS{}, fmt.Errorf("loading UHS %q: %w", id, err)
	}
	return u, nil
}

// Create adds an UHS with its user function. scopeSet tells whether u.ScopeID
// was given (empty or domain.MissionScopeGlobal for Global); else the UHS is
// in the session's scope.
func (s *UHSService) Create(ctx context.Context, u domain.UHS, scopeSet bool) (domain.UHS, error) {
	if err := requirePermission(ctx, domain.PermissionUHSManage); err != nil {
		return domain.UHS{}, err
	}
	u = domain.UHS{
		Name: strings.TrimSpace(u.Name), Active: u.Active, ScopeID: strings.ToLower(strings.TrimSpace(u.ScopeID)),
		Address: trimAddress(u.Address),
	}
	if !scopeSet {
		u.ScopeID, _ = domain.ScopeFrom(ctx)
	}
	if u.ScopeID == domain.MissionScopeGlobal {
		u.ScopeID = ""
	}
	if u.ScopeID != "" && !validID(u.ScopeID) {
		return domain.UHS{}, fmt.Errorf("%w: scope %q does not exist", domain.ErrInvalidReference, u.ScopeID)
	}
	if err := validateUHS(u); err != nil {
		return domain.UHS{}, err
	}
	out, err := s.repo.Create(ctx, u)
	if err != nil {
		return domain.UHS{}, fmt.Errorf("creating UHS: %w", err)
	}
	return out, nil
}

// Update renames, (de)activates or moves the UHS id. Deactivating it ends
// the sessions of its function.
func (s *UHSService) Update(ctx context.Context, id string, p UHSPatch) (domain.UHS, error) {
	if err := requirePermission(ctx, domain.PermissionUHSManage); err != nil {
		return domain.UHS{}, err
	}
	if err := requireID(id); err != nil {
		return domain.UHS{}, err
	}
	out, err := s.repo.Update(ctx, id, func(u *domain.UHS) error {
		p.Name.apply(&u.Name)
		p.Active.apply(&u.Active)
		p.Address.apply(&u.Address)
		u.Name = strings.TrimSpace(u.Name)
		u.Address = trimAddress(u.Address)
		return validateUHS(*u)
	})
	if err != nil {
		return domain.UHS{}, fmt.Errorf("updating UHS %q: %w", id, err)
	}
	if !out.Active {
		if err := s.endSessions(ctx, out.FunctionID); err != nil {
			return domain.UHS{}, err
		}
	}
	return out, nil
}

// Delete soft-deletes the UHS id and its function, unless patients are in
// it (domain.ErrConflict).
func (s *UHSService) Delete(ctx context.Context, id string) error {
	if err := requirePermission(ctx, domain.PermissionUHSManage); err != nil {
		return err
	}
	if err := requireID(id); err != nil {
		return err
	}
	fn, err := s.repo.Delete(ctx, id)
	if err != nil {
		return fmt.Errorf("deleting UHS %q: %w", id, err)
	}
	return s.endSessions(ctx, fn)
}

func (s *UHSService) endSessions(ctx context.Context, functionID string) error {
	if functionID == "" || s.sessions == nil {
		return nil
	}
	if err := s.sessions.EndForFunction(ctx, functionID, domain.SessionFunctionRevoked, s.now()); err != nil {
		return fmt.Errorf("ending the sessions of the UHS function %q: %w", functionID, err)
	}
	return nil
}

func validateUHS(u domain.UHS) error {
	if err := checkNotBlank("name", u.Name); err != nil {
		return err
	}
	if err := checkMaxLen("name", u.Name, domain.MaxUHSNameLength); err != nil {
		return err
	}
	return checkCoordinates(u.Address.Coordinates)
}

// trimAddress trims the text fields of a.
func trimAddress(a domain.Address) domain.Address {
	for _, f := range []*string{&a.Street, &a.HouseNumber, &a.City, &a.District, &a.ObjectName} {
		*f = strings.TrimSpace(*f)
	}
	return a
}
