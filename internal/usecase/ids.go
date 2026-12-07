package usecase

import "github.com/google/uuid"

// validID reports whether id is a UUID in its canonical (hyphenated) form, the
// format of all entity IDs.
func validID(id string) bool {
	if len(id) != 36 {
		return false
	}

	_, err := uuid.Parse(id)

	return err == nil
}
