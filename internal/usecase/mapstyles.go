package usecase

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"nilswitt.dev/tmd-api/internal/domain"
)

// maxMapStyleURL bounds a style URL.
const maxMapStyleURL = 2048

// MapStyleService manages the map styles.
type MapStyleService struct {
	repo MapStyleRepository
}

// NewMapStyleService creates a MapStyleService.
func NewMapStyleService(repo MapStyleRepository) *MapStyleService {
	return &MapStyleService{repo: repo}
}

// MapStylePatch is a change of a map style.
type MapStylePatch struct {
	Name      Field[string]
	URL       Field[string]
	IsDefault Field[bool]
}

// List returns a page of map styles, newest first, and the cursor of the next
// page (empty on the last one).
func (s *MapStyleService) List(ctx context.Context, p domain.Page) ([]domain.MapStyle, string, error) {
	p, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}

	styles, err := s.repo.List(ctx, p)
	if err != nil {
		return nil, "", fmt.Errorf("listing map styles: %w", err)
	}

	styles, next := pageOf(styles, want, func(st domain.MapStyle) string { return st.ID })

	return styles, next, nil
}

// Get returns the map style with the UUID id.
func (s *MapStyleService) Get(ctx context.Context, id string) (domain.MapStyle, error) {
	if err := requireID(id); err != nil {
		return domain.MapStyle{}, err
	}

	st, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.MapStyle{}, fmt.Errorf("loading map style %q: %w", id, err)
	}

	return st, nil
}

// Create adds a map style. A new default replaces the previous one.
func (s *MapStyleService) Create(ctx context.Context, st domain.MapStyle) (domain.MapStyle, error) {
	st = domain.MapStyle{Name: st.Name, URL: strings.TrimSpace(st.URL), IsDefault: st.IsDefault}
	if err := validateMapStyle(st); err != nil {
		return domain.MapStyle{}, err
	}

	st, err := s.repo.Create(ctx, st)
	if err != nil {
		return domain.MapStyle{}, fmt.Errorf("creating map style: %w", err)
	}

	return st, nil
}

// Update changes the map style with the UUID id. Making it the default
// replaces the previous one.
//
//nolint:dupl // the same update flow as UnitTypeService.Update, for another entity
func (s *MapStyleService) Update(ctx context.Context, id string, p MapStylePatch) (domain.MapStyle, error) {
	if err := requireID(id); err != nil {
		return domain.MapStyle{}, err
	}

	st, err := s.repo.Update(ctx, id, func(st *domain.MapStyle) error {
		p.Name.apply(&st.Name)
		p.URL.apply(&st.URL)
		p.IsDefault.apply(&st.IsDefault)
		st.URL = strings.TrimSpace(st.URL)

		return validateMapStyle(*st)
	})
	if err != nil {
		return domain.MapStyle{}, fmt.Errorf("updating map style %q: %w", id, err)
	}

	return st, nil
}

// Delete soft-deletes the map style with the UUID id. Map widgets naming it
// fall back to the default.
func (s *MapStyleService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting map style %q: %w", id, err)
	}

	return nil
}

func validateMapStyle(st domain.MapStyle) error {
	if err := checkNotBlank("name", st.Name); err != nil {
		return err
	}

	if err := checkMaxLen("url", st.URL, maxMapStyleURL); err != nil {
		return err
	}

	if !isHTTPSURL(st.URL) {
		return fmt.Errorf("%w: url must be an absolute https URL", domain.ErrInvalid)
	}

	return nil
}

// isHTTPSURL reports whether raw is an absolute https URL with a host and
// without credentials, which the browser would otherwise send along.
func isHTTPSURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}
