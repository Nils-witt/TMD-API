package kittokens_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"nilswitt.dev/tmd-kit/tokens"
	"nilswitt.dev/tmd-kit/tokens/apitoken"
	"nilswitt.dev/tmd-kit/tokens/mcptoken"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/kittokens"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres/pgtest"
	"nilswitt.dev/tmd-api/internal/usecase"
)

const (
	userJDoe    = "jdoe"
	subJDoe     = "dir-jdoe"
	subDisabled = "dir-gone"
	fnMedic     = "0196f3a0-0000-7000-8000-0000000000f1"
)

var errDown = errors.New("down")

// fakeOwners knows jdoe; every other subject is unknown, as the API's users
// are, and subDisabled is a disabled user.
type fakeOwners struct{ err error }

func (f fakeOwners) AuthenticateSubject(_ context.Context, sub string) (domain.Principal, error) {
	switch {
	case f.err != nil:
		return domain.Principal{}, f.err
	case sub == subJDoe:
		return domain.Principal{Subject: subJDoe, Username: userJDoe, Groups: []string{"medics"}}, nil
	case sub == subDisabled:
		return domain.Principal{}, fmt.Errorf("%w: user is disabled", domain.ErrUnauthenticated)
	default:
		return domain.Principal{}, fmt.Errorf("%w: no user", domain.ErrUnauthenticated)
	}
}

// fakeChoices lets jdoe work as fnMedic, records what it was asked, and
// fails with err.
type fakeChoices struct {
	err error
	got []usecase.SessionChoice
}

func (f *fakeChoices) CheckChoice(_ context.Context, p domain.Principal, c usecase.SessionChoice) (domain.Session, error) {
	f.got = append(f.got, c)

	switch {
	case f.err != nil:
		return domain.Session{}, f.err
	case p.Username != userJDoe || c.FunctionID != fnMedic:
		return domain.Session{}, fmt.Errorf("%w: not a function of yours", domain.ErrForbidden)
	}

	return domain.Session{FunctionID: c.FunctionID}, nil
}

func TestScopes(t *testing.T) {
	t.Parallel()

	var names []string
	for _, s := range kittokens.Scopes() {
		names = append(names, s.Name)
	}

	for _, p := range domain.GrantablePermissions {
		if !slices.Contains(names, p.Name) {
			t.Errorf("permission %s is not grantable", p.Name)
		}
	}

	if !slices.Contains(names, kittokens.FunctionScope) || len(names) != len(domain.GrantablePermissions)+1 {
		t.Errorf("scopes %v", names)
	}
}

func TestFunctionGrant(t *testing.T) {
	t.Parallel()

	if got := kittokens.FunctionGrant(fnMedic, ""); got != "function:"+fnMedic+"@global" {
		t.Errorf("global: %q", got)
	}

	if got := kittokens.FunctionGrant(fnMedic, "s1"); got != "function:"+fnMedic+"@s1" {
		t.Errorf("scope: %q", got)
	}
}

func TestAuthorizer_Held(t *testing.T) {
	t.Parallel()

	grants := []string{domain.PermissionMissionsView, kittokens.FunctionGrant(fnMedic, "")}

	for _, tc := range []struct {
		name    string
		owners  fakeOwners
		owner   string
		wantErr error
	}{
		{name: "known owner holds the grants", owner: subJDoe},
		{name: "disabled owner", owner: subDisabled, wantErr: tokens.ErrUnauthenticated},
		{name: "unknown owner", owner: "user-123", wantErr: tokens.ErrUnauthenticated},
		{name: "service account", owner: "service:units", wantErr: tokens.ErrUnauthenticated},
		{name: "backend failure", owner: subJDoe, owners: fakeOwners{err: errDown}, wantErr: errDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			held, err := kittokens.NewAuthorizer(tc.owners, &fakeChoices{}).Held(t.Context(), tc.owner, grants)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}

				return
			}

			if err != nil || !slices.Equal(held, grants) {
				t.Errorf("held %v, %v", held, err)
			}
		})
	}
}

func TestAuthorizer_CheckGrant(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		owner      string
		scope      string
		choices    fakeChoices
		wantErr    error
		wantChoice *usecase.SessionChoice
	}{
		{name: "a permission", owner: subJDoe, scope: domain.PermissionMissionsView},
		{
			name: "a function the owner works as", owner: subJDoe, scope: kittokens.FunctionGrant(fnMedic, "s1"),
			wantChoice: &usecase.SessionChoice{FunctionID: fnMedic, ScopeID: "s1"},
		},
		{
			name: "global scope", owner: subJDoe, scope: kittokens.FunctionGrant(fnMedic, ""),
			wantChoice: &usecase.SessionChoice{FunctionID: fnMedic},
		},
		{name: "a function the owner may not choose", owner: subJDoe, scope: "function:other@global", wantErr: tokens.ErrInvalid},
		{name: "the all permissions function", owner: subJDoe, scope: "function:all@global", wantErr: tokens.ErrInvalid},
		{name: "unknown scope", owner: subJDoe, scope: kittokens.FunctionGrant(fnMedic, "nope"), choices: fakeChoices{err: domain.ErrInvalidReference}, wantErr: tokens.ErrInvalid},
		{name: "unknown owner", owner: "user-123", scope: kittokens.FunctionGrant(fnMedic, ""), wantErr: tokens.ErrUnauthenticated},
		{name: "backend failure", owner: subJDoe, scope: kittokens.FunctionGrant(fnMedic, ""), choices: fakeChoices{err: errDown}, wantErr: errDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			choices := tc.choices

			err := kittokens.NewAuthorizer(fakeOwners{}, &choices).CheckGrant(t.Context(), tc.owner, tc.scope)
			if tc.wantErr == nil && err != nil || tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}

			if errors.Is(tc.wantErr, errDown) && errors.Is(err, tokens.ErrInvalid) {
				t.Error("a backend failure refused the grant as invalid")
			}

			if tc.wantChoice != nil && (len(choices.got) != 1 || choices.got[0] != *tc.wantChoice) {
				t.Errorf("checked %v, want %v", choices.got, *tc.wantChoice)
			}
		})
	}
}

