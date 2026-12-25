package domain

// MaxTileZoom is the highest zoom level a WMTS layer may have tiles for.
const MaxTileZoom = 24

// GeoBounds is an area in degrees that does not cross the antimeridian.
type GeoBounds struct {
	West  float64
	South float64
	East  float64
	North float64
}

// WMTSLayer is a layer of a public WMTS server that the SPA's maps offer as an
// overlay. The browser loads its tiles from TileURL, an absolute https
// template with {z} (or {zz}, the zoom level in two digits), {x} and {y} in Web
// Mercator. The SPA made it from the
// document at CapabilitiesURL, which the API never loads. Names are unique
// case-insensitively among the active layers.
type WMTSLayer struct {
	ID              string
	Name            string
	Description     string
	CapabilitiesURL string
	// Layer is the identifier of the layer in the capabilities.
	Layer   string
	TileURL string
	// TileSize is the edge length of a tile in pixels, 256 or 512.
	TileSize int
	MinZoom  int
	MaxZoom  int
	Bounds   GeoBounds
	// Attribution is plain text the maps show with the layer.
	Attribution string
	Meta
}
