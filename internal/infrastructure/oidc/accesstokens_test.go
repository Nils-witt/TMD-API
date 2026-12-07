package oidc_test

import (
	"errors"
	"slices"
	"testing"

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

func TestAccessTokens_VerifyMarksReadOnlyIssuers(t *testing.T) {
	t.Parallel()

	main := oidctest.New(t, clientID)
	trusted := oidctest.New(t, clientID)
	readOnly := oidctest.New(t, "other-app")

	v, err := oidcauth.New(t.Context(), oidcauth.Options{
		Issuer: main.Issuer(), Audience: clientID,
		TrustedIssuers: []string{trusted.Issuer()}, ReadOnlyIssuers: []string{readOnly.Issuer()},
	})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name         string
		provider     *oidctest.Provider
		wantReadOnly bool
	}{
		{name: "provider", provider: main},
		{name: "trusted issuer", provider: trusted},
		// A read-only issuer's tokens count whatever their audience.
		{name: "read-only issuer", provider: readOnly, wantReadOnly: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := oidc.NewAccessTokens(v).Verify(t.Context(), tc.provider.Token(t, tc.provider.Claims()))
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}

			if got.ReadOnly != tc.wantReadOnly {
				t.Errorf("ReadOnly = %v, want %v", got.ReadOnly, tc.wantReadOnly)
			}
		})
	}
}
