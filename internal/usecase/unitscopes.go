package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// maxUnitIDLength matches the CHECK constraints on unit IDs.
const maxUnitIDLength = 200

// UnitScopeService puts the units of the units server into mission scopes,
// one per unit; a unit without one is in the Global scope. Every user may
// change them.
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
// listed.
func (s *UnitScopeService) List(ctx context.Context, p domain.Page) ([]domain.UnitScope, string, error) {
	page, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}
	list, err := s.repo.List(ctx, page)
	if err != nil {
		return nil, "", fmt.Errorf("listing unit scopes: %w", err)
	}
	list, next := pageOf(list, want, func(u domain.UnitScope) string { return u.ID })
	return list, next, nil
}

// Set puts the unit unitID into the scope scopeID, or with an empty scopeID
// into the Global scope, and returns its row (the zero value for Global).
func (s *UnitScopeService) Set(ctx context.Context, unitID, scopeID string) (domain.UnitScope, error) {
	if strings.TrimSpace(unitID) == "" || len(unitID) > maxUnitIDLength {
		return domain.UnitScope{}, fmt.Errorf("%w: invalid unit id %q", domain.ErrNotFound, unitID)
	}
	if err := checkRef("scope", scopeID); err != nil {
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
