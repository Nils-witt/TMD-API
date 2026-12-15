package domain

import "time"

// MissionUnit is the assignment of a unit of the units server to a mission.
// A unit is on at most one mission at a time; releasing it keeps the
// assignment as history, so assignments are never deleted. Closing a mission
// releases its units.
type MissionUnit struct {
	ID        string
	MissionID string
	UnitID    string
	// UnitName and UnitCallSign are the unit's as it was assigned, kept for
	// when the units server no longer knows it.
	UnitName     string
	UnitCallSign string
	UnitFunction string
	// AaoAssigned marks an assignment made through the AAO proposal.
	// AaoSubstitutes is the unit type it stood in for there, empty when it
	// filled its own type or was assigned by hand.
	AaoAssigned    bool
	AaoSubstitutes string
	// ReleasedAt and ReleasedBy are nil and empty while the unit is assigned.
	ReleasedAt *time.Time
	ReleasedBy string
	Meta
}

// MissionUnitFilter selects assignments: those of MissionID (released ones
// included), or with Active the current ones of every mission. One of them
// is required.
type MissionUnitFilter struct {
	MissionID string
	Active    bool
	Page
}
