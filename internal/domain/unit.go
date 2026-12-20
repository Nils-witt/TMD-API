package domain

import "time"

// FMS status codes run from 0 (urgent request to talk) to 9.
const (
	MinUnitStatus = 0
	MaxUnitStatus = 9
)

// Unit is a unit of the go-unit-mangement server: a vehicle or team with its
// FMS status.
type Unit struct {
	ID   string
	Name string
	// CallSign is the tactical name as spoken, e.g. "Rotkreuz Musterstadt
	// 12/83-1"; empty when the unit has none.
	CallSign string
	// Function is the function code of the tactical name, e.g. "83" in
	// "12/83-1"; empty when the unit has none.
	Function string
	// TacticalName is the call sign's parts; nil when the unit has none.
	TacticalName *UnitTacticalName
	// Symbol is the unit's tactical symbol (DV 102) as the units server
	// stores it: the component IDs of the @taktische-zeichen/core library by
	// component ("grundzeichen", "organisation", …), passed through as they
	// are; nil when the unit has none.
	Symbol map[string]string
	// Status is nil when the unit's status is unknown. The request codes
	// (0, 5, 9) never are its status: they are Requests.
	Status *UnitStatus
	// Requests are the unit's latest report of each request code, by code.
	Requests []UnitStatusRequest
	// Position is the unit's last known position; nil when unknown.
	Position  *UnitPosition
	UpdatedAt time.Time
}

// UnitTacticalName is a call sign's parts, e.g. Rotkreuz, Musterstadt, 12,
// 83 and 1 of "Rotkreuz Musterstadt 12/83-1"; missing parts are empty.
type UnitTacticalName struct {
	Organisation, RegionalAssociation, LocalAssociation, Function, Number string
}

// UnitPosition is where a unit was last reported, in WGS 84 degrees.
type UnitPosition struct {
	Lat, Lon float64
	// Accuracy is the horizontal accuracy radius in meters, Course degrees
	// clockwise from true north; nil when unknown.
	Accuracy *float64
	Course   *float64
	// At is when it was measured; nil when unknown.
	At *time.Time
}

// UnitPositionAt is where a unit was at a time asked for: its newest
// position measured at or before it.
type UnitPositionAt struct {
	UnitID string
	UnitPosition
}

// UnitStatusRequest is a unit's latest report of an FMS status that asks for
// attention (0 urgent request to talk, 5 request to talk, 9 foreign
// registration) and leaves its status as it was. It waits until someone
// acknowledges it; a new report of the code replaces it, pending again.
type UnitStatusRequest struct {
	Code int
	At   time.Time
	// AcknowledgedAt is nil while the request is pending.
	AcknowledgedAt *time.Time
	// AcknowledgedBy is the units server's username of whoever acknowledged
	// it; for acknowledgements made here, the API's own account there.
	AcknowledgedBy string
}

// Pending reports whether r waits to be acknowledged.
func (r UnitStatusRequest) Pending() bool { return r.AcknowledgedAt == nil }

// IsUnitRequestCode reports whether code is an FMS status the units server
// records as a request instead of as the unit's status.
func IsUnitRequestCode(code int) bool { return code == 0 || code == 5 || code == 9 }

// UnitStatus is an FMS status as reported at At.
type UnitStatus struct {
	Code int
	At   time.Time
}

// UnitEventType is what happened to a unit on the units server's event
// stream.
type UnitEventType string

// The event types of the units server's event stream.
const (
	UnitCreated UnitEventType = "created"
	UnitUpdated UnitEventType = "updated"
	UnitDeleted UnitEventType = "deleted"
)

// UnitEvent is one change on the units server's event stream. Unit is nil
// for UnitDeleted.
type UnitEvent struct {
	Type UnitEventType
	ID   string
	Unit *Unit
}

// UnitStatusChange records that a unit's FMS status changed from From to To
// (nil = unknown). At is when the unit reported it, ReceivedAt when the API
// learned of it; they differ for changes made while it was disconnected.
// Request marks a report of a request code (To): the unit's status stays
// From.
type UnitStatusChange struct {
	UnitID     string
	Name       string
	CallSign   string
	From       *int
	To         *int
	At         time.Time
	ReceivedAt time.Time
	Request    bool
}

// UnitAlarm is an alarm sent to a unit at the units server: where the unit
// is alarmed to and why. Address, Details and ReferenceID are empty when not
// given; the units server keeps one alarm per unit and ReferenceID, so
// sending one with the same ReferenceID again updates it.
type UnitAlarm struct {
	// ID is the units server's ID of the alarm, set once it is sent.
	ID          string
	UnitID      string
	Lat, Lon    float64
	Title       string
	Address     string
	Details     string
	ReferenceID string
	// At is when the alarm was raised.
	At time.Time
}
