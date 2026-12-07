package usecase_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/testutil"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// dueTasks is a DueTaskStore of tasks.
type dueTasks struct {
	mu    sync.Mutex
	tasks []domain.Task
}

func (d *dueTasks) add(t domain.Task) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.tasks = append(d.tasks, t)
}

func (d *dueTasks) DueTasks(_ context.Context, from, to time.Time) ([]domain.Task, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	var out []domain.Task

	for _, t := range d.tasks {
		if t.ScheduledAt.After(from) && !t.ScheduledAt.After(to) {
			out = append(out, t)
		}
	}

	return out, nil
}

func (d *dueTasks) NextDue(_ context.Context, after time.Time) (*time.Time, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	var next *time.Time
	for _, t := range d.tasks {
		if t.ScheduledAt.After(after) && (next == nil || t.ScheduledAt.Before(*next)) {
			next = t.ScheduledAt
		}
	}

	return next, nil
}

func TestDueScannerRun(t *testing.T) {
	t.Parallel()

	store := newMemInbox()
	tasks := &dueTasks{}
	changes := usecase.NewChangeFeed()
	s := usecase.NewDueScanner(tasks, store, usecase.NewMemoryDueState(), changes, discard)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	go func() {
		s.Run(ctx)
		close(done)
	}()

	defer func() {
		cancel()
		<-done
	}()

	// A task added later, due soon: the change wakes the scanner, which
	// waits for the time.
	at := time.Now().Add(50 * time.Millisecond)
	tasks.add(domain.Task{ID: "t1", MissionID: "m1", ScheduledAt: &at})
	changes.Publish(string(domain.EntityTasks))
	testutil.Eventually(t, 5*time.Second, "the due task recorded", func() bool { return len(store.statuses()) == 1 })
	store.mu.Lock()
	row := *store.rows[0]
	store.mu.Unlock()

	if row.Kind != "workflow.task_due" || row.Actor != domain.SystemActor || row.OrderKey != "mission:m1" {
		t.Errorf("row %+v", row)
	}
}

func TestUnitStatusInboxRecord(t *testing.T) {
	t.Parallel()

	store := newMemInbox()
	u := usecase.NewUnitStatusInbox(nil, store, discard)

	to := 4
	if err := u.Record(t.Context(), domain.UnitStatusChange{UnitID: "u1", To: &to, At: time.Now()}); err != nil {
		t.Fatal(err)
	}

	store.mu.Lock()
	defer store.mu.Unlock()

	if len(store.rows) != 1 || store.rows[0].Kind != "workflow.unit_status_changed" || store.rows[0].Actor != domain.SystemActor {
		t.Errorf("rows %+v", store.rows)
	}
}
