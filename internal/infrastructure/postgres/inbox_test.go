package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/usecase"
)

func TestInboxClaimAndComplete(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	ctx := domain.WithWorkflowDepth(domain.WithActor(t.Context(), userAlice), 2)
	repo := postgres.NewInboxRepository(pool)

	if _, _, err := repo.Insert(t.Context(), domain.InboxEvent{Kind: "x", Payload: map[string]any{}}); !errors.Is(err, domain.ErrNoActor) {
		t.Fatalf("insert without actor: %v", err)
	}

	id, inserted, err := repo.Insert(ctx, domain.InboxEvent{Kind: "test.a", Payload: map[string]any{"n": 1}, DedupKey: "k"})
	if err != nil || !inserted || id == "" {
		t.Fatalf("insert = %q, %t, %v", id, inserted, err)
	}
	// The same dedup key writes nothing.
	if again, inserted, err := repo.Insert(ctx, domain.InboxEvent{Kind: "test.a", Payload: map[string]any{}, DedupKey: "k"}); err != nil || inserted || again != "" {
		t.Fatalf("second insert = %q, %t, %v", again, inserted, err)
	}

	row, ok, err := repo.Claim(ctx, id, "w1", time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim = %t, %v", ok, err)
	}

	if row.Kind != "test.a" || row.Actor != userAlice || row.Depth != 2 || row.Status != domain.InboxClaimed ||
		row.ClaimedBy != "w1" || row.Attempts != 1 || string(row.Payload) != `{"n": 1}` {
		t.Errorf("row %+v (payload %s)", row, row.Payload)
	}
	// Claimed: no other worker takes it.
	if _, ok, err := repo.Claim(ctx, id, "w2", time.Minute); err != nil || ok {
		t.Fatalf("second claim = %t, %v", ok, err)
	}

	if err := repo.Extend(ctx, id, "w2", time.Minute); !errors.Is(err, usecase.ErrInboxClaimLost) {
		t.Fatalf("extend by another worker: %v", err)
	}

	if err := repo.Extend(ctx, id, "w1", time.Minute); err != nil {
		t.Fatal(err)
	}

	if err := repo.PlanRuns(ctx, id, []string{"b", "a"}); err != nil {
		t.Fatal(err)
	}
	// Planning again keeps the runs.
	if err := repo.PlanRuns(ctx, id, []string{"a"}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	if err := repo.FinishRun(ctx, id, domain.InboxRun{
		Target: "a", Status: domain.InboxRunFailed, Error: runErrorBoom, StartedAt: &now, FinishedAt: &now,
		Steps: []domain.InboxRunStep{{Node: "trigger", Kind: "k", Port: "next"}},
	}); err != nil {
		t.Fatal(err)
	}

	runs, err := repo.Runs(ctx, id)
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs = %+v, %v", runs, err)
	}

	if runs[0].Target != "a" || runs[0].Status != domain.InboxRunFailed || runs[0].Error != runErrorBoom ||
		len(runs[0].Steps) != 1 || runs[0].FinishedAt == nil || runs[1].Status != domain.InboxRunPending || runs[1].Steps == nil {
		t.Errorf("runs %+v", runs)
	}

	if err := repo.Complete(ctx, id, "w2"); !errors.Is(err, usecase.ErrInboxClaimLost) {
		t.Fatalf("complete by another worker: %v", err)
	}

	if err := repo.Complete(ctx, id, "w1"); err != nil {
		t.Fatal(err)
	}

	if runs, err := repo.Runs(ctx, id); err != nil || len(runs) != 0 {
		t.Errorf("runs after completing = %+v, %v", runs, err)
	}

	if _, ok, err := repo.Claim(ctx, id, "w1", time.Minute); err != nil || ok {
		t.Errorf("claim after completing = %t, %v", ok, err)
	}
	// A malformed id is not found.
	if _, ok, err := repo.Claim(ctx, "nope", "w1", time.Minute); err != nil || ok {
		t.Errorf("claim of a malformed id = %t, %v", ok, err)
	}
}

