package domain

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// EntityScreens is the entity type of the audit entries of screens.
const EntityScreens EntityType = "screens"

// ScreenCredentialPrefix starts every screen credential. It is of the form
// of tmd-kit's static tokens, so no other service takes one for a JWT.
const ScreenCredentialPrefix = "tmd_api_screen_" //nolint:gosec // G101: a prefix, not a credential

// ScreenFunctionName is the user function name of a screen's session. It is
// no user function anyone can choose.
const ScreenFunctionName = "Screen"

// ErrTooManyScreens is returned when too many screens wait to be linked.
var ErrTooManyScreens = errors.New("too many screens are waiting to be linked")

// Screen is a browser that shows a dashboard without a user signed in. It is
// linked to one mission scope at a time, until ExpiresAt.
type Screen struct {
	ID string
	// Name is short, random and unique: operators compare it with the one the
	// screen shows.
	Name      string
	UserAgent string
	CreatedAt time.Time
	// LastSeen is when the screen last made a request (throttled).
	LastSeen time.Time
	// Link is nil while the screen is not linked.
	Link *ScreenLink
}

// ScreenLink is what a linked screen shows, and on whose behalf.
type ScreenLink struct {
	LinkedAt  time.Time
	ExpiresAt time.Time
	// LinkedBy is the username of the operator who linked the screen.
	LinkedBy string
	// ScopeID is empty for Global.
	ScopeID   string
	ScopeName string
	// UHSID limits the patients to those of an UHS, that of the operator who
	// switched them on; empty for no limit.
	UHSID string
	// Patients and Messages let the screen read them.
	Patients bool
	Messages bool
	State    ScreenState
	// MapSender is the username of who sent State.Map. MapSenderSubject is
	// their directory ID, empty once they are disabled; it is only read.
	MapSender        string
	MapSenderSubject string
}

// ScreenState is what operators sent the screen. Its JSON is also how it is
// stored and served.
type ScreenState struct {
	// Layout is a copy of one monitor of a dashboard layout, opaque but for
	// its widgets; nil until one is sent.
	Layout    json.RawMessage  `json:"layout"`
	Selection *ScreenSelection `json:"selection"`
	Map       *ScreenMap       `json:"map"`
}

// ScreenSelection is the mission, and optionally a unit, the widgets show.
type ScreenSelection struct {
	MissionID string `json:"mission_id"`
	// UnitID is the units server's.
	UnitID string `json:"unit_id,omitempty"`
	// SentAt tells the screen a selection sent again from an old one, and
	// whether it or the map view was sent last.
	SentAt time.Time `json:"sent_at"`
}

// ScreenMap is the view of the screen's maps and the overlays switched on.
type ScreenMap struct {
	Latitude  float64         `json:"latitude"`
	Longitude float64         `json:"longitude"`
	Zoom      float64         `json:"zoom"`
	Overlays  []ScreenOverlay `json:"overlays"`
	// SentAt is as in ScreenSelection.
	SentAt time.Time `json:"sent_at"`
}

// ScreenOverlay is an overlay switched on.
type ScreenOverlay struct {
	// ID is the tile server's map UUID.
	ID      string  `json:"id"`
	Opacity float64 `json:"opacity"`
}

// OverlayIDs returns the IDs of the overlays switched on.
func (m *ScreenMap) OverlayIDs() []string {
	if m == nil {
		return nil
	}

	ids := make([]string, len(m.Overlays))
	for i, o := range m.Overlays {
		ids[i] = o.ID
	}

	return ids
}

// Current returns s as it is at now: without a link that expired, which stays
// stored until it is swept.
func (s Screen) Current(now time.Time) Screen {
	if s.Link != nil && !s.Link.ExpiresAt.After(now) {
		s.Link = nil
	}

	return s
}

// Permissions returns what the screen may do: nothing unless it is linked.
func (s Screen) Permissions() PermissionSet {
	if s.Link == nil {
		return PermissionSet{}
	}

	names := []string{PermissionMissionsView, PermissionUnitsView, PermissionSketchesView}
	if s.Link.Patients {
		names = append(names, PermissionPatientsView)
	}

	if s.Link.Messages {
		names = append(names, PermissionMessagesViewAll)
	}

	return ResolvePermissions(nil, names)
}

// IsScreenCredential reports whether raw is of the form of a screen
// credential.
func IsScreenCredential(raw string) bool { return strings.HasPrefix(raw, ScreenCredentialPrefix) }
