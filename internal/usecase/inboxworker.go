package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// Inbox worker defaults.
const (
	defaultInboxConcurrency    = 4
	defaultInboxClaimTTL       = time.Minute
	defaultInboxStaleInterval  = 30 * time.Second
	defaultInboxStaleAge       = 30 * time.Second
	defaultInboxFailedRetain   = 7 * 24 * time.Hour
	inboxScanPage              = 100
	inboxReceiveRetry          = 5 * time.Second
	inboxClaimRenewalsPerTTL   = 3
	inboxFinishTimeout         = 10 * time.Second
	inboxStaleScanPurgeTimeout = 30 * time.Second
)

// InboxHandler handles the inbox rows of some kinds.
type InboxHandler interface {
	// Handle handles row, which the worker holds while it runs. An error
	// fails the row: it is kept as failed, not retried.
	Handle(ctx context.Context, row domain.InboxRow) error
}

// InboxWorkerConfig configures an InboxWorker; zero values take the
// defaults.
type InboxWorkerConfig struct {
	// ID names the worker: the claims it holds and its stream consumer.
	ID string
	// Concurrency is how many rows the worker handles at once.
	Concurrency int
	// ClaimTTL is how long a claim lasts unless renewed: a row a worker
	// stopped handling is taken over after it.
	ClaimTTL time.Duration
	// StaleInterval is how often the worker scans for the rows not handed
	// to it, pending for StaleAge at least.
	StaleInterval, StaleAge time.Duration
	// FailedRetention is how long failed rows are kept; negative for ever.
	FailedRetention time.Duration
}

func (c InboxWorkerConfig) withDefaults() InboxWorkerConfig {
	if c.Concurrency <= 0 {
		c.Concurrency = defaultInboxConcurrency
	}

	if c.ClaimTTL <= 0 {
		c.ClaimTTL = defaultInboxClaimTTL
	}

	if c.StaleInterval <= 0 {
		c.StaleInterval = defaultInboxStaleInterval
	}

	if c.StaleAge <= 0 {
		c.StaleAge = defaultInboxStaleAge
	}

	if c.FailedRetention == 0 {
		c.FailedRetention = defaultInboxFailedRetain
	}

	return c
}

// InboxWorker handles the rows of the worker inbox: those handed to it by
// the receiver, and, at start and every StaleInterval, those it was not
// handed (the hand-over failed, or a worker stopped while handling them).
// A row is claimed before it is handled and its claim renewed while it is,
// so each is handled by one worker at a time; rows with the same order key
// are handled one after the other. A row handled is deleted, a row whose
// handling failed kept as failed until FailedRetention passed.
type InboxWorker struct {
	store    InboxStore
	receiver InboxReceiver
	handlers map[string]InboxHandler
	cfg      InboxWorkerConfig
	log      *slog.Logger

	// completed, failed and lost count the rows handled, for Counts.
	completed, failed, lost atomic.Int64
}

// InboxWorkerCounts are the rows a worker handled since it started.
type InboxWorkerCounts struct {
	// Completed rows ran every workflow and were deleted; Failed rows were
	// left failed; ClaimsLost rows were taken over by another worker while
	// this one handled them.
	Completed, Failed, ClaimsLost int64
}

// Counts returns the rows the worker handled since it started.
func (w *InboxWorker) Counts() InboxWorkerCounts {
	return InboxWorkerCounts{Completed: w.completed.Load(), Failed: w.failed.Load(), ClaimsLost: w.lost.Load()}
}

// NewInboxWorker returns a worker of store's rows, handed to it by
// receiver (nil: by the scans only), configured by cfg.
func NewInboxWorker(store InboxStore, receiver InboxReceiver, cfg InboxWorkerConfig, log *slog.Logger) *InboxWorker {
	return &InboxWorker{store: store, receiver: receiver, handlers: map[string]InboxHandler{}, cfg: cfg.withDefaults(), log: log}
}

// Handle makes h handle the rows whose kind starts with prefix. It is meant
// for setup, before Run.
func (w *InboxWorker) Handle(prefix string, h InboxHandler) {
	w.handlers[prefix] = h
}

