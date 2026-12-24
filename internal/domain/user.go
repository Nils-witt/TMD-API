package domain

import (
	"errors"
	"strings"
	"time"
)

// ErrUserNotFound is returned when a user does not exist in a user store or
// directory.
var ErrUserNotFound = errors.New("user not found")

// ErrUserAmbiguous is returned when a lookup that must name one user matches
// several.
var ErrUserAmbiguous = errors.New("several users match")

// User is a locally known user, synchronised from the LDAP directory.
type User struct {
	// ID is the UUIDv7 primary key.
	ID string
	// DirectoryID is the stable directory identifier (e.g. LDAP entryUUID).
	DirectoryID string
	// Username is always stored lowercase (see NormalizeUsername).
	Username string
	Email    string
	Name     string
	// Groups the user is a member of.
	Groups []Group
	// Disabled is set when the user vanished from the directory.
	Disabled bool
	Meta
}

// DisabledUserEvent is a user the directory sync disabled, whose static
// tokens are still to be revoked or whose user.disabled event is still to
// be published.
type DisabledUserEvent struct {
	DirectoryID string
	// At is when the user was disabled. It tells this event from a later
	// one of the same user.
	At time.Time
	// Revoked is set once the user's static tokens here are revoked.
	Revoked bool
}

// NormalizeUsername returns the canonical (lowercase) form of a username.
// Usernames are matched case-insensitively by always comparing this form.
func NormalizeUsername(username string) string {
	return strings.ToLower(username)
}

// GroupNames returns the names of the user's groups, never nil.
func (u User) GroupNames() []string {
	names := make([]string, 0, len(u.Groups))
	for _, g := range u.Groups {
		names = append(names, g.Name)
	}

	return names
}
