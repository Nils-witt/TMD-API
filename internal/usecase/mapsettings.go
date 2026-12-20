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

// ScopeMapSettingsService manages the map defaults of the caller's session
// scope. Every session reads them; setting them needs
// domain.PermissionMapsScopeOverlays.
type ScopeMapSettingsService struct {
	repo     ScopeMapSettingsRepository
	settings MapSettingsRepository
}

// NewScopeMapSettingsService creates a ScopeMapSettingsService; settings
// gives the global defaults of the Global scope.
func NewScopeMapSettingsService(repo ScopeMapSettingsRepository, settings MapSettingsRepository) *ScopeMapSettingsService {
	return &ScopeMapSettingsService{repo: repo, settings: settings}
}

// Get returns the map defaults of the session's scope.
func (s *ScopeMapSettingsService) Get(ctx context.Context) (domain.ScopeMapSettings, error) {
	scope, ok := domain.ScopeFrom(ctx)
	if !ok {
		return domain.ScopeMapSettings{}, fmt.Errorf("%w: the map defaults are the session scope's: %w", domain.ErrForbidden, domain.ErrSessionRequired)
	}

	if scope == "" {
		return s.global(ctx)
	}

	m, err := s.repo.Get(ctx, scope)
	if err != nil {
		return domain.ScopeMapSettings{}, fmt.Errorf("loading the scope's map settings: %w", err)
	}

	return m, nil
}

// Set makes overlays the default overlays of the session's scope, trimmed
// and deduplicated as the map settings' are.
func (s *ScopeMapSettingsService) Set(ctx context.Context, overlays []string) (domain.ScopeMapSettings, error) {
	scope, err := s.editableScope(ctx)
	if err != nil {
		return domain.ScopeMapSettings{}, err
	}

	ids, err := normalizeOverlayIDs("default_overlays", overlays)
	if err != nil {
		return domain.ScopeMapSettings{}, err
	}

	m, err := s.repo.Set(ctx, scope, ids)
	if err != nil {
		return domain.ScopeMapSettings{}, fmt.Errorf("setting the scope's map settings: %w", err)
	}

	return m, nil
}

// Clear lets the session's scope inherit its default overlays again.
func (s *ScopeMapSettingsService) Clear(ctx context.Context) (domain.ScopeMapSettings, error) {
	scope, err := s.editableScope(ctx)
	if err != nil {
		return domain.ScopeMapSettings{}, err
	}

	m, err := s.repo.Clear(ctx, scope)
	if err != nil {
		return domain.ScopeMapSettings{}, fmt.Errorf("clearing the scope's map settings: %w", err)
	}

	return m, nil
}

// editableScope returns the session's scope after checking the permission.
// Global's defaults are the map settings, which maps.manage changes.
func (s *ScopeMapSettingsService) editableScope(ctx context.Context) (string, error) {
	if err := requirePermission(ctx, domain.PermissionMapsScopeOverlays); err != nil {
		return "", err
	}

	scope, ok := domain.ScopeFrom(ctx)
	if !ok {
		return "", fmt.Errorf("%w: the map defaults are the session scope's: %w", domain.ErrForbidden, domain.ErrSessionRequired)
	}

	if scope == "" {
		return "", fmt.Errorf("%w: the Global scope's default overlays are the map settings (%s)", domain.ErrInvalid, domain.PermissionMapsManage)
	}

	return scope, nil
}

func (s *ScopeMapSettingsService) global(ctx context.Context) (domain.ScopeMapSettings, error) {
	m, err := s.settings.Get(ctx)
	if err != nil {
		return domain.ScopeMapSettings{}, fmt.Errorf("loading map settings: %w", err)
	}

	return domain.ScopeMapSettings{EffectiveDefaultOverlays: m.DefaultOverlays, Source: domain.ScopeMapSourceGlobal}, nil
}
