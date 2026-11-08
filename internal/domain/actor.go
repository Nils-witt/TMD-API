package domain

import (
	"context"
	"errors"
)

// SystemActor is the actor recorded for changes made by the application
// itself (e.g. the periodic LDAP sync) rather than on behalf of a user.
const SystemActor = "system"

// ErrNoActor is returned when a write is attempted without an acting user in
// the context.
var ErrNoActor = errors.New("no acting user in context")

type actorKey struct{}

// WithActor returns a copy of ctx carrying the username that changes made
// with it are attributed to (created_by, updated_by, audit log).
func WithActor(ctx context.Context, username string) context.Context {
	return context.WithValue(ctx, actorKey{}, username)
}

// ActorFrom returns the acting username stored by WithActor. ok is false when
// none (or an empty one) is set.
func ActorFrom(ctx context.Context) (username string, ok bool) {
	username, _ = ctx.Value(actorKey{}).(string)
	return username, username != ""
}
