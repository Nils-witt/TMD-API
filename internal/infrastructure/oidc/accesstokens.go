// Package oidc authenticates the provider's access tokens for the use cases:
// tmd-kit's oidcauth verifies them, and this package maps them onto
// domain principals.
package oidc

import (
	"context"
	"fmt"

	"nilswitt.dev/tmd-kit/oidcauth"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// TokenVerifier verifies access tokens (*oidcauth.Verifier).
type TokenVerifier interface {
	Verify(ctx context.Context, rawToken string) (oidcauth.Principal, error)
}

// AccessTokens implements usecase.TokenVerifier.
type AccessTokens struct {
	verifier TokenVerifier
}

var _ usecase.TokenVerifier = (*AccessTokens)(nil)

// NewAccessTokens returns AccessTokens verifying with v.
func NewAccessTokens(v TokenVerifier) *AccessTokens {
	return &AccessTokens{verifier: v}
}

// Verify checks rawToken and returns its principal. Failures wrap
// domain.ErrUnauthenticated.
func (a *AccessTokens) Verify(ctx context.Context, rawToken string) (domain.Principal, error) {
	p, err := a.verifier.Verify(ctx, rawToken)
	if err != nil {
		return domain.Principal{}, fmt.Errorf("%w: %w", domain.ErrUnauthenticated, err)
	}
	// The API has no read-only routes yet, so it configures no read-only
	// issuers; refusing their tokens keeps a misconfiguration from granting
	// them full access.
	if p.ReadOnly {
		return domain.Principal{}, fmt.Errorf("%w: tokens of read-only issuers are not accepted", domain.ErrUnauthenticated)
	}

	return domain.Principal{
		Subject:     p.Subject,
		Username:    p.Username,
		Email:       p.Email,
		Name:        p.Name,
		Groups:      p.Groups,
		ExpiresAt:   p.ExpiresAt,
		IssuedAt:    p.IssuedAt,
		ProviderSID: p.SID,
		Claims:      p.Claims,
	}, nil
}
