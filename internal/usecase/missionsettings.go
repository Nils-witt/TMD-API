package usecase

import (
	"context"
	"fmt"
	"slices"

	"nilswitt.dev/tmd-api/internal/domain"
)

// MissionSettingsService manages the mission settings: readable by every
// caller, changed by admins (checked by the router).
type MissionSettingsService struct {
	repo MissionSettingsRepository
}

// NewMissionSettingsService creates a MissionSettingsService.
func NewMissionSettingsService(repo MissionSettingsRepository) *MissionSettingsService {
	return &MissionSettingsService{repo: repo}
}

// MissionSettingsPatch is a change of the mission settings.
type MissionSettingsPatch struct {
	RequiredFields Field[[]domain.MissionField]
}

// Get returns the mission settings; before the first change nothing is
// required.
func (s *MissionSettingsService) Get(ctx context.Context) (domain.MissionSettings, error) {
	m, err := s.repo.Get(ctx)
	if err != nil {
		return domain.MissionSettings{}, fmt.Errorf("loading mission settings: %w", err)
	}

	return m, nil
}

// Update changes the mission settings. Unknown fields are rejected; the rest
// is stored in the order of domain.MissionFields without duplicates.
func (s *MissionSettingsService) Update(ctx context.Context, p MissionSettingsPatch) (domain.MissionSettings, error) {
	for _, f := range p.RequiredFields.Value {
		if !f.Valid() {
			return domain.MissionSettings{}, fmt.Errorf("%w: required_fields: %q cannot be required", domain.ErrInvalid, f)
		}
	}

	m, err := s.repo.Update(ctx, func(m *domain.MissionSettings) error {
		if p.RequiredFields.Set {
			m.RequiredFields = slices.DeleteFunc(domain.MissionFields(), func(f domain.MissionField) bool {
				return !slices.Contains(p.RequiredFields.Value, f)
			})
		}

		return nil
	})
	if err != nil {
		return domain.MissionSettings{}, fmt.Errorf("updating mission settings: %w", err)
	}

	return m, nil
}
