package testutil

import "testing"

// As returns v as a T and fails tb when v holds another type. Tests use it
// on decoded JSON, where an unchecked assertion would panic instead of
// naming the value that did not match.
func As[T any](tb testing.TB, v any) T {
	tb.Helper()

	x, ok := v.(T)
	if !ok {
		tb.Fatalf("got %T (%v), want %T", v, v, x)
	}

	return x
}
