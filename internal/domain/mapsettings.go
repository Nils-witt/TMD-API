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

// Where a scope's default overlays or default view come from.
const (
	// ScopeMapSourceScope: the scope sets them itself.
	ScopeMapSourceScope = "scope"
	// ScopeMapSourceParent: a parent scope sets them (SourceScopeID or
	// ViewSourceScopeID).
	ScopeMapSourceParent = "parent"
	// ScopeMapSourceGlobal: no scope up the tree sets the overlays; the map
	// settings' DefaultOverlays apply.
	ScopeMapSourceGlobal = "global"
	// ScopeMapSourceNone: no scope up the tree sets a view; each map starts
	// at its own.
	ScopeMapSourceNone = "none"
)

// The bounds of a MapView, those of the SPA's maps.
const (
	MaxMapLatitude  = 90.0
	MaxMapLongitude = 180.0
	MaxMapZoom      = 22.0
)

// MapView is where a map starts: its center and zoom.
type MapView struct {
	Latitude  float64
	Longitude float64
	Zoom      float64
}

// ScopeMapDefaults are what a scope sets itself. A nil field is inherited
// from its parent scope; an empty DefaultOverlays is "no overlays".
type ScopeMapDefaults struct {
	DefaultOverlays []string
	DefaultView     *MapView
}

// IsZero reports whether the scope sets nothing itself.
func (d ScopeMapDefaults) IsZero() bool {
	return d.DefaultOverlays == nil && d.DefaultView == nil
}

// ScopeMapSettings are the map defaults of a mission scope, set by functions
// holding PermissionMapsScopeOverlays while working in it. Overlays and view
// are inherited each on its own.
type ScopeMapSettings struct {
	// ScopeID is empty for Global, which has no settings of its own.
	ScopeID string
	// Own reports whether the scope sets anything itself; Meta is that
	// row's.
	Own bool
	// ScopeMapDefaults are the scope's own, zero unless Own.
	ScopeMapDefaults
	// EffectiveDefaultOverlays are the overlays the scope's maps start with:
	// its own, else its nearest parent's, else the map settings'.
	EffectiveDefaultOverlays []string
	// Source is where the overlays come from: ScopeMapSourceScope, Parent
	// or Global.
	Source string
	// SourceScopeID names the scope whose overlays apply, empty for
	// ScopeMapSourceGlobal.
	SourceScopeID string
	// EffectiveDefaultView is the view the scope's maps start at: its own,
	// else its nearest parent's; nil without one.
	EffectiveDefaultView *MapView
	// ViewSource is where the view comes from: ScopeMapSourceScope, Parent
	// or None.
	ViewSource string
	// ViewSourceScopeID names the scope whose view applies, empty for
	// ScopeMapSourceNone.
	ViewSourceScopeID string
	Meta
}
