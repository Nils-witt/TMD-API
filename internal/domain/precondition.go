package domain

import (
	"context"
	"errors"
	"time"
)

// ErrPreconditionFailed means the entity was changed since the version the
// caller based its change on (If-Match): the change is rejected so it does
// not silently overwrite someone else's.
var ErrPreconditionFailed = errors.New("precondition failed: the entity was changed in the meantime")

// Precondition makes writes to one entity conditional on its version: they
// fail with ErrPreconditionFailed unless the entity's updated_at, truncated
// to milliseconds, is one of UpdatedAt.
type Precondition struct {
	// EntityID is the id of the entity the condition applies to; writes to
	// other entities in the same transaction are unconditional.
	EntityID string
	// UpdatedAt are the acceptable versions (any one matches).
	UpdatedAt []time.Time
}

type preconditionKey struct{}

// WithPrecondition returns a copy of ctx whose writes are conditional on p.
func WithPrecondition(ctx context.Context, p Precondition) context.Context {
	return context.WithValue(ctx, preconditionKey{}, p)
}

// PreconditionFrom returns the precondition stored by WithPrecondition.
func PreconditionFrom(ctx context.Context) (Precondition, bool) {
	p, ok := ctx.Value(preconditionKey{}).(Precondition)
	return p, ok && p.EntityID != "" && len(p.UpdatedAt) > 0
}
