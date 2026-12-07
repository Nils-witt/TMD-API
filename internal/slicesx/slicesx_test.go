package slicesx_test

import (
	"testing"

	"github.com/nils-witt/universal-go-api/internal/slicesx"
)

func TestNonNil(t *testing.T) {
	t.Parallel()

	if got := slicesx.NonNil[string](nil); got == nil || len(got) != 0 {
		t.Errorf("NonNil(nil) = %#v, want an empty slice", got)
	}

	in := []int{1, 2}
	if got := slicesx.NonNil(in); &got[0] != &in[0] {
		t.Error("NonNil returned a copy of a non-nil slice")
	}
}
