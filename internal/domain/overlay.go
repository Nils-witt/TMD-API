package domain

// Overlay is a map of the tile server that the map widgets can draw over
// their basemap, as raster tiles of the map's current version. ID is the
// tile server's map UUID.
type Overlay struct {
	ID          string
	Name        string
	Description string
}

// OverlayBounds is the extent of an overlay's tiles: the lon/lat bounding
// box and the zoom levels tiles exist at.
type OverlayBounds struct {
	West, South, East, North float64
	MinZoom, MaxZoom         int
}

// MaxTileZoom is the highest zoom level a tile may be requested at.
const MaxTileZoom = 30

// TileCoord addresses a tile of an XYZ tile pyramid.
type TileCoord struct {
	Z, X, Y int
}

// Valid reports whether c lies within the pyramid: 0 <= Z <= MaxTileZoom
// and 0 <= X, Y < 2^Z.
func (c TileCoord) Valid() bool {
	if c.Z < 0 || c.Z > MaxTileZoom {
		return false
	}
	n := 1 << c.Z
	return c.X >= 0 && c.X < n && c.Y >= 0 && c.Y < n
}
