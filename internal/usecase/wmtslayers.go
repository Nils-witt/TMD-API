package usecase

import (
	"context"
	"fmt"
	"strings"

	"nilswitt.dev/tmd-api/internal/domain"
)

const (
	// maxWMTSText bounds the name, layer identifier, description and
	// attribution of a WMTS layer.
	maxWMTSText = 1024
	// maxWMTSURL bounds the URLs of a WMTS layer.
	maxWMTSURL = 2048
)

// WMTSLayerService manages the WMTS layers.
type WMTSLayerService struct {
	repo WMTSLayerRepository
}

// NewWMTSLayerService creates a WMTSLayerService.
func NewWMTSLayerService(repo WMTSLayerRepository) *WMTSLayerService {
	return &WMTSLayerService{repo: repo}
}

// WMTSLayerPatch is a change of a WMTS layer.
type WMTSLayerPatch struct {
	Name            Field[string]
	Description     Field[string]
	CapabilitiesURL Field[string]
	Layer           Field[string]
	TileURL         Field[string]
	TileSize        Field[int]
	MinZoom         Field[int]
	MaxZoom         Field[int]
	Bounds          Field[domain.GeoBounds]
	Attribution     Field[string]
}

func (p WMTSLayerPatch) apply(l *domain.WMTSLayer) {
	p.Name.apply(&l.Name)
	p.Description.apply(&l.Description)
	p.CapabilitiesURL.apply(&l.CapabilitiesURL)
	p.Layer.apply(&l.Layer)
	p.TileURL.apply(&l.TileURL)
	p.TileSize.apply(&l.TileSize)
	p.MinZoom.apply(&l.MinZoom)
	p.MaxZoom.apply(&l.MaxZoom)
	p.Bounds.apply(&l.Bounds)
	p.Attribution.apply(&l.Attribution)
	l.CapabilitiesURL = strings.TrimSpace(l.CapabilitiesURL)
	l.TileURL = strings.TrimSpace(l.TileURL)
}

// List returns a page of WMTS layers, newest first, and the cursor of the next
// page (empty on the last one).
func (s *WMTSLayerService) List(ctx context.Context, p domain.Page) ([]domain.WMTSLayer, string, error) {
	p, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}

	layers, err := s.repo.List(ctx, p)
	if err != nil {
		return nil, "", fmt.Errorf("listing WMTS layers: %w", err)
	}

	layers, next := pageOf(layers, want, func(l domain.WMTSLayer) string { return l.ID })

	return layers, next, nil
}

// Get returns the WMTS layer with the UUID id.
func (s *WMTSLayerService) Get(ctx context.Context, id string) (domain.WMTSLayer, error) {
	if err := requireID(id); err != nil {
		return domain.WMTSLayer{}, err
	}

	l, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.WMTSLayer{}, fmt.Errorf("loading WMTS layer %q: %w", id, err)
	}

	return l, nil
}

// Create adds the WMTS layer p describes.
func (s *WMTSLayerService) Create(ctx context.Context, p WMTSLayerPatch) (domain.WMTSLayer, error) {
	var l domain.WMTSLayer

	p.apply(&l)

	if err := validateWMTSLayer(l); err != nil {
		return domain.WMTSLayer{}, err
	}

	l, err := s.repo.Create(ctx, l)
	if err != nil {
		return domain.WMTSLayer{}, fmt.Errorf("creating WMTS layer: %w", err)
	}

	return l, nil
}

// Update changes the WMTS layer with the UUID id.
func (s *WMTSLayerService) Update(ctx context.Context, id string, p WMTSLayerPatch) (domain.WMTSLayer, error) {
	if err := requireID(id); err != nil {
		return domain.WMTSLayer{}, err
	}

	l, err := s.repo.Update(ctx, id, func(l *domain.WMTSLayer) error {
		p.apply(l)

		return validateWMTSLayer(*l)
	})
	if err != nil {
		return domain.WMTSLayer{}, fmt.Errorf("updating WMTS layer %q: %w", id, err)
	}

	return l, nil
}

// Delete soft-deletes the WMTS layer with the UUID id. Map defaults and
// screens naming it skip it.
func (s *WMTSLayerService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting WMTS layer %q: %w", id, err)
	}

	return nil
}

func validateWMTSLayer(l domain.WMTSLayer) error {
	for _, f := range []struct {
		name, value string
		optional    bool
	}{
		{name: "name", value: l.Name},
		{name: "layer", value: l.Layer},
		{name: "description", value: l.Description, optional: true},
		{name: "attribution", value: l.Attribution, optional: true},
	} {
		if !f.optional {
			if err := checkNotBlank(f.name, f.value); err != nil {
				return err
			}
		}

		if err := checkMaxLen(f.name, f.value, maxWMTSText); err != nil {
			return err
		}
	}

	for _, f := range []struct{ name, value string }{{"capabilities_url", l.CapabilitiesURL}, {"tile_url", l.TileURL}} {
		if err := checkMaxLen(f.name, f.value, maxWMTSURL); err != nil {
			return err
		}

		if !isHTTPSURL(f.value) {
			return fmt.Errorf("%w: %s must be an absolute https URL without credentials", domain.ErrInvalid, f.name)
		}
	}

	hasZoom := strings.Contains(l.TileURL, "{z}") || strings.Contains(l.TileURL, "{zz}")
	if !hasZoom || !strings.Contains(l.TileURL, "{x}") || !strings.Contains(l.TileURL, "{y}") {
		return fmt.Errorf("%w: tile_url must contain {z} or {zz}, {x} and {y}", domain.ErrInvalid)
	}

	return validateTileGrid(l)
}

func validateTileGrid(l domain.WMTSLayer) error {
	if l.TileSize != 256 && l.TileSize != 512 {
		return fmt.Errorf("%w: tile_size must be 256 or 512", domain.ErrInvalid)
	}

	if l.MinZoom < 0 || l.MinZoom > l.MaxZoom || l.MaxZoom > domain.MaxTileZoom {
		return fmt.Errorf("%w: min_zoom and max_zoom must be in order between 0 and %d", domain.ErrInvalid, domain.MaxTileZoom)
	}

	b := l.Bounds
	if b.West < -domain.MaxMapLongitude || b.West >= b.East || b.East > domain.MaxMapLongitude ||
		b.South < -domain.MaxMapLatitude || b.South >= b.North || b.North > domain.MaxMapLatitude {
		return fmt.Errorf("%w: bounds must be an area in degrees, west of east and south of north", domain.ErrInvalid)
	}

	return nil
}
