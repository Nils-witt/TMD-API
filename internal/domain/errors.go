package domain

import "errors"

// Errors shared by the mission, logbook, task and catalog entities. Callers
// wrap them with details; the HTTP layer maps them to status codes.
var (
	// ErrNotFound means the entity does not exist or is deleted.
	ErrNotFound = errors.New("not found")
	// ErrInvalid means the input violates a validation rule.
	ErrInvalid = errors.New("invalid input")
	// ErrInvalidReference means a referenced entity does not exist or is
	// deleted.
	ErrInvalidReference = errors.New("invalid reference")
	// ErrDuplicate means a unique value (e.g. a catalog name) is taken.
	ErrDuplicate = errors.New("duplicate")
	// ErrConflict means the change is not allowed in the entity's current
	// state.
	ErrConflict = errors.New("conflict")
	// ErrMissionClosed means the mission is closed: neither it nor anything
	// belonging to it can be changed.
	ErrMissionClosed = errors.New("mission is closed")
	// ErrForbidden means the caller sees the entity but may not change it
	// (e.g. a global layout without the admin group).
	ErrForbidden = errors.New("forbidden")
)

// Page selects one page of a list ordered newest first by (UUIDv7) ID.
type Page struct {
	// Before, if set, only returns entities with an ID lower than this one.
	Before string
	// Limit is the maximum number of entities to return.
	Limit int
}
