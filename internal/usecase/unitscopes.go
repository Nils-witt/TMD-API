package usecase

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"nilswitt.dev/tmd-api/internal/domain"
)

// maxUnitIDLength matches the CHECK constraints on unit IDs.
const maxUnitIDLength = 200

// UnitScopeService puts the units of the units server into mission scopes,
// one per unit; a unit without one is in the Global scope. Callers see the
// units of their session's scope with domain.PermissionUnitsView. With
// domain.PermissionUnitsManage they may see every unit and move any of them
// to another scope: putting units into scopes means seeing those outside
// one's own.
type UnitScopeService struct {
	repo UnitScopeRepository
	// units is nil without a units server: then any unit ID is accepted.
	units UnitLookup
}

// NewUnitScopeService creates a UnitScopeService. units may be nil.
func NewUnitScopeService(repo UnitScopeRepository, units UnitLookup) *UnitScopeService {
	return &UnitScopeService{repo: repo, units: units}
}

// List returns a page of the units' scopes, newest first, and the cursor of
// the next page (empty on the last one). Units in the Global scope are not
// listed. Without all only the rows of the session's scope are; all needs
// domain.PermissionUnitsManage.
func (s *UnitScopeService) List(ctx context.Context, p domain.Page, all bool) ([]domain.UnitScope, string, error) {
	perm := domain.PermissionUnitsView
	if all {
		perm = domain.PermissionUnitsManage
	}

	if err := requirePermission(ctx, perm); err != nil {
		return nil, "", err
	}

	page, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}

	list, err := s.repo.List(ctx, page)
	if err != nil {
		return nil, "", fmt.Errorf("listing unit scopes: %w", err)
	}

	list, next := pageOf(list, want, func(u domain.UnitScope) string { return u.ID })
	if all {
		return list, next, nil
	}
	// Filtered after paging, so the cursor stays valid; a page may be short.
	list = slices.DeleteFunc(list, func(u domain.UnitScope) bool { return !domain.InScope(ctx, u.ScopeID) })

	return list, next, nil
}

// Visible returns which units the caller of ctx may see holding the units
// permission perm: those of its session's scope and its sub scopes, or every unit for
// domain.PermissionUnitsManage (see UnitScopeService). Without perm it is
// domain.ErrForbidden.
func (s *UnitScopeService) Visible(ctx context.Context, perm string) (func(unitID string) bool, error) {
	if err := requirePermission(ctx, perm); err != nil {
		return nil, err
	}

	_, restricted := domain.ScopeFrom(ctx)
	if !restricted || perm == domain.PermissionUnitsManage {
		return func(string) bool { return true }, nil
	}

	scopes, err := s.repo.Scopes(ctx)
	if err != nil {
		return nil, fmt.Errorf("loading unit scopes: %w", err)
	}

	return func(unitID string) bool { return domain.InScope(ctx, scopes[unitID]) }, nil
}

// Set puts the unit unitID into the scope scopeID, or with an empty scopeID
// into the Global scope, and returns its row (the zero value for Global). It
// needs domain.PermissionUnitsManage.
func (s *UnitScopeService) Set(ctx context.Context, unitID, scopeID string) (domain.UnitScope, error) {
	if strings.TrimSpace(unitID) == "" || len(unitID) > maxUnitIDLength {
		return domain.UnitScope{}, fmt.Errorf("%w: invalid unit id %q", domain.ErrNotFound, unitID)
	}

	if err := checkRef("scope", scopeID); err != nil {
		return domain.UnitScope{}, err
	}

	// Any unit, whichever scope it and the session are in.
	if err := requirePermission(ctx, domain.PermissionUnitsManage); err != nil {
		return domain.UnitScope{}, err
	}

	if scopeID == "" {
		// Global already is no change.
		if err := s.repo.Clear(ctx, unitID); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return domain.UnitScope{}, fmt.Errorf("clearing scope of unit %q: %w", unitID, err)
		}

		return domain.UnitScope{}, nil
	}
	// Only checked when setting one: a unit the units server dropped can
	// still be moved to Global.
	if s.units != nil {
		if _, ok := s.units.Unit(unitID); !ok {
			return domain.UnitScope{}, fmt.Errorf("%w: unknown unit %q", domain.ErrNotFound, unitID)
		}
	}

	u, err := s.repo.Set(ctx, unitID, scopeID)
	if err != nil {
		return domain.UnitScope{}, fmt.Errorf("setting scope of unit %q: %w", unitID, err)
	}

	return u, nil
}
