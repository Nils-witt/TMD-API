package usecase

import (
	"context"
	"errors"
	"fmt"

	"nilswitt.dev/tmd-api/internal/domain"
)

// UnitLookup finds the units of the units server (see UnitFeed).
type UnitLookup interface {
	Unit(id string) (domain.Unit, bool)
}

// MissionUnitService assigns units to missions, at most one mission per
// unit at a time. The assignments of missions closed long ago need
// domain.PermissionMissionsHistoryView (else domain.ErrForbidden).
type MissionUnitService struct {
	repo     MissionUnitRepository
	missions MissionRepository
	// units is nil without a units server: nothing can be assigned.
	units UnitLookup
	// scopes, if set, limits assigning to the units of the caller's session
	// scope.
	scopes UnitScopeRepository
}

// SetUnitScopes makes Assign accept only units in the caller's session
// scope, as listed by scopes.
func (s *MissionUnitService) SetUnitScopes(scopes UnitScopeRepository) {
	s.scopes = scopes
}

// NewMissionUnitService creates a MissionUnitService. units may be nil.
func NewMissionUnitService(repo MissionUnitRepository, missions MissionRepository, units UnitLookup) *MissionUnitService {
	return &MissionUnitService{repo: repo, missions: missions, units: units}
}

// List returns a page of a mission's assignments (released ones included),
// or with f.Active of every current assignment, newest first, and the cursor
// of the next page (empty on the last one).
func (s *MissionUnitService) List(ctx context.Context, f domain.MissionUnitFilter) ([]domain.MissionUnit, string, error) {
	page, want, err := normalizePage(f.Page)
	if err != nil {
		return nil, "", err
	}

	f.Page = page
	if err := s.authorizeList(ctx, f); err != nil {
		return nil, "", err
	}

	list, err := s.repo.List(ctx, f)
	if err != nil {
		return nil, "", fmt.Errorf("listing mission units: %w", err)
	}

	list, next := pageOf(list, want, func(u domain.MissionUnit) string { return u.ID })
	if f.MissionID == "" {
		// Every current assignment: only those of readable missions, filtered
		// after paging so the cursor stays valid.
		if list, err = s.filterReadable(ctx, list); err != nil {
			return nil, "", err
		}
	}

	return list, next, nil
}

// authorizeList checks the filter of a list: a mission the caller may
// access, or every active assignment with domain.PermissionMissionsView.
func (s *MissionUnitService) authorizeList(ctx context.Context, f domain.MissionUnitFilter) error {
	switch {
	case f.MissionID != "":
		if !validID(f.MissionID) {
			return fmt.Errorf("%w: mission is not a UUID", ErrInvalidFilter)
		}

		return loadAccessibleMission(ctx, s.missions, f.MissionID)
	case !f.Active:
		return fmt.Errorf("%w: mission or active is required", ErrInvalidFilter)
	default:
		return requirePermission(ctx, domain.PermissionMissionsView)
	}
}

// filterReadable returns the assignments of list whose mission the caller
// may read, in place.
func (s *MissionUnitService) filterReadable(ctx context.Context, list []domain.MissionUnit) ([]domain.MissionUnit, error) {
	readable := map[string]bool{}

	out := list[:0]
	for _, u := range list {
		ok, seen := readable[u.MissionID]
		if !seen {
			var err error
			if ok, err = s.missionReadable(ctx, u.MissionID); err != nil {
				return nil, err
			}

			readable[u.MissionID] = ok
		}

		if ok {
			out = append(out, u)
		}
	}

	return out, nil
}

// missionReadable reports whether the caller may read the mission id; a
// mission gone or forbidden is not, any other error is returned.
func (s *MissionUnitService) missionReadable(ctx context.Context, id string) (bool, error) {
	_, err := loadReadableMission(ctx, s.missions, id)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, domain.ErrNotFound), errors.Is(err, domain.ErrForbidden):
		return false, nil
	default:
		return false, err
	}
}

// Get returns the assignment with the UUID id.
func (s *MissionUnitService) Get(ctx context.Context, id string) (domain.MissionUnit, error) {
	if err := requireID(id); err != nil {
		return domain.MissionUnit{}, err
	}

	u, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.MissionUnit{}, fmt.Errorf("loading mission unit %q: %w", id, err)
	}

	if err := loadAccessibleMission(ctx, s.missions, u.MissionID); err != nil {
		return domain.MissionUnit{}, err
	}

	return u, nil
}

// Assign assigns the unit unitID of the units server to an open (not
// closed) mission. A unit on a mission, this one or another, must be
// released first (domain.ErrConflict).
func (s *MissionUnitService) Assign(ctx context.Context, missionID, unitID string) (domain.MissionUnit, error) {
	return s.assign(ctx, missionID, unitID, domain.MissionUnit{})
}

