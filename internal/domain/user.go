package domain

import (
	"errors"
	"strings"
)

// ErrUserNotFound is returned when a user does not exist in a user store or
// directory.
var ErrUserNotFound = errors.New("user not found")

// User is a locally known user, synchronised from the LDAP directory.
type User struct {
	// ID is the stable directory identifier (e.g. LDAP entryUUID).
	ID string
	// Username is always stored lowercase (see NormalizeUsername).
	Username string
	Email    string
	Name     string
	Groups   []string
	// Disabled is set when the user vanished from the directory.
	Disabled bool
}

// NormalizeUsername returns the canonical (lowercase) form of a username.
// Usernames are matched case-insensitively by always comparing this form.
func NormalizeUsername(username string) string {
	return strings.ToLower(username)
}