func TestInboxOrderAndStale(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	ctx := domain.WithActor(t.Context(), userAlice)
	repo := postgres.NewInboxRepository(pool)
	insert := func(order string) string {
		t.Helper()

		id, _, err := repo.Insert(ctx, domain.InboxEvent{Kind: "test", Payload: map[string]any{}, OrderKey: order})
		if err != nil {
			t.Fatal(err)
		}

		return id
	}
	a1, a2, b1 := insert("a"), insert("a"), insert("b")

	// a2 waits for a1; b1 does not.
	if _, ok, err := repo.Claim(ctx, a2, "w", time.Minute); err != nil || ok {
		t.Fatalf("claim a2 before a1 = %t, %v", ok, err)
	}

	if _, ok, err := repo.Claim(ctx, b1, "w", time.Minute); err != nil || !ok {
		t.Fatalf("claim b1 = %t, %v", ok, err)
	}

	if next, ok, err := repo.NextInOrder(ctx, "a"); err != nil || !ok || next != a1 {
		t.Fatalf("next of a = %q, %t, %v", next, ok, err)
	}

	// A failed row does not hold the next one back.
	if _, ok, err := repo.Claim(ctx, a1, "w", time.Minute); err != nil || !ok {
		t.Fatalf("claim a1 = %t, %v", ok, err)
	}

	if err := repo.Fail(ctx, a1, "w", "broken"); err != nil {
		t.Fatal(err)
	}

	if next, ok, err := repo.NextInOrder(ctx, "a"); err != nil || !ok || next != a2 {
		t.Fatalf("next of a after failing a1 = %q, %t, %v", next, ok, err)
	}

	// Outstanding: a2 (pending); b1 is claimed, a1 failed.
	if ids, err := repo.Outstanding(ctx, 0, "", 10); err != nil || len(ids) != 1 || ids[0] != a2 {
		t.Fatalf("outstanding = %v, %v", ids, err)
	}
	// Not yet old enough.
	if ids, err := repo.Outstanding(ctx, time.Hour, "", 10); err != nil || len(ids) != 0 {
		t.Fatalf("outstanding an hour old = %v, %v", ids, err)
	}
	// An expired claim is outstanding and can be taken over. c1 must sort
	// after a2 by id (Outstanding pages by id), and UUIDv7 only orders by the
	// millisecond.
	time.Sleep(2 * time.Millisecond)

	c1 := insert("")
	if _, ok, err := repo.Claim(ctx, c1, "crashed", time.Millisecond); err != nil || !ok {
		t.Fatalf("claim c1 = %t, %v", ok, err)
	}

	time.Sleep(20 * time.Millisecond)

	if ids, err := repo.Outstanding(ctx, time.Hour, "", 10); err != nil || len(ids) != 1 || ids[0] != c1 {
		t.Fatalf("outstanding with an expired claim = %v, %v", ids, err)
	}

	row, ok, err := repo.Claim(ctx, c1, "w", time.Minute)
	if err != nil || !ok || row.Attempts != 2 {
		t.Fatalf("taking over c1 = %+v, %t, %v", row, ok, err)
	}

	if err := repo.Unclaim(ctx, c1, "w"); err != nil {
		t.Fatal(err)
	}

	if ids, err := repo.Outstanding(ctx, 0, a2, 10); err != nil || len(ids) != 1 || ids[0] != c1 {
		t.Fatalf("outstanding after a2 = %v, %v", ids, err)
	}

	// Failed rows are purged once older than the retention.
	if n, err := repo.PurgeFailed(ctx, time.Hour); err != nil || n != 0 {
		t.Fatalf("purge a recent failure = %d, %v", n, err)
	}

	if n, err := repo.PurgeFailed(context.WithoutCancel(ctx), 0); err != nil || n != 1 {
		t.Fatalf("purge = %d, %v", n, err)
	}
}
