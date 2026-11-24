package domain

import "context"

// Caller is who a request acts for, beyond its username (WithActor) and its
// permissions (WithPermissions): its directory groups and whether it is a
// member of the admin group.
type Caller struct {
	Groups []string
	Admin  bool
}

type callerKey struct{}

// WithCaller returns a copy of ctx carrying the caller c.
func WithCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// CallerFrom returns the caller stored by WithCaller, or the zero Caller (no
// groups, not an admin).
func CallerFrom(ctx context.Context) Caller {
	c, _ := ctx.Value(callerKey{}).(Caller)
	return c
}
