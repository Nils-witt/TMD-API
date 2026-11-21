package domain

// MapSettings are the defaults every map of the SPA starts with.
type MapSettings struct {
	// DefaultOverlays are the IDs of the overlays (tile server map UUIDs) switched on
	// by default, in the order the admin listed them, without duplicates.
	// IDs the tile server no longer has stay until changed; the SPA skips
	// them.
	DefaultOverlays []string
	Meta
}
