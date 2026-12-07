package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// changesChannel is the channel audit_notify() announces changes on.
const changesChannel = "entity_changes"

const (
	listenRetryFirst = time.Second
	listenRetryLast  = 30 * time.Second
)

// ChangeSink receives the entity types announced on the changes channel.
type ChangeSink interface {
	Publish(entityType string)
	// Resync is called after the listening connection was re-established,
	// as changes made in between were not announced to it.
	Resync()
}

// ListenChanges holds one pool connection listening on the changes channel
// and passes each announced entity type to sink until ctx is done. A lost
// connection is re-established with exponential backoff.
func ListenChanges(ctx context.Context, pool *pgxpool.Pool, sink ChangeSink, log *slog.Logger) {
	NewChangeListener(pool, sink, log).Run(ctx)
}

// ChangeListener listens on the changes channel (see ListenChanges) and
// reports whether it is connected.
type ChangeListener struct {
	pool      *pgxpool.Pool
	sink      ChangeSink
	log       *slog.Logger
	connected atomic.Bool
}

// NewChangeListener returns a ChangeListener passing the entity types
// announced to sink.
func NewChangeListener(pool *pgxpool.Pool, sink ChangeSink, log *slog.Logger) *ChangeListener {
	return &ChangeListener{pool: pool, sink: sink, log: log}
}

// Connected reports whether the listener is listening now.
func (l *ChangeListener) Connected() bool { return l.connected.Load() }

// Run listens until ctx is done. It is meant to run in its own goroutine.
func (l *ChangeListener) Run(ctx context.Context) {
	defer l.connected.Store(false)

	delay := listenRetryFirst

	for connected := false; ctx.Err() == nil; {
		err := listen(ctx, l.pool, func() {
			if connected {
				l.sink.Resync()
			}

			connected = true
			l.connected.Store(true)

			delay = listenRetryFirst
		}, l.sink.Publish)
		l.connected.Store(false)

		if ctx.Err() != nil {
			return
		}

		l.log.Warn("listening for entity changes", "error", err, "retry_in", delay)

		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}

		delay = min(delay*2, listenRetryLast)
	}
}

func listen(ctx context.Context, pool *pgxpool.Pool, listening func(), publish func(string)) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquiring connection: %w", err)
	}
	// The connection is still listening: close it rather than return it to
	// the pool.
	defer func() {
		_ = conn.Conn().Close(context.WithoutCancel(ctx))
		conn.Release()
	}()

	if _, err := conn.Exec(ctx, "LISTEN "+changesChannel); err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	listening()

	for {
		n, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return fmt.Errorf("waiting for notification: %w", err)
		}

		publish(n.Payload)
	}
}
