package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// DisabledUserOutbox is the outbox of the user.disabled events, which
// UserRepository.Disable fills.
type DisabledUserOutbox struct {
	pool *pgxpool.Pool
}

var _ usecase.DisabledUserOutbox = (*DisabledUserOutbox)(nil)

// NewDisabledUserOutbox creates a DisabledUserOutbox.
func NewDisabledUserOutbox(pool *pgxpool.Pool) *DisabledUserOutbox {
	return &DisabledUserOutbox{pool: pool}
}

func scanDisabledUserEvent(row pgx.Row) (domain.DisabledUserEvent, error) {
	var e domain.DisabledUserEvent
	if err := row.Scan(&e.DirectoryID, &e.At, &e.Revoked); err != nil {
		return domain.DisabledUserEvent{}, fmt.Errorf("scanning disabled user event: %w", err)
	}

	return e, nil
}

// Pending returns the events still to deliver, oldest first.
func (o *DisabledUserOutbox) Pending(ctx context.Context) ([]domain.DisabledUserEvent, error) {
	rows, err := o.pool.Query(ctx,
		`SELECT directory_id, disabled_at, revoked_at IS NOT NULL FROM disabled_user_events ORDER BY disabled_at`)

	return collect(rows, err, scanDisabledUserEvent, "disabled user events")
}

// MarkRevoked records that e's tokens are revoked. It changes nothing once
// the user was disabled again: that later event revokes anew.
func (o *DisabledUserOutbox) MarkRevoked(ctx context.Context, e domain.DisabledUserEvent) error {
	if _, err := o.pool.Exec(ctx,
		`UPDATE disabled_user_events SET revoked_at = now() WHERE directory_id = $1 AND disabled_at = $2`,
		e.DirectoryID, e.At); err != nil {
		return fmt.Errorf("recording revoked tokens of a disabled user: %w", err)
	}

	return nil
}

// Delete forgets the delivered event e, but not a later one of the same
// user.
func (o *DisabledUserOutbox) Delete(ctx context.Context, e domain.DisabledUserEvent) error {
	if _, err := o.pool.Exec(ctx,
		`DELETE FROM disabled_user_events WHERE directory_id = $1 AND disabled_at = $2`, e.DirectoryID, e.At); err != nil {
		return fmt.Errorf("deleting a delivered disabled user event: %w", err)
	}

	return nil
}
