package usecase

import (
	"context"
	"fmt"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/slicesx"
)

// TransportService handles transport requests: an UHS function asks for a
// patient in its UHS to be transported. The request creates an open mission
// of a mission type offered for it (domain.MissionType.TransportRequest), at
// the UHS's address and in its scope, linked to the patient. The UHS needs
// no mission permissions: it sees the mission through the patient (only
// while the patient is in its UHS) and may change only its destination.
type TransportService struct {
	repo     TransportRepository
	patients *PatientService
}

// NewTransportService creates a TransportService; patients decides which
// patients the caller sees and may change.
func NewTransportService(repo TransportRepository, patients *PatientService) *TransportService {
	return &TransportService{repo: repo, patients: patients}
}

// Request asks for the transport of the patient with the UUID id with a
// mission of the type typeID. Only an UHS session may, for an arrived
// patient in its UHS without an open request (else domain.ErrConflict).
func (s *TransportService) Request(ctx context.Context, id, typeID string) (domain.TransportRequest, error) {
	if err := s.patients.requireWrite(ctx, id); err != nil {
		return domain.TransportRequest{}, err
	}

	own := domain.SessionUHS(ctx)
	if own == "" {
		return domain.TransportRequest{}, fmt.Errorf("%w: only an UHS function can request a transport", domain.ErrForbidden)
	}

	if err := checkRequiredRef("mission_type", typeID); err != nil {
		return domain.TransportRequest{}, err
	}

	r, err := s.repo.Request(ctx, id, typeID, s.patients.writable(ctx),
		func(p domain.Patient, u domain.UHS, t domain.MissionType, open bool) (domain.Mission, string, error) {
			stay := p.CurrentStay()
			switch {
			case stay == nil || u.ID != own:
				return domain.Mission{}, "", fmt.Errorf("%w: patient %q", domain.ErrNotFound, p.ID)
			case stay.Inbound():
				return domain.Mission{}, "", fmt.Errorf("%w: the patient has not arrived yet", domain.ErrConflict)
			case !t.TransportRequest:
				return domain.Mission{}, "", fmt.Errorf("%w: mission type %q is not offered for transport requests",
					domain.ErrInvalidReference, t.ID)
			case open:
				return domain.Mission{}, "", fmt.Errorf("%w: the patient has an open transport request", domain.ErrConflict)
			}

			m := domain.Mission{
				OccurredEvent: t.Name, Status: domain.MissionOpen, TypeID: t.ID, ScopeID: u.ScopeID,
				Tags: domain.NormalizeTags([]string{domain.TransportTag, u.Name}), Address: u.Address,
			}
			if err := validateMission(m); err != nil {
				return domain.Mission{}, "", err
			}

			return m, "Transport requested by UHS " + u.Name, nil
		})
	if err != nil {
		return domain.TransportRequest{}, fmt.Errorf("requesting the transport of patient %q: %w", id, err)
	}

	return r, nil
}

// Latest returns the newest transport request of the patient with the UUID
// id (in an UHS session: of its UHS); domain.ErrNotFound without one.
func (s *TransportService) Latest(ctx context.Context, id string) (domain.TransportRequest, error) {
	if _, err := s.patients.Get(ctx, id); err != nil {
		return domain.TransportRequest{}, err
	}

	r, err := s.repo.Latest(ctx, id, domain.SessionUHS(ctx))
	if err != nil {
		return domain.TransportRequest{}, fmt.Errorf("loading the transport request of patient %q: %w", id, err)
	}

	return r, nil
}

// List returns the transport requests of the patient with the UUID id (in an
// UHS session: of its UHS), newest first.
func (s *TransportService) List(ctx context.Context, id string) ([]domain.TransportRequest, error) {
	if _, err := s.patients.Get(ctx, id); err != nil {
		return nil, err
	}

	requests, err := s.repo.List(ctx, id, domain.SessionUHS(ctx))
	if err != nil {
		return nil, fmt.Errorf("loading the transport requests of patient %q: %w", id, err)
	}

	return slicesx.NonNil(requests), nil
}

// UpdateDestination changes the destination of the transport request's
// mission missionID. The caller must be able to change the request's
// patient (an UHS session: only its own requests); a closed mission cannot
// change.
func (s *TransportService) UpdateDestination(ctx context.Context, missionID string, p AddressPatch) (domain.TransportRequest, error) {
	if err := requirePermission(ctx, domain.PermissionPatientsEdit); err != nil {
		return domain.TransportRequest{}, err
	}

	if err := requireID(missionID); err != nil {
		return domain.TransportRequest{}, err
	}

	writable := s.patients.writable(ctx)

	r, err := s.repo.UpdateDestination(ctx, missionID, func(r domain.TransportRequest, pt domain.Patient, dst *domain.Address) error {
		if err := writable(pt); err != nil {
			return fmt.Errorf("%w: transport request of mission %q", domain.ErrNotFound, missionID)
		}

		if own := domain.SessionUHS(ctx); own != "" && r.UHSID != own {
			return fmt.Errorf("%w: transport request of mission %q", domain.ErrNotFound, missionID)
		}

		if r.Mission.Status == domain.MissionClosed {
			return domain.ErrMissionClosed
		}

		p.apply(dst)
		*dst = trimAddress(*dst)

		return checkCoordinates(dst.Coordinates)
	})
	if err != nil {
		return domain.TransportRequest{}, fmt.Errorf("updating the destination of mission %q: %w", missionID, err)
	}

	return r, nil
}
