// Package oidc validates OAuth 2.0 JWT access tokens issued by an OpenID
// Connect provider (Authentik) using discovery and the provider's JWKS.
package oidc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// supportedAlgs lists the accepted asymmetric signing algorithms. Symmetric
// (HS*) and "none" tokens are rejected.
var supportedAlgs = []string{
	gooidc.RS256, gooidc.RS384, gooidc.RS512,
	gooidc.ES256, gooidc.ES384, gooidc.ES512,
	gooidc.PS256, gooidc.PS384, gooidc.PS512,
	gooidc.EdDSA,
}

// Options configures a Verifier.
type Options struct {
	Issuer   string
	Audience string
	// ClientID is the audience of back-channel logout tokens, which the
	// provider issues to the client rather than to the API. Empty is
	// Audience.
	ClientID    string
	GroupsClaim string
	// Now overrides the clock (tests only).
	Now func() time.Time
}

// Endpoints are the provider endpoints published via discovery.
type Endpoints struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserinfoEndpoint      string `json:"userinfo_endpoint,omitempty"`
	EndSessionEndpoint    string `json:"end_session_endpoint,omitempty"`
	JWKSURI               string `json:"jwks_uri"`
}

// Verifier implements usecase.TokenVerifier.
type Verifier struct {
	verifier *gooidc.IDTokenVerifier
	// logout verifies back-channel logout tokens (audience ClientID).
	logout      *gooidc.IDTokenVerifier
	endpoints   Endpoints
	groupsClaim string
	now         func() time.Time
}

var _ usecase.TokenVerifier = (*Verifier)(nil)

// NewVerifier performs OIDC discovery against opts.Issuer and returns a
// Verifier. Signing keys are fetched lazily and cached/rotated by go-oidc.
func NewVerifier(ctx context.Context, opts Options) (*Verifier, error) {
	if opts.Audience == "" {
		return nil, errors.New("oidc: audience must not be empty")
	}

	provider, err := gooidc.NewProvider(ctx, opts.Issuer)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery for %q: %w", opts.Issuer, err)
	}

	var ep Endpoints
	if err := provider.Claims(&ep); err != nil {
		return nil, fmt.Errorf("oidc: decoding discovery document: %w", err)
	}

	now := opts.Now
	if now == nil {
		now = time.Now
	}

	groupsClaim := opts.GroupsClaim
	if groupsClaim == "" {
		groupsClaim = "groups"
	}

	clientID := opts.ClientID
	if clientID == "" {
		clientID = opts.Audience
	}

	return &Verifier{
		verifier: provider.Verifier(&gooidc.Config{
			ClientID:             opts.Audience,
			SupportedSigningAlgs: supportedAlgs,
			Now:                  now,
		}),
		logout: provider.Verifier(&gooidc.Config{
			ClientID:             clientID,
			SupportedSigningAlgs: supportedAlgs,
			Now:                  now,
		}),
		endpoints:   ep,
		groupsClaim: groupsClaim,
		now:         now,
	}, nil
}

// Endpoints returns the provider endpoints discovered at startup.
func (v *Verifier) Endpoints() Endpoints {
	return v.endpoints
}

// Verify checks signature, issuer, audience, expiry and not-before of
// rawToken and maps its claims onto a domain.Principal.
func (v *Verifier) Verify(ctx context.Context, rawToken string) (domain.Principal, error) {
	tok, err := v.verifier.Verify(ctx, rawToken)
	if err != nil {
		return domain.Principal{}, fmt.Errorf("%w: %w", domain.ErrUnauthenticated, err)
	}

	var claims map[string]any
	if err := tok.Claims(&claims); err != nil {
		return domain.Principal{}, fmt.Errorf("%w: decoding claims: %w", domain.ErrUnauthenticated, err)
	}

	// go-oidc does not check nbf; do it here (with a small leeway).
	if nbf, ok := claims["nbf"].(float64); ok {
		if v.now().Add(time.Minute).Before(time.Unix(int64(nbf), 0)) {
			return domain.Principal{}, fmt.Errorf("%w: token not valid yet", domain.ErrUnauthenticated)
		}
	}

	return domain.Principal{
		Subject:     tok.Subject,
		Username:    stringClaim(claims, "preferred_username"),
		Email:       stringClaim(claims, "email"),
		Name:        stringClaim(claims, "name"),
		Groups:      stringsClaim(claims, v.groupsClaim),
		ExpiresAt:   tok.Expiry,
		IssuedAt:    tok.IssuedAt,
		ProviderSID: stringClaim(claims, "sid"),
		Claims:      claims,
	}, nil
}

func stringClaim(claims map[string]any, key string) string {
	s, _ := claims[key].(string)
	return s
}

// stringsClaim reads a claim that is either a JSON array of strings or a
// single space-separated string.
func stringsClaim(claims map[string]any, key string) []string {
	out := []string{}

	switch val := claims[key].(type) {
	case []any:
		for _, item := range val {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
	case string:
		out = append(out, strings.Fields(val)...)
	}

	return out
}
