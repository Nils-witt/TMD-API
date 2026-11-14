package domain

import "slices"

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

// OverlayAccess grants callers besides the admin group access to an
// overlay. An overlay without one is seen by the admin group only.
type OverlayAccess struct {
	// OverlayID is the overlay's (tile server map) UUID.
	OverlayID string
	// Everyone grants every caller access; Users and Groups are kept but
	// not needed then.
	Everyone bool
	// Users (users.id) and Groups (group names as in Principal.Groups) may
	// see the overlay.
	Users  []string
	Groups []string
	Meta
}

// OverlayViewer is the caller drawing overlays.
type OverlayViewer struct {
	// UserID is the caller's users.id, empty if they have no synced user.
	UserID string
	// Groups are the caller's group names.
	Groups  []string
	IsAdmin bool
}

// Allows reports whether a lets v see the overlay: v is an admin, a grants
// everyone, or v is a listed user or a member of a listed group.
func (a OverlayAccess) Allows(v OverlayViewer) bool {
	if v.IsAdmin || a.Everyone {
		return true
	}
	if v.UserID != "" && slices.Contains(a.Users, v.UserID) {
		return true
	}
	return slices.ContainsFunc(v.Groups, func(g string) bool { return slices.Contains(a.Groups, g) })
}
