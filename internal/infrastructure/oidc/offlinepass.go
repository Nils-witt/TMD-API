package oidc

import (
	"context"
	"errors"
	"fmt"

	"nilswitt.dev/tmd-kit/oidcauth"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// CacheTokens verifies the tokens a read-only cache accepts: offline passes
// and access tokens.
type CacheTokens struct {
	passes TokenVerifier
	access *AccessTokens
}

var _ usecase.TokenVerifier = (*CacheTokens)(nil)

// NewCacheTokens returns CacheTokens. passes must accept offline passes only
// (*offlinepass.Verifier without Options.OIDC), as whoever it accepts is
// marked as holding one.
func NewCacheTokens(passes, access TokenVerifier) *CacheTokens {
	return &CacheTokens{passes: passes, access: NewAccessTokens(access)}
}

// Verify checks rawToken and returns its principal, with OfflinePass set for
// a pass. A token that is not accepted wraps domain.ErrUnauthenticated.
func (c *CacheTokens) Verify(ctx context.Context, rawToken string) (domain.Principal, error) {
	p, err := c.passes.Verify(ctx, rawToken)

	switch {
	case err == nil:
		out := principal(p)
		out.OfflinePass = true

		return out, nil
	case !errors.Is(err, oidcauth.ErrUnauthenticated):
		return domain.Principal{}, fmt.Errorf("verifying an offline pass: %w", err)
	}

	// A pass that was refused is no access token either.
	out, accessErr := c.access.Verify(ctx, rawToken)
	if accessErr != nil {
		return domain.Principal{}, fmt.Errorf("%w; as an offline pass: %w", accessErr, err)
	}

	return out, nil
}
