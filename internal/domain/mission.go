package domain

import (
	"fmt"
	"slices"
	"time"
)

// MissionStatus is the state of a mission.
type MissionStatus string

// Mission states. A mission starts as draft and cannot return to draft once it
// left it. Closed is final and locks the mission and everything belonging to
// it.
const (
	MissionDraft      MissionStatus = "draft"
	MissionOpen       MissionStatus = "open"
	MissionInProgress MissionStatus = "in-progress"
	MissionDone       MissionStatus = "done"
	MissionClosed     MissionStatus = "closed"
)

// Valid reports whether s is a known status.
func (s MissionStatus) Valid() bool {
	switch s {
	case MissionDraft, MissionOpen, MissionInProgress, MissionDone, MissionClosed:
		return true
	default:
		return false
	}
}

// CheckStatusChange reports whether a mission in status from may be set to
// status to: nothing changes on a closed mission, and a mission that left
// draft cannot return to it.
func CheckStatusChange(from, to MissionStatus) error {
	switch {
	case !to.Valid():
		return fmt.Errorf("%w: unknown status %q", ErrInvalid, to)
	case from == MissionClosed:
		return ErrMissionClosed
	case to == MissionDraft && from != MissionDraft:
		return fmt.Errorf("%w: a mission cannot return to draft", ErrConflict)
	default:
		return nil
	}
}

// Coordinates is a WGS 84 position.
type Coordinates struct {
	Lat float64
	Lon float64
}

// Address is where a mission takes place. All fields are optional.
type Address struct {
	Street      string
	HouseNumber string
	City        string
	District    string
	// ObjectName is a building or site name.
	ObjectName  string
	Coordinates *Coordinates
}

// Mission is an incident that is being handled.
type Mission struct {
	ID string
	// OccurredEvent is what happened, e.g. "Fire on 3rd floor". Never blank.
	OccurredEvent string
	Status        MissionStatus
	// Tags are sorted and free of duplicates (see NormalizeTags).
	Tags []string
	// TypeID is the MissionType, empty if none.
	TypeID string
	// TypeGroupID is the MissionTypeGroup of TypeID (read-only, derived).
	TypeGroupID string
	Address     Address
	// Callee and CalleePhone identify the person who called the mission in.
	Callee      string
	CalleePhone string
	Meta
}

// MissionFilter selects missions. Empty fields do not filter.
type MissionFilter struct {
	Status MissionStatus
	// Tags selects missions carrying all of these tags.
	Tags []string
	// IncludeClosed also selects missions closed longer ago than
	// ClosedMissionRetention; by default they are omitted.
	IncludeClosed bool
	// ClosedSince, if set, omits closed missions last updated before it. A
	// closed mission is frozen, so its updated_at is when it was closed. The
	// use case sets it from IncludeClosed.
	ClosedSince time.Time
	Page
}

// ClosedMissionRetention is how long a closed mission stays in the default
// mission list.
const ClosedMissionRetention = 24 * time.Hour

// NormalizeTags returns tags sorted and without duplicates, never nil.
func NormalizeTags(tags []string) []string {
	out := slices.Clone(tags)
	slices.Sort(out)
	out = slices.Compact(out)
	if out == nil {
		out = []string{}
	}
	return out
}

// ApplyTagChanges removes and adds tags. A tag both added and removed is kept
// (add wins), so concurrent edits merge without losing additions.
func ApplyTagChanges(tags, add, remove []string) []string {
	kept := slices.DeleteFunc(slices.Clone(tags), func(t string) bool {
		return slices.Contains(remove, t) && !slices.Contains(add, t)
	})
	return NormalizeTags(append(kept, add...))
}
