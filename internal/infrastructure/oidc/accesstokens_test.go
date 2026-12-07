package oidc_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"nilswitt.dev/tmd-kit/oidcauth"
	"nilswitt.dev/tmd-kit/oidcauth/oidctest"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/oidc"
)

const clientID = "spa-client"

func TestAccessTokens_Verify(t *testing.T) {
	t.Parallel()

	p := oidctest.New(t, clientID)

	v, err := oidcauth.New(t.Context(), oidcauth.Options{Issuer: p.Issuer(), Audience: clientID})
	if err != nil {
		t.Fatal(err)
	}

	claims := p.Claims()
	claims["sid"] = "session-1"

	got, err := oidc.NewAccessTokens(v).Verify(t.Context(), p.Token(t, claims))
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}

	if got.Subject != "user-123" || got.Username != "jdoe" || got.Email != "jdoe@example.com" ||
		got.Name != "Jane Doe" || got.ProviderSID != "session-1" {
		t.Errorf("principal: %+v", got)
	}

	if !slices.Equal(got.Groups, []string{"users", "admins"}) {
		t.Errorf("groups = %v", got.Groups)
	}

	if got.ExpiresAt.IsZero() || got.IssuedAt.IsZero() || got.Claims["iss"] != p.Issuer() {
		t.Errorf("times or claims missing: %+v", got)
	}

	if _, err := oidc.NewAccessTokens(v).Verify(t.Context(), "garbage"); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("invalid token: %v", err)
	}
}

// fakeVerifier returns a fixed principal.
type fakeVerifier struct{ p oidcauth.Principal }

func (f fakeVerifier) Verify(context.Context, string) (oidcauth.Principal, error) { return f.p, nil }

func TestAccessTokens_VerifyRefusesReadOnlyIssuers(t *testing.T) {
	t.Parallel()

	v := fakeVerifier{p: oidcauth.Principal{Subject: "s", Username: "u", ReadOnly: true, ExpiresAt: time.Now().Add(time.Hour)}}

	if _, err := oidc.NewAccessTokens(v).Verify(t.Context(), "token"); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatalf("read-only principal accepted: %v", err)
	}
}
