package usecase

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"nilswitt.dev/tmd-api/internal/domain"
)

const (
	// maxOverlayList bounds each list of overlays.
	maxOverlayList = 64
	// maxOverlayID bounds an overlay ID.
	maxOverlayID = 256
)

// MapSettingsService manages the map defaults.
type MapSettingsService struct {
	repo MapSettingsRepository
}

// NewMapSettingsService creates a MapSettingsService.
func NewMapSettingsService(repo MapSettingsRepository) *MapSettingsService {
	return &MapSettingsService{repo: repo}
}

// MapSettingsPatch is a change of the map settings.
type MapSettingsPatch struct {
	DefaultOverlays   Field[[]string]
	ProposedDownloads Field[[]string]
}

// Get returns the map settings, the zero value before the first change.
func (s *MapSettingsService) Get(ctx context.Context) (domain.MapSettings, error) {
	m, err := s.repo.Get(ctx)
	if err != nil {
		return domain.MapSettings{}, fmt.Errorf("loading map settings: %w", err)
	}

	return m, nil
}

// Update changes the map settings. Overlay IDs are trimmed and
// deduplicated, keeping the first occurrence. The overlays are not checked
// against the tile server, which may be unreachable.
func (s *MapSettingsService) Update(ctx context.Context, p MapSettingsPatch) (domain.MapSettings, error) {
	m, err := s.repo.Update(ctx, func(m *domain.MapSettings) error {
		if p.DefaultOverlays.Set {
			ids, err := normalizeOverlayIDs("default_overlays", p.DefaultOverlays.Value)
			if err != nil {
				return err
			}

			m.DefaultOverlays = ids
		}

		if p.ProposedDownloads.Set {
			ids, err := normalizeOverlayIDs("proposed_downloads", p.ProposedDownloads.Value)
			if err != nil {
				return err
			}

			m.ProposedDownloads = ids
		}

		return nil
	})
	if err != nil {
		return domain.MapSettings{}, fmt.Errorf("updating map settings: %w", err)
	}

	return m, nil
}

func normalizeOverlayIDs(name string, ids []string) ([]string, error) {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, fmt.Errorf("%w: %s must not contain blank IDs", domain.ErrInvalid, name)
		}

		if err := checkMaxLen(name, id, maxOverlayID); err != nil {
			return nil, err
		}

		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}

	if len(out) > maxOverlayList {
		return nil, fmt.Errorf("%w: %s may list at most %d overlays", domain.ErrInvalid, name, maxOverlayList)
	}

	return out, nil
}
