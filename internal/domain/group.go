package domain

import "errors"

// ErrGroupNotFound is returned when a group does not exist in the group store.
var ErrGroupNotFound = errors.New("group not found")

// Group is a directory group, synchronised from LDAP together with its
// members.
type Group struct {
	// ID is the UUIDv7 primary key.
	ID string
	// DN is the stable directory key of the group: its canonical (lowercase
	// RFC 4514) distinguished name.
	DN string
	// Name is the display name of the group (the CN of its DN).
	Name string
	Meta
}
