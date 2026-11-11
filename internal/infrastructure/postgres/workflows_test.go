package postgres_test

import (
	"errors"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// TestWorkflowCursorCompareAndSet checks that the cursor is set once and only
// moves from where the caller read it, so a second engine cannot move it.
func TestWorkflowCursorCompareAndSet(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	ctx := t.Context()
	repo := postgres.NewWorkflowRepository(pool)
	const (
		a = "0196f3a0-0000-7000-8000-00000000000a"
		b = "0196f3a0-0000-7000-8000-00000000000b"
		c = "0196f3a0-0000-7000-8000-00000000000c"
	)
	if got, err := repo.Cursor(ctx); err != nil || got != "" {
		t.Fatalf("cursor before init = %q, %v", got, err)
	}
	if got, err := repo.InitCursor(ctx, a); err != nil || got != a {
		t.Fatalf("init = %q, %v", got, err)
	}
	// A second instance initializing keeps the first one's cursor.
	if got, err := repo.InitCursor(ctx, b); err != nil || got != a {
		t.Fatalf("second init = %q, %v", got, err)
	}
	if err := repo.AdvanceCursor(ctx, a, b); err != nil {
		t.Fatal(err)
	}
	// An engine still at a must not move the cursor.
	if err := repo.AdvanceCursor(ctx, a, c); !errors.Is(err, usecase.ErrWorkflowCursorMoved) {
		t.Fatalf("stale advance = %v", err)
	}
	if got, err := repo.Cursor(ctx); err != nil || got != b {
		t.Fatalf("cursor = %q, %v", got, err)
	}
}
