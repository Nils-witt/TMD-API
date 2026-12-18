package domain

// MapSettings are the defaults every map of the SPA starts with, and the
// overlays the SPA proposes to download.
type MapSettings struct {
	// DefaultOverlays are the IDs of the overlays (tile server map UUIDs) switched on
	// by default, in the order the admin listed them, without duplicates.
	// IDs the tile server no longer has stay until changed; the SPA skips
	// them.
	DefaultOverlays []string
	// ProposedDownloads are the IDs of the overlays every client is asked to
	// download for offline use after choosing its user function, while it
	// lacks their current version; ordered and kept as DefaultOverlays.
	ProposedDownloads []string
	Meta
}
