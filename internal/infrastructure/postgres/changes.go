package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// changesChannel is the channel audit_notify() announces changes on.
const changesChannel = "entity_changes"

const (
	listenRetryMin = time.Second
	listenRetryMax = 30 * time.Second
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
	delay := listenRetryMin
	for connected := false; ctx.Err() == nil; {
		err := listen(ctx, pool, func() {
			if connected {
				sink.Resync()
			}
			connected = true
			delay = listenRetryMin
		}, sink.Publish)
		if ctx.Err() != nil {
			return
		}
		log.Warn("listening for entity changes", "error", err, "retry_in", delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, listenRetryMax)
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
