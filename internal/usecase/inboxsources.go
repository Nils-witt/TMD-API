package usecase

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// LeaseWorkflowDue is the lease of the due task scanner (DueScanner): one
// worker of a cluster at a time runs it.
const LeaseWorkflowDue = "workflow-due"

// UnitStatusFeed records the FMS status changes of the units server
// (UnitFeed).
type UnitStatusFeed interface {
	SubscribeStatusChanges() *UnitStatusSubscription
}

// UnitStatusInbox writes an inbox row for every FMS status change the units
// feed records, so the workers run the workflows they start. Every instance
// of the API following the units server runs one: the rows' dedup keys make
// them write one row per change. A change is not recorded while no
// instance runs.
type UnitStatusInbox struct {
	feed  UnitStatusFeed
	inbox InboxStore
	log   *slog.Logger
}

// NewUnitStatusInbox returns the writer of feed's status changes to inbox.
func NewUnitStatusInbox(feed UnitStatusFeed, inbox InboxStore, log *slog.Logger) *UnitStatusInbox {
	return &UnitStatusInbox{feed: feed, inbox: inbox, log: log}
}

// Run records the status changes until ctx is done. It is meant to run in
// its own goroutine.
func (u *UnitStatusInbox) Run(ctx context.Context) {
	sub := u.feed.SubscribeStatusChanges()
	defer sub.Close()
	for {
		select {
		case <-ctx.Done():
			return
		case c := <-sub.C():
			if err := u.Record(ctx, c); err != nil && ctx.Err() == nil {
				u.log.Error("workflows: recording a unit status change", "unit", c.UnitID, "error", err)
			}
		}
	}
}

// Record writes the inbox row of the status change c, unless written
// already.
func (u *UnitStatusInbox) Record(ctx context.Context, c domain.UnitStatusChange) error {
	if _, _, err := u.inbox.Insert(domain.WithActor(ctx, domain.SystemActor), domain.UnitStatusInboxEvent(c)); err != nil {
		return fmt.Errorf("recording the status change of unit %q: %w", c.UnitID, err)
	}
	return nil
}

// DueTaskStore finds the tasks becoming due (WorkflowRepository).
type DueTaskStore interface {
	// DueTasks returns the tasks that become due after from, up to and
	// including to: neither done nor archived, of a mission that is not
	// closed, scheduled after they were last changed.
	DueTasks(ctx context.Context, from, to time.Time) ([]domain.Task, error)
	// NextDue returns the earliest time after after at which a task becomes
	// due, nil if none will.
	NextDue(ctx context.Context, after time.Time) (*time.Time, error)
}

// DueState is the time up to which the due tasks were recorded, shared by
// the workers so the one taking the scanner over carries on.
type DueState interface {
	DueChecked(ctx context.Context) (t time.Time, ok bool, err error)
	SetDueChecked(ctx context.Context, t time.Time) error
}

// dueScanCatchUp is how far back the scanner, when it starts, records
// the tasks that became due while none ran: enough to cover another worker
// taking over, not a cluster that was down.
const dueScanCatchUp = time.Minute

// dueScanRetry is how long the scanner waits after a failed scan.
const dueScanRetry = 10 * time.Second

// DueScanner writes an inbox row for every task whose scheduled time comes
// (domain.TaskDueInboxEvent), at that time. It learns of changed tasks from
// the change feed, as they move the next time. One worker of a cluster at a
// time runs it (LeaseWorkflowDue); the rows' dedup keys make an overlap
// harmless.
type DueScanner struct {
	tasks   DueTaskStore
	inbox   InboxStore
	state   DueState
	changes *ChangeFeed
	log     *slog.Logger
	now     func() time.Time

	// checked is the time up to which due tasks were recorded; zero until
	// read from state.
	checked time.Time
}

// NewDueScanner returns the scanner of tasks' due times, recording them in
// inbox and learning of task changes from changes.
func NewDueScanner(tasks DueTaskStore, inbox InboxStore, state DueState, changes *ChangeFeed, log *slog.Logger) *DueScanner {
	return &DueScanner{tasks: tasks, inbox: inbox, state: state, changes: changes, log: log, now: time.Now}
}

// SetClock replaces the scanner's clock. It is meant for tests, before Run.
func (s *DueScanner) SetClock(now func() time.Time) { s.now = now }

// Run records due tasks until ctx is done. It is meant to run in its own
// goroutine, by one worker of a cluster at a time.
func (s *DueScanner) Run(ctx context.Context) {
	sub := s.changes.Subscribe()
	defer sub.Close()
	// Another worker may have run the scanner since: read its place anew.
	s.checked = time.Time{}
	due := time.NewTimer(0)
	defer due.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.Ready():
			types, resync := sub.Take()
			if resync || slices.Contains(types, string(domain.EntityTasks)) {
				due.Reset(0)
			}
		case <-due.C:
			next, err := s.Scan(ctx)
			switch {
			case err != nil:
				if ctx.Err() == nil {
					s.log.Error("workflows: reading due tasks", "error", err)
				}
				due.Reset(dueScanRetry)
			case next != nil:
				due.Reset(max(0, next.Sub(s.now())))
			}
		}
	}
}

// Scan records the tasks that became due since the last scan and returns
// when the next one becomes due, nil if none will.
func (s *DueScanner) Scan(ctx context.Context) (*time.Time, error) {
	now := s.now()
	if s.checked.IsZero() {
		// Carry on where the worker before stopped, but skip the times that
		// passed while none ran the scanner.
		checked, ok, err := s.state.DueChecked(ctx)
		if err != nil {
			return nil, fmt.Errorf("reading the due time handled: %w", err)
		}
		if from := now.Add(-dueScanCatchUp); !ok || checked.Before(from) {
			checked = from
		}
		s.checked = checked
	}
	tasks, err := s.tasks.DueTasks(ctx, s.checked, now)
	if err != nil {
		return nil, err
	}
	system := domain.WithActor(ctx, domain.SystemActor)
	for _, t := range tasks {
		if _, _, err := s.inbox.Insert(system, domain.TaskDueInboxEvent(t)); err != nil {
			return nil, fmt.Errorf("recording due task %q: %w", t.ID, err)
		}
	}
	s.checked = now
	if err := s.state.SetDueChecked(ctx, now); err != nil {
		return nil, fmt.Errorf("recording the due time handled: %w", err)
	}
	next, err := s.tasks.NextDue(ctx, now)
	if err != nil {
		return nil, fmt.Errorf("reading the next due task: %w", err)
	}
	return next, nil
}