// leave takes the worker out of the stream's consumer group, if it has a
// receiver. It runs after ctx is done, so it gets a context of its own.
func (w *InboxWorker) leave(ctx context.Context) {
	if w.receiver == nil {
		return
	}

	leaveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), inboxFinishTimeout)
	defer cancel()

	if err := w.receiver.Leave(leaveCtx, w.cfg.ID); err != nil {
		w.log.Warn("inbox: leaving the stream", "error", err)
	}
}

// Run handles rows until ctx is done, then waits for the rows being handled.
func (w *InboxWorker) Run(ctx context.Context) {
	ids := make(chan string)

	var workers sync.WaitGroup
	for range w.cfg.Concurrency {
		workers.Go(func() {
			for id := range ids {
				w.process(ctx, id)
			}
		})
	}

	feed := func(id string) bool {
		select {
		case ids <- id:
			return true
		case <-ctx.Done():
			return false
		}
	}

	received := make(chan []string)

	var receiving sync.WaitGroup
	if w.receiver != nil {
		receiving.Go(func() { w.receive(ctx, received) })
	}

	defer func() {
		receiving.Wait()
		close(ids)
		workers.Wait()
		w.leave(ctx)
	}()

	// The rows left when the worker starts are handled at once.
	w.scan(ctx, 0, feed)

	ticker := time.NewTicker(w.cfg.StaleInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case batch := <-received:
			for _, id := range batch {
				if !feed(id) {
					return
				}
			}
		case <-ticker.C:
			w.scan(ctx, w.cfg.StaleAge, feed)
			w.purge(ctx)
		}
	}
}

// receive sends the ids the receiver hands the worker to out until ctx is
// done.
func (w *InboxWorker) receive(ctx context.Context, out chan<- []string) {
	retry := time.NewTimer(0)
	defer retry.Stop()

	for ctx.Err() == nil {
		ids, err := w.receiver.Receive(ctx, w.cfg.ID)
		if err != nil {
			if ctx.Err() != nil {
				return
			}

			w.log.Warn("inbox: receiving rows; the scans find them meanwhile", "error", err)
			retry.Reset(inboxReceiveRetry)

			select {
			case <-ctx.Done():
				return
			case <-retry.C:
			}

			continue
		}

		if len(ids) == 0 {
			continue
		}

		select {
		case out <- ids:
		case <-ctx.Done():
			return
		}
	}
}

// scan feeds the outstanding rows pending for minAge at least to feed,
// oldest first, until feed refuses one.
func (w *InboxWorker) scan(ctx context.Context, minAge time.Duration, feed func(string) bool) {
	after := ""
	for {
		ids, err := w.store.Outstanding(ctx, minAge, after, inboxScanPage)
		if err != nil {
			if ctx.Err() == nil {
				w.log.Error("inbox: scanning for outstanding rows", "error", err)
			}

			return
		}

		for _, id := range ids {
			if !feed(id) {
				return
			}
		}

		if len(ids) < inboxScanPage {
			return
		}

		after = ids[len(ids)-1]
	}
}

// purge deletes the failed rows older than the retention.
func (w *InboxWorker) purge(ctx context.Context) {
	if w.cfg.FailedRetention < 0 {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, inboxStaleScanPurgeTimeout)
	defer cancel()

	n, err := w.store.PurgeFailed(ctx, w.cfg.FailedRetention)
	switch {
	case err != nil && ctx.Err() == nil:
		w.log.Error("inbox: purging failed rows", "error", err)
	case n > 0:
		w.log.Info("inbox: purged failed rows", "rows", n, "retention", w.cfg.FailedRetention)
	}
}

// Drain handles every outstanding row, one after the other, until none is
// left: also those the rows handled write. It is meant for tests.
func (w *InboxWorker) Drain(ctx context.Context) error {
	for {
		ids, err := w.store.Outstanding(ctx, 0, "", inboxScanPage)
		if err != nil {
			return err
		}

		handled := 0
		for _, id := range ids {
			handled += w.process(ctx, id)
		}

		if handled == 0 {
			return nil
		}
	}
}

