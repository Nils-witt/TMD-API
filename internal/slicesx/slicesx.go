// Package slicesx holds slice helpers the standard library lacks.
package slicesx

// NonNil returns s, or an empty slice if s is nil, so that it encodes as a
// JSON array ([]) rather than null.
func NonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}

	return s
}
