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
	// Status is nil when the unit's status is unknown.
	Status    *UnitStatus
	UpdatedAt time.Time
}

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
type UnitStatusChange struct {
	UnitID     string
	Name       string
	CallSign   string
	From       *int
	To         *int
	At         time.Time
	ReceivedAt time.Time
}