// process handles the row id if it can claim it, then the rows with its
// order key that waited for it. It returns how many it handled.
func (w *InboxWorker) process(ctx context.Context, id string) int {
	handled := 0

	for id != "" && ctx.Err() == nil {
		row, ok, err := w.store.Claim(ctx, id, w.cfg.ID, w.cfg.ClaimTTL)
		if err != nil {
			w.log.Error("inbox: claiming a row", "inbox_id", id, "error", err)
			return handled
		}

		if !ok {
			// Taken by another worker, waiting for an older row, or gone.
			return handled
		}

		handled++

		w.handle(ctx, row)

		id = ""

		if row.OrderKey != "" {
			next, ok, err := w.store.NextInOrder(ctx, row.OrderKey)
			if err != nil {
				w.log.Error("inbox: reading the next row in order", "order_key", row.OrderKey, "error", err)
			}

			if ok {
				id = next
			}
		}
	}

	return handled
}

// handle handles the claimed row and completes or fails it. The handler
// runs to its end when the worker stops, unless the claim is lost.
func (w *InboxWorker) handle(ctx context.Context, row domain.InboxRow) {
	runCtx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	defer cancel(nil)

	stopRenewing := w.keepClaim(runCtx, row.ID, cancel)

	start := time.Now()
	err := w.dispatch(runCtx, row)

	stopRenewing()

	attrs := []any{"inbox_id", row.ID, "kind", row.Kind, "attempt", row.Attempts, "duration", time.Since(start)}

	if errors.Is(context.Cause(runCtx), ErrInboxClaimLost) {
		w.lost.Add(1)
		w.log.Warn("inbox: lost the claim of a row while handling it; another worker takes it over", attrs...)

		return
	}

	finishCtx, cancelFinish := context.WithTimeout(context.WithoutCancel(ctx), inboxFinishTimeout)
	defer cancelFinish()

	if err != nil {
		if ferr := w.store.Fail(finishCtx, row.ID, w.cfg.ID, err.Error()); ferr != nil {
			w.log.Error("inbox: marking a row failed", append(attrs, "error", ferr)...)
			return
		}

		w.failed.Add(1)
		w.log.Warn("inbox: handling a row failed", append(attrs, "error", err)...)

		return
	}

	if err := w.store.Complete(finishCtx, row.ID, w.cfg.ID); err != nil {
		w.log.Error("inbox: completing a row", append(attrs, "error", err)...)
		return
	}

	w.completed.Add(1)
	w.log.Debug("inbox: handled a row", attrs...)
}

// dispatch hands row to the handler of its kind.
func (w *InboxWorker) dispatch(ctx context.Context, row domain.InboxRow) error {
	for prefix, h := range w.handlers {
		if strings.HasPrefix(row.Kind, prefix) {
			return h.Handle(ctx, row)
		}
	}

	return fmt.Errorf("no handler for inbox rows of kind %q", row.Kind)
}

// keepClaim renews the claim of the row id until the returned stop is
// called; if the claim is lost, it cancels the handling with
// ErrInboxClaimLost.
func (w *InboxWorker) keepClaim(ctx context.Context, id string, cancel context.CancelCauseFunc) (stop func()) {
	done := make(chan struct{})

	var renewing sync.WaitGroup
	renewing.Go(func() {
		t := time.NewTicker(w.cfg.ClaimTTL / inboxClaimRenewalsPerTTL)
		defer t.Stop()

		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
			}

			err := w.store.Extend(ctx, id, w.cfg.ID, w.cfg.ClaimTTL)
			if errors.Is(err, ErrInboxClaimLost) {
				cancel(ErrInboxClaimLost)
				return
			}

			if err != nil {
				w.log.Warn("inbox: renewing a claim", "inbox_id", id, "error", err)
			}
		}
	})

	return func() {
		close(done)
		renewing.Wait()
	}
}
