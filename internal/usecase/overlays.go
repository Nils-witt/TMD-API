package usecase

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

var (
	// ErrOverlaysUnavailable is returned when the tile server cannot be
	// reached or answers with an error.
	ErrOverlaysUnavailable = errors.New("the tile server is unavailable")
	// ErrOverlayNotFound is returned for an overlay, or a tile of one, the
	// tile server does not have.
	ErrOverlayNotFound = errors.New("overlay not found")
	// ErrInvalidTile is returned for tile coordinates outside the pyramid.
	ErrInvalidTile = errors.New("invalid tile coordinates")
)

// TileConditions are the validators of a tile the client already holds,
// from its If-None-Match and If-Modified-Since headers; empty without one.
type TileConditions struct {
	IfNoneMatch     string
	IfModifiedSince string
}

// Tile is a tile image as the tile server answers it. Without NotModified
// the caller must close Body; with it, Body is nil and the client's copy
// is still current.
type Tile struct {
	Body         io.ReadCloser
	ContentType  string
	ETag         string
	LastModified string
	CacheControl string
	NotModified  bool
}

// OverlaySource is the port of a tile server providing the overlays. It
// answers ErrOverlayNotFound for a map or tile it does not have.
type OverlaySource interface {
	// List lists the maps the server offers.
	List(ctx context.Context) ([]domain.Overlay, error)
	// Bounds returns the extent of a map's current version.
	Bounds(ctx context.Context, id string) (domain.OverlayBounds, error)
	// Tile fetches a tile of a map's current version, conditional on cond.
	Tile(ctx context.Context, id string, c domain.TileCoord, cond TileConditions) (Tile, error)
}

// OverlayService provides the overlays of a tile server to the map
// widgets.
type OverlayService struct {
	src OverlaySource
}

// NewOverlayService returns a service providing the overlays of src.
func NewOverlayService(src OverlaySource) *OverlayService {
	return &OverlayService{src: src}
}

// List lists the overlays sorted by name, ignoring case.
func (s *OverlayService) List(ctx context.Context) ([]domain.Overlay, error) {
	list, err := s.src.List(ctx)
	if err != nil {
		return nil, overlayError(err)
	}
	slices.SortStableFunc(list, func(a, b domain.Overlay) int {
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return list, nil
}

// Bounds returns the extent of the overlay with the UUID id.
func (s *OverlayService) Bounds(ctx context.Context, id string) (domain.OverlayBounds, error) {
	if !validID(id) {
		return domain.OverlayBounds{}, ErrOverlayNotFound
	}
	b, err := s.src.Bounds(ctx, id)
	if err != nil {
		return domain.OverlayBounds{}, overlayError(err)
	}
	return b, nil
}

// Tile fetches a tile of the overlay with the UUID id; ErrInvalidTile for
// coordinates outside the pyramid.
func (s *OverlayService) Tile(ctx context.Context, id string, c domain.TileCoord, cond TileConditions) (Tile, error) {
	if !validID(id) {
		return Tile{}, ErrOverlayNotFound
	}
	if !c.Valid() {
		return Tile{}, ErrInvalidTile
	}
	t, err := s.src.Tile(ctx, id, c, cond)
	if err != nil {
		return Tile{}, overlayError(err)
	}
	return t, nil
}

// overlayError marks err as ErrOverlaysUnavailable, unless it is
// ErrOverlayNotFound or the caller went away.
func overlayError(err error) error {
	if errors.Is(err, ErrOverlayNotFound) || errors.Is(err, context.Canceled) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrOverlaysUnavailable, err)
}