func TestAuthorizer_CheckGrants(t *testing.T) {
	t.Parallel()

	a := kittokens.NewAuthorizer(fakeOwners{}, &fakeChoices{})

	one := []string{domain.PermissionMissionsView, kittokens.FunctionGrant(fnMedic, "")}
	if err := a.CheckGrants(t.Context(), subJDoe, one); err != nil {
		t.Errorf("one function: %v", err)
	}

	two := append(slices.Clone(one), kittokens.FunctionGrant(fnMedic, "s1"))
	if err := a.CheckGrants(t.Context(), subJDoe, two); !errors.Is(err, tokens.ErrInvalid) {
		t.Errorf("two functions: %v, want ErrInvalid", err)
	}
}

// newServices returns the token services on a throwaway database, with
// MCP tokens authorized by a over fakeOwners. Skipped without Docker.
func newServices(t *testing.T) (*apitoken.Service, *mcptoken.Service) {
	t.Helper()

	pool := pgtest.NewPool(t)

	mcp, err := mcptoken.New(pool, mcptoken.Options{
		Service: domain.ServiceName, Scopes: kittokens.Scopes(), Authorizer: kittokens.NewAuthorizer(fakeOwners{}, &fakeChoices{}),
	})
	if err != nil {
		t.Fatal(err)
	}

	return apitoken.New(pool, domain.ServiceName, nil), mcp
}

func TestAuthenticator(t *testing.T) {
	t.Parallel()

	api, mcp := newServices(t)
	authn := kittokens.NewAuthenticator(api, mcp, fakeOwners{})
	ctx := t.Context()

	issueAPI := func(owner string) string {
		t.Helper()

		_, secret, err := api.Issue(ctx, apitoken.Spec{Owner: owner, Name: "script", CreatedBy: owner})
		if err != nil {
			t.Fatal(err)
		}

		return secret
	}

	t.Run("api token acts as its owner", func(t *testing.T) {
		t.Parallel()

		p, err := authn.AuthenticateAPIToken(ctx, issueAPI(subJDoe))
		if err != nil || p.Username != userJDoe || p.Subject != subJDoe || p.APITokenID == "" || p.Token != nil {
			t.Errorf("principal %+v, %v", p, err)
		}
	})

	t.Run("refused api tokens", func(t *testing.T) {
		t.Parallel()

		for name, raw := range map[string]string{
			"disabled owner":  issueAPI(subDisabled),
			"service account": issueAPI("service:units"),
			"unknown token":   "tmd_api_api_" + "0123456789012345678901234567890123456789012",
			"mcp token":       "tmd_api_mcp_" + "0123456789012345678901234567890123456789012",
		} {
			if _, err := authn.AuthenticateAPIToken(ctx, raw); !errors.Is(err, domain.ErrUnauthenticated) {
				t.Errorf("%s: err = %v, want ErrUnauthenticated", name, err)
			}
		}
	})

	t.Run("mcp token carries its grants", func(t *testing.T) {
		t.Parallel()

		_, secret, err := mcp.Issue(ctx, mcptoken.Spec{
			Owner: subJDoe, Name: "claude", CreatedBy: subJDoe,
			Scopes: []string{domain.PermissionMissionsView, kittokens.FunctionGrant(fnMedic, "")},
		})
		if err != nil {
			t.Fatal(err)
		}

		p, err := authn.AuthenticateMCPToken(ctx, secret)
		if err != nil || p.Username != userJDoe || p.Token == nil {
			t.Fatalf("principal %+v, %v", p, err)
		}

		if !slices.Equal(p.Token.Scopes, []string{domain.PermissionMissionsView}) || p.Token.FunctionID != fnMedic || p.Token.ScopeID != "" {
			t.Errorf("token %+v", *p.Token)
		}
	})

	t.Run("mcp tokens refused without mcp", func(t *testing.T) {
		t.Parallel()

		if _, err := kittokens.NewAuthenticator(api, nil, fakeOwners{}).AuthenticateMCPToken(ctx, "tmd_api_mcp_x"); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Errorf("err = %v, want ErrUnauthenticated", err)
		}
	})
}
