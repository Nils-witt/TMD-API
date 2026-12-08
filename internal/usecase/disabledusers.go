package usecase

import (
	"context"
	"log/slog"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
)

// disabledUserRetry is how often DisabledUserRelay tries the events it could
// not deliver, e.g. while the message broker is down.
const disabledUserRetry = 15 * time.Second

// DisabledUserRelay delivers the events of users the directory sync
// disabled (unification plan D46, D47): it revokes the user's static API
// and MCP tokens here, then publishes user.disabled, so the other services
// revoke theirs. An event stays in the outbox until both succeeded, so a
// restart or a broker outage only delays it.
//
// The relay runs where the user sync runs (one instance at a time), so an
// event is normally delivered once. It may be delivered twice should an
// instance die between publishing and deleting it; revoking is idempotent.
//
// A user who is disabled and comes back before the event is delivered still
// loses the tokens issued in between, in every service: revoking too much
// is the safe side.
type DisabledUserRelay struct {
	outbox DisabledUserOutbox
	tokens TokenRevoker
	bus    UserEventPublisher
	wake   chan struct{}
	log    *slog.Logger
}

// NewDisabledUserRelay creates a DisabledUserRelay. A nil bus, without a
// message broker, only revokes the tokens here: the other services then
// never learn of disabled users.
func NewDisabledUserRelay(outbox DisabledUserOutbox, tokens TokenRevoker, bus UserEventPublisher, log *slog.Logger) *DisabledUserRelay {
	return &DisabledUserRelay{outbox: outbox, tokens: tokens, bus: bus, wake: make(chan struct{}, 1), log: log}
}

// Wake has Run deliver at once, e.g. after the user sync disabled users.
func (r *DisabledUserRelay) Wake() {
	select {
	case r.wake <- struct{}{}:
	default: // a delivery is pending already
	}
}

// Run delivers the pending events right away and then whenever woken or
// every disabledUserRetry, until ctx is done.
func (r *DisabledUserRelay) Run(ctx context.Context) {
	t := time.NewTicker(disabledUserRetry)
	defer t.Stop()

	for {
		r.DeliverOnce(ctx)

		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-r.wake:
		}
	}
}

// DeliverOnce delivers the pending events in order. It stops at the first
// one that fails, which stays pending for the next run.
func (r *DisabledUserRelay) DeliverOnce(ctx context.Context) {
	pending, err := r.outbox.Pending(ctx)
	if err != nil {
		if ctx.Err() == nil {
			r.log.WarnContext(ctx, "loading disabled users to deliver failed", "error", err)
		}

		return
	}

	for _, e := range pending {
		if !r.deliver(ctx, e) {
			return
		}
	}
}

// deliver revokes e's tokens unless done and publishes e, and reports
// whether e is delivered.
func (r *DisabledUserRelay) deliver(ctx context.Context, e domain.DisabledUserEvent) bool {
	if !e.Revoked && !r.revoke(ctx, e) {
		return false
	}

	if r.bus != nil {
		if !r.bus.Connected() {
			return false // tried again once the broker is back
		}

		if err := r.bus.PublishUserDisabled(ctx, e.DirectoryID, e.At); err != nil {
			r.warn(ctx, "publishing a disabled user failed", e, err)
			return false
		}
	}

	if err := r.outbox.Delete(ctx, e); err != nil {
		r.warn(ctx, "deleting a delivered disabled user event failed", e, err)
		return false
	}

	return true
}

// revoke revokes e's tokens here and reports whether it succeeded.
func (r *DisabledUserRelay) revoke(ctx context.Context, e domain.DisabledUserEvent) bool {
	n, err := r.tokens.RevokeOwner(ctx, e.DirectoryID)
	if err != nil {
		r.warn(ctx, "revoking the tokens of a disabled user failed", e, err)
		return false
	}

	if n > 0 {
		r.log.InfoContext(ctx, "revoked the tokens of a disabled user", "sub", e.DirectoryID, "tokens", n)
	}

	if r.bus == nil {
		return true
	}

	// Not revoking again while the event waits for the broker.
	if err := r.outbox.MarkRevoked(ctx, e); err != nil {
		r.warn(ctx, "recording revoked tokens of a disabled user failed", e, err)
		return false
	}

	return true
}

func (r *DisabledUserRelay) warn(ctx context.Context, msg string, e domain.DisabledUserEvent, err error) {
	if ctx.Err() == nil {
		r.log.WarnContext(ctx, msg, "sub", e.DirectoryID, "error", err)
	}
}
