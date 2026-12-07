package httpx_test

import (
	"strings"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/infrastructure/httpx"
)

func TestIsSuccess(t *testing.T) {
	t.Parallel()

	for status, want := range map[int]bool{199: false, 200: true, 204: true, 299: true, 300: false, 404: false} {
		if got := httpx.IsSuccess(status); got != want {
			t.Errorf("IsSuccess(%d) = %v, want %v", status, got, want)
		}
	}
}

func TestMessage(t *testing.T) {
	t.Parallel()

	if got := httpx.Message(strings.NewReader("  too long body "), 9); got != "too lon" {
		t.Errorf("Message = %q, want %q", got, "too lon")
	}

	if got := httpx.Message(nil, 10); got != "" {
		t.Errorf("Message(nil) = %q, want empty", got)
	}
}

func TestDrain(t *testing.T) {
	t.Parallel()

	r := strings.NewReader("abcdef")
	httpx.Drain(r, 4)

	if r.Len() != 2 {
		t.Errorf("%d bytes left, want 2", r.Len())
	}
}