// AssignAao assigns like Assign and marks the assignment as made through
// the AAO, standing in for the unit type substituteFor (empty when the unit
// fills its own type).
func (s *MissionUnitService) AssignAao(ctx context.Context, missionID, unitID, substituteFor string) (domain.MissionUnit, error) {
	if err := checkRef("substitute_for", substituteFor); err != nil {
		return domain.MissionUnit{}, err
	}

	return s.assign(ctx, missionID, unitID, domain.MissionUnit{AaoAssigned: true, AaoSubstitutes: substituteFor})
}

// assign assigns the unit with the AAO marks of mark.
func (s *MissionUnitService) assign(ctx context.Context, missionID, unitID string, mark domain.MissionUnit) (domain.MissionUnit, error) {
	if err := checkRequiredRef("mission", missionID); err != nil {
		return domain.MissionUnit{}, err
	}

	if unitID == "" {
		return domain.MissionUnit{}, fmt.Errorf("%w: unit_id is required", domain.ErrInvalid)
	}

	if s.units == nil {
		return domain.MissionUnit{}, fmt.Errorf("%w: no units server is configured", domain.ErrInvalid)
	}

	unit, ok := s.units.Unit(unitID)
	if !ok {
		return domain.MissionUnit{}, fmt.Errorf("%w: unknown unit %q", domain.ErrInvalidReference, unitID)
	}

	if err := s.requireUnitInScope(ctx, unit.ID); err != nil {
		return domain.MissionUnit{}, err
	}
	// The unique index decides; this only names the other mission.
	if err := s.checkFree(ctx, unit); err != nil {
		return domain.MissionUnit{}, err
	}

	mu, err := s.repo.Create(ctx, domain.MissionUnit{
		MissionID: missionID, UnitID: unit.ID, UnitName: unit.Name, UnitCallSign: unit.CallSign,
		UnitFunction: unit.Function, AaoAssigned: mark.AaoAssigned, AaoSubstitutes: mark.AaoSubstitutes,
	}, openAndAccessible(ctx))
	if err != nil {
		return domain.MissionUnit{}, fmt.Errorf("assigning unit %q: %w", unitID, err)
	}

	return mu, nil
}

// requireUnitInScope fails with domain.ErrInvalidReference unless the unit
// is in the caller's session scope or one of its sub scopes.
func (s *MissionUnitService) requireUnitInScope(ctx context.Context, unitID string) error {
	_, restricted := domain.ScopeFrom(ctx)
	if !restricted || s.scopes == nil {
		return nil
	}

	scopes, err := s.scopes.Scopes(ctx)
	if err != nil {
		return fmt.Errorf("loading unit scopes: %w", err)
	}

	if !domain.InScope(ctx, scopes[unitID]) {
		return fmt.Errorf("%w: unit %q is not in your scope", domain.ErrInvalidReference, unitID)
	}

	return nil
}

func (s *MissionUnitService) checkFree(ctx context.Context, unit domain.Unit) error {
	cur, err := s.repo.ActiveForUnit(ctx, unit.ID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("checking unit %q: %w", unit.ID, err)
	}

	label := unit.CallSign
	if label == "" {
		label = unit.Name
	}
	// The other mission is named only if the caller may read it.
	m, err := loadReadableMission(ctx, s.missions, cur.MissionID)
	if err != nil {
		return fmt.Errorf("%w: unit %s is assigned to another mission", domain.ErrConflict, label)
	}

	return fmt.Errorf("%w: unit %s is assigned to mission %q", domain.ErrConflict, label, m.OccurredEvent)
}

// Release ends the assignment with the UUID id, by the caller.
func (s *MissionUnitService) Release(ctx context.Context, id string) (domain.MissionUnit, error) {
	if err := requireID(id); err != nil {
		return domain.MissionUnit{}, err
	}

	actor, err := actorOf(ctx)
	if err != nil {
		return domain.MissionUnit{}, err
	}

	u, err := s.repo.Release(ctx, id, actor, openAndAccessible(ctx))
	if err != nil {
		return domain.MissionUnit{}, fmt.Errorf("releasing mission unit %q: %w", id, err)
	}

	return u, nil
}

// ReleaseUnit ends the current assignment of the unit with the units
// server's ID unitID, by the caller. A unit on no mission is
// domain.ErrNotFound.
func (s *MissionUnitService) ReleaseUnit(ctx context.Context, unitID string) (domain.MissionUnit, error) {
	if unitID == "" {
		return domain.MissionUnit{}, fmt.Errorf("%w: unit_id is required", domain.ErrInvalid)
	}

	cur, err := s.repo.ActiveForUnit(ctx, unitID)
	if err != nil {
		return domain.MissionUnit{}, fmt.Errorf("unit %q is not assigned to a mission: %w", unitID, err)
	}

	return s.Release(ctx, cur.ID)
}
