package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// UnitLookup finds the units of the units server (see UnitFeed).
type UnitLookup interface {
	Unit(id string) (domain.Unit, bool)
}

// MissionUnitService assigns units to missions, at most one mission per
// unit at a time. The assignments of missions closed long ago need
// domain.PermissionMissionsClosedView (else domain.ErrForbidden).
type MissionUnitService struct {
	repo     MissionUnitRepository
	missions MissionRepository
	// units is nil without a units server: nothing can be assigned.
	units UnitLookup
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
	switch {
	case f.MissionID != "":
		if !validID(f.MissionID) {
			return nil, "", fmt.Errorf("%w: mission is not a UUID", ErrInvalidFilter)
		}
		if err := loadAccessibleMission(ctx, s.missions, f.MissionID); err != nil {
			return nil, "", err
		}
	case !f.Active:
		return nil, "", fmt.Errorf("%w: mission or active is required", ErrInvalidFilter)
	}
	list, err := s.repo.List(ctx, f)
	if err != nil {
		return nil, "", fmt.Errorf("listing mission units: %w", err)
	}
	list, next := pageOf(list, want, func(u domain.MissionUnit) string { return u.ID })
	return list, next, nil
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
	// The unique index decides; this only names the other mission.
	if err := s.checkFree(ctx, unit); err != nil {
		return domain.MissionUnit{}, err
	}
	mu, err := s.repo.Create(ctx, domain.MissionUnit{
		MissionID: missionID, UnitID: unit.ID, UnitName: unit.Name, UnitCallSign: unit.CallSign,
		UnitFunction: unit.Function,
	}, openAndAccessible(ctx))
	if err != nil {
		return domain.MissionUnit{}, fmt.Errorf("assigning unit %q: %w", unitID, err)
	}
	return mu, nil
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
	m, err := s.missions.Get(ctx, cur.MissionID)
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
