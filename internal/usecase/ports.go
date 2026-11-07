// Package usecase contains the application's use cases and the ports
// (interfaces) they depend on. Infrastructure implements these ports.
package usecase

import (
	"context"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// TokenVerifier validates a raw bearer access token and returns the caller.
// Implementations must return an error wrapping domain.ErrUnauthenticated for
// any invalid token.
type TokenVerifier interface {
	Verify(ctx context.Context, rawToken string) (domain.Principal, error)
}
