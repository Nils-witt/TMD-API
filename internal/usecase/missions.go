package usecase

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// MissionService manages missions.
type MissionService struct {
	repo MissionRepository
}

// NewMissionService creates a MissionService.
func NewMissionService(repo MissionRepository) *MissionService {
	return &MissionService{repo: repo}
}

// MissionPatch is a change of a mission. Tags replaces all tags; TagsAdd and
// TagsRemove are applied afterwards, a tag in both is kept (add wins).
type MissionPatch struct {
	OccurredEvent      Field[string]
	Status             Field[domain.MissionStatus]
	Tags               Field[[]string]
	TagsAdd            []string
	TagsRemove         []string
	TypeID             Field[string]
	AddressStreet      Field[string]
	AddressHouseNumber Field[string]
	AddressCity        Field[string]
	AddressDistrict    Field[string]
	AddressObjectName  Field[string]
	AddressCoordinates Field[*domain.Coordinates]
	Callee             Field[string]
	CalleePhone        Field[string]
}

// List returns a page of missions matching f, newest first, and the cursor of
// the next page (empty on the last one).
func (s *MissionService) List(ctx context.Context, f domain.MissionFilter) ([]domain.Mission, string, error) {
	page, want, err := normalizePage(f.Page)
	if err != nil {
		return nil, "", err
	}
	f.Page = page
	if f.Status != "" && !f.Status.Valid() {
		return nil, "", fmt.Errorf("%w: unknown status %q", ErrInvalidFilter, f.Status)
	}
	f.ClosedSince = time.Time{}
	if !f.IncludeClosed {
		f.ClosedSince = time.Now().Add(-domain.ClosedMissionRetention)
	}
	missions, err := s.repo.List(ctx, f)
	if err != nil {
		return nil, "", fmt.Errorf("listing missions: %w", err)
	}
	missions, next := pageOf(missions, want, func(m domain.Mission) string { return m.ID })
	return missions, next, nil
}

// Get returns the mission with the UUID id.
func (s *MissionService) Get(ctx context.Context, id string) (domain.Mission, error) {
	if err := requireID(id); err != nil {
		return domain.Mission{}, err
	}
	m, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.Mission{}, fmt.Errorf("loading mission %q: %w", id, err)
	}
	return m, nil
}

// Create adds a mission. It always starts as draft.
func (s *MissionService) Create(ctx context.Context, m domain.Mission) (domain.Mission, error) {
	m.ID, m.TypeGroupID, m.Meta = "", "", domain.Meta{}
	m.Status = domain.MissionDraft
	m.Tags = domain.NormalizeTags(m.Tags)
	if err := validateMission(m); err != nil {
		return domain.Mission{}, err
	}
	m, err := s.repo.Create(ctx, m)
	if err != nil {
		return domain.Mission{}, fmt.Errorf("creating mission: %w", err)
	}
	return m, nil
}

// Update changes the mission with the UUID id. A closed mission cannot be
// changed, and a mission that left draft cannot return to it.
func (s *MissionService) Update(ctx context.Context, id string, p MissionPatch) (domain.Mission, error) {
	if err := requireID(id); err != nil {
		return domain.Mission{}, err
	}
	m, err := s.repo.Update(ctx, id, func(m *domain.Mission) error {
		if err := requireOpen(*m); err != nil {
			return err
		}
		if p.Status.Set {
			if err := domain.CheckStatusChange(m.Status, p.Status.Value); err != nil {
				return err
			}
			m.Status = p.Status.Value
		}
		p.OccurredEvent.apply(&m.OccurredEvent)
		p.Tags.apply(&m.Tags)
		m.Tags = domain.ApplyTagChanges(m.Tags, p.TagsAdd, p.TagsRemove)
		p.TypeID.apply(&m.TypeID)
		p.AddressStreet.apply(&m.Address.Street)
		p.AddressHouseNumber.apply(&m.Address.HouseNumber)
		p.AddressCity.apply(&m.Address.City)
		p.AddressDistrict.apply(&m.Address.District)
		p.AddressObjectName.apply(&m.Address.ObjectName)
		p.AddressCoordinates.apply(&m.Address.Coordinates)
		p.Callee.apply(&m.Callee)
		p.CalleePhone.apply(&m.CalleePhone)
		return validateMission(*m)
	})
	if err != nil {
		return domain.Mission{}, fmt.Errorf("updating mission %q: %w", id, err)
	}
	return m, nil
}

// Delete soft-deletes the mission with the UUID id. Only draft missions can
// be deleted; their log entries, files and tasks become invisible with them.
func (s *MissionService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}
	err := s.repo.Delete(ctx, id, func(m domain.Mission) error {
		if m.Status != domain.MissionDraft {
			return fmt.Errorf("%w: only draft missions can be deleted", domain.ErrConflict)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("deleting mission %q: %w", id, err)
	}
	return nil
}

func validateMission(m domain.Mission) error {
	if err := checkNotBlank("occurred_event", m.OccurredEvent); err != nil {
		return err
	}
	if !m.Status.Valid() {
		return fmt.Errorf("%w: unknown status %q", domain.ErrInvalid, m.Status)
	}
	for _, t := range m.Tags {
		if err := checkNotBlank("tag", t); err != nil {
			return err
		}
	}
	if err := checkRef("mission_type", m.TypeID); err != nil {
		return err
	}
	if c := m.Address.Coordinates; c != nil {
		if math.IsNaN(c.Lat) || math.IsNaN(c.Lon) || c.Lat < -90 || c.Lat > 90 || c.Lon < -180 || c.Lon > 180 {
			return fmt.Errorf("%w: coordinates out of range", domain.ErrInvalid)
		}
	}
	return nil
}
