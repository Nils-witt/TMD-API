package postgres_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
)

func TestInboxAdmin(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	pub := &recordingPublisher{}
	postgres.SetInboxPublisher(pool, pub)
	t.Cleanup(func() { postgres.SetInboxPublisher(pool, nil) })
	ctx := domain.WithActor(t.Context(), userAlice)
	repo := postgres.NewInboxRepository(pool)

	var graph domain.WorkflowGraph
	if err := json.Unmarshal([]byte(`{"nodes":[{"id":"trigger","kind":"mission_created","position":{"x":0,"y":0}}],"edges":[]}`), &graph); err != nil {
		t.Fatal(err)
	}

	wf, err := postgres.NewWorkflowRepository(pool).Create(ctx, domain.Workflow{Name: "Named", Enabled: true, Graph: graph})
	if err != nil {
		t.Fatal(err)
	}

	insert := func(kind string) string {
		t.Helper()

		id, _, err := repo.Insert(ctx, domain.InboxEvent{Kind: kind, Payload: map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}

		return id
	}
	failed := insert("workflow.a")
	// UUIDv7 orders rows by the millisecond only (gen_uuid_v7 fills the rest
	// at random), and List shows the newest first by id: two rows of one
	// millisecond would come in either order.
	time.Sleep(2 * time.Millisecond)

	pending := insert("workflow.b")

	pub.take()

	// failed: one run succeeded, one failed.
	if _, ok, err := repo.Claim(ctx, failed, "w1", time.Minute); err != nil || !ok {
		t.Fatalf("claim = %t, %v", ok, err)
	}

	if err := repo.PlanRuns(ctx, failed, []string{wf.ID, "gone"}); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	for _, run := range []domain.InboxRun{
		{Target: wf.ID, Status: domain.InboxRunSucceeded, Steps: []domain.InboxRunStep{{Node: "trigger", Kind: "mission_created"}}, StartedAt: &now, FinishedAt: &now},
		{Target: "gone", Status: domain.InboxRunFailed, Error: runErrorBoom, StartedAt: &now, FinishedAt: &now},
	} {
		if err := repo.FinishRun(ctx, failed, run); err != nil {
			t.Fatal(err)
		}
	}

	if err := repo.Fail(ctx, failed, "w1", "1 of 2 workflow runs failed"); err != nil {
		t.Fatal(err)
	}

	stats, err := repo.Stats(ctx)
	if err != nil || stats.Pending != 1 || stats.Claimed != 0 || stats.Failed != 1 || stats.OldestOutstanding == nil {
		t.Fatalf("stats = %+v, %v", stats, err)
	}

	// List: newest first, filtered.
	ids := func(rows []domain.InboxRow) []string {
		out := make([]string, len(rows))
		for i, r := range rows {
			out[i] = r.ID
		}

		return out
	}

	all, err := repo.List(ctx, domain.InboxFilter{Limit: 10})
	if err != nil || !slices.Equal(ids(all), []string{pending, failed}) {
		t.Fatalf("list = %v, %v", ids(all), err)
	}

	if rows, err := repo.List(ctx, domain.InboxFilter{Status: domain.InboxFailed, Limit: 10}); err != nil || !slices.Equal(ids(rows), []string{failed}) {
		t.Fatalf("list failed = %v, %v", ids(rows), err)
	}

	if rows, err := repo.List(ctx, domain.InboxFilter{Kind: "workflow.b", Limit: 10}); err != nil || !slices.Equal(ids(rows), []string{pending}) {
		t.Fatalf("list kind = %v, %v", ids(rows), err)
	}

	if rows, err := repo.List(ctx, domain.InboxFilter{Before: pending, Limit: 10}); err != nil || !slices.Equal(ids(rows), []string{failed}) {
		t.Fatalf("list before = %v, %v", ids(rows), err)
	}

	row, err := repo.Get(ctx, failed)
	if err != nil {
		t.Fatal(err)
	}

	if row.Status != domain.InboxFailed || row.Error != "1 of 2 workflow runs failed" || row.FailedAt == nil || len(row.Runs) != 2 {
		t.Fatalf("row %+v", row)
	}

	byTarget := map[string]domain.InboxRun{}
	for _, r := range row.Runs {
		byTarget[r.Target] = r
	}

	if r := byTarget[wf.ID]; r.TargetName != "Named" || r.Status != domain.InboxRunSucceeded || len(r.Steps) != 1 {
		t.Errorf("succeeded run %+v", r)
	}

	if r := byTarget["gone"]; r.TargetName != "" || r.Error != runErrorBoom {
		t.Errorf("failed run %+v", r)
	}

	if _, err := repo.Get(ctx, "0196f3a0-0000-7000-8000-0000000000ff"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("get missing: %v", err)
	}

	// Only failed rows are dismissed and retried.
	if err := repo.Dismiss(ctx, pending); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("dismiss pending: %v", err)
	}

	if _, err := repo.Retry(ctx, pending); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("retry pending: %v", err)
	}

	if err := repo.Dismiss(ctx, "0196f3a0-0000-7000-8000-0000000000ff"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("dismiss missing: %v", err)
	}

	// Retry: pending again, the failed run reset, the succeeded one kept,
	// and handed to the workers.
	row, err = repo.Retry(ctx, failed)
	if err != nil {
		t.Fatal(err)
	}

	if row.Status != domain.InboxPending || row.Error != "" || row.FailedAt != nil || row.ClaimedBy != "" || row.Attempts != 1 {
		t.Errorf("retried row %+v", row)
	}

	for _, r := range row.Runs {
		switch r.Target {
		case wf.ID:
			if r.Status != domain.InboxRunSucceeded || len(r.Steps) != 1 {
				t.Errorf("succeeded run after retry %+v", r)
			}
		case "gone":
			if r.Status != domain.InboxRunPending || r.Error != "" || r.StartedAt != nil || len(r.Steps) != 0 {
				t.Errorf("failed run after retry %+v", r)
			}
		}
	}

	if got := pub.take(); !slices.Equal(got, []string{failed}) {
		t.Errorf("published %v", got)
	}

	if _, err := repo.Retry(ctx, failed); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("second retry: %v", err)
	}

	// Dismiss a failed row: gone, runs too.
	if _, ok, err := repo.Claim(ctx, failed, "w1", time.Minute); err != nil || !ok {
		t.Fatalf("claim = %t, %v", ok, err)
	}

	if err := repo.Fail(ctx, failed, "w1", "again"); err != nil {
		t.Fatal(err)
	}

	if err := repo.Dismiss(ctx, failed); err != nil {
		t.Fatal(err)
	}

	if _, err := repo.Get(ctx, failed); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("get dismissed: %v", err)
	}

	var runs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM worker_inbox_runs WHERE inbox_id = $1::uuid`, failed).Scan(&runs); err != nil || runs != 0 {
		t.Errorf("runs left = %d, %v", runs, err)
	}
}
