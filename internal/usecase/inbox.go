package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// ErrInboxClaimLost is returned when a worker acts on an inbox row it no
// longer holds: its claim expired and another worker may have taken it.
var ErrInboxClaimLost = errors.New("inbox claim lost")

// InboxPublisher hands the ids of committed inbox rows to the workers.
type InboxPublisher interface {
	Publish(ctx context.Context, ids ...string) error
}

// InboxStore is the worker inbox as the writers outside a database
// transaction and the workers see it. Rows written within a write
// transaction come from its changes (see the repositories).
type InboxStore interface {
	// Insert writes ev, attributed to the actor in ctx at the workflow
	// cascade depth in ctx; inserted is false (and id empty) if a row with
	// its dedup key exists.
	Insert(ctx context.Context, ev domain.InboxEvent) (id string, inserted bool, err error)
	// Claim takes the row id for worker for ttl: a pending row, or one
	// whose claim expired, unless an older row with its order key is not
	// handled yet. ok is false if it cannot be taken, or is gone.
	Claim(ctx context.Context, id, worker string, ttl time.Duration) (row domain.InboxRow, ok bool, err error)
	// Extend renews worker's claim of the row id for ttl;
	// ErrInboxClaimLost if worker does not hold it.
	Extend(ctx context.Context, id, worker string, ttl time.Duration) error
	// Unclaim gives worker's claim of the row id up, leaving it pending.
	Unclaim(ctx context.Context, id, worker string) error
	// Runs returns the runs of the row id, oldest target first.
	Runs(ctx context.Context, id string) ([]domain.InboxRun, error)
	// PlanRuns adds a pending run of the row id for each of targets.
	PlanRuns(ctx context.Context, id string, targets []string) error
	// FinishRun records the result of the run of target of the row id.
	FinishRun(ctx context.Context, id string, run domain.InboxRun) error
	// Complete deletes the row id, handled by worker;
	// ErrInboxClaimLost if worker does not hold it.
	Complete(ctx context.Context, id, worker string) error
	// Fail marks the row id, handled by worker, failed for reason;
	// ErrInboxClaimLost if worker does not hold it.
	Fail(ctx context.Context, id, worker, reason string) error
	// Outstanding returns at most limit ids above after (empty for no
	// bound), oldest first, of the rows to handle: pending for at least
	// minAge, or claimed with the claim expired.
	Outstanding(ctx context.Context, minAge time.Duration, after string, limit int) ([]string, error)
	// NextInOrder returns the oldest row with orderKey not failed: the one
	// to handle next; ok is false if there is none.
	NextInOrder(ctx context.Context, orderKey string) (id string, ok bool, err error)
	// PurgeFailed deletes the rows failed longer than retention ago and
	// returns how many.
	PurgeFailed(ctx context.Context, retention time.Duration) (int64, error)
}

// InboxReceiver hands the ids of inbox rows to the workers, each to one.
type InboxReceiver interface {
	// Receive waits a little for ids and returns those received as the
	// worker consumer: none if none came.
	Receive(ctx context.Context, consumer string) ([]string, error)
	// Leave tells that the worker consumer stopped.
	Leave(ctx context.Context, consumer string) error
}
