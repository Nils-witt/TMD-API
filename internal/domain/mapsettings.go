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

// Where the default overlays of a scope come from.
const (
	// ScopeMapSourceScope: the scope sets them itself.
	ScopeMapSourceScope = "scope"
	// ScopeMapSourceParent: a parent scope sets them (SourceScopeID).
	ScopeMapSourceParent = "parent"
	// ScopeMapSourceGlobal: no scope up the tree sets them; the map
	// settings' DefaultOverlays apply.
	ScopeMapSourceGlobal = "global"
)

// ScopeMapSettings are the map defaults of a mission scope, set by functions
// holding PermissionMapsScopeOverlays while working in it.
type ScopeMapSettings struct {
	// ScopeID is empty for Global, which has no settings of its own.
	ScopeID string
	// Own reports whether the scope sets DefaultOverlays itself; Meta is
	// that row's.
	Own bool
	// DefaultOverlays are the scope's own, nil unless Own.
	DefaultOverlays []string
	// EffectiveDefaultOverlays are the overlays the scope's maps start with:
	// its own, else its nearest parent's, else the map settings'.
	EffectiveDefaultOverlays []string
	// Source is one of the ScopeMapSource constants.
	Source string
	// SourceScopeID names the scope whose overlays apply, empty for
	// ScopeMapSourceGlobal.
	SourceScopeID string
	Meta
}
