// Package kittokens adapts tmd-kit's static tokens to the API. tmd-kit
// stores and checks the static API tokens ("tmd_api_api_…") and MCP tokens
// ("tmd_api_mcp_…"); this package makes their owners, OIDC subjects, the
// API's users (domain.Principal) and defines what an MCP token may be
// granted.
//
// An MCP token is granted grantable permission names, and at most one user
// function to work as ("function:{id}@{scope}"). Like a session, it holds
// only those of the permissions its owner holds at the time of a request:
// usecase.IdentityService.Access applies that cap on every request, and
// refuses a token whose user function the owner may no longer choose.
package kittokens

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"nilswitt.dev/tmd-kit/tokens"
	"nilswitt.dev/tmd-kit/tokens/apitoken"
	"nilswitt.dev/tmd-kit/tokens/mcptoken"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// FunctionScope is the MCP grant to work as the user function {id} in the
// mission scope {scope}: a scope's ID, or "global".
const FunctionScope = "function:{id}@{scope}"

const functionPrefix = "function:"

// Owners authenticates the owner of a token by its OIDC subject
// (usecase.AuthService.AuthenticateSubject). Unknown and disabled users are
// errors wrapping domain.ErrUnauthenticated.
type Owners interface {
	AuthenticateSubject(ctx context.Context, sub string) (domain.Principal, error)
}

// Choices checks that a user may work as a user function in a scope
// (usecase.IdentityService.CheckChoice).
type Choices interface {
	CheckChoice(ctx context.Context, p domain.Principal, c usecase.SessionChoice) (domain.Session, error)
}

// Scopes returns what an MCP token of the API may be granted.
func Scopes() []mcptoken.Scope {
	out := make([]mcptoken.Scope, 0, len(domain.GrantablePermissions)+1)
	for _, p := range domain.GrantablePermissions {
		out = append(out, mcptoken.Scope{Name: p.Name, Description: p.Description})
	}

	return append(out, mcptoken.Scope{
		Name: FunctionScope,
		Description: `Work as the user function {id} in the mission scope {scope} (a scope's ID, or "global"), ` +
			"as a session does. At most one per token, and never the All permissions function.",
	})
}

// FunctionGrant returns the grant to work as the user function functionID
// in the scope scopeID (empty for Global).
func FunctionGrant(functionID, scopeID string) string {
	if scopeID == "" {
		scopeID = domain.MissionScopeGlobal
	}

	return functionPrefix + functionID + "@" + scopeID
}

// parseFunction returns the user function and scope (empty for Global) of
// a function grant; ok is false for any other grant.
func parseFunction(grant string) (functionID, scopeID string, ok bool) {
	rest, ok := strings.CutPrefix(grant, functionPrefix)
	if !ok {
		return "", "", false
	}

	functionID, scopeID, _ = strings.Cut(rest, "@")
	if scopeID == domain.MissionScopeGlobal {
		scopeID = ""
	}

	return functionID, scopeID, true
}

// owner authenticates the owner of a token. The API has no service
// accounts, so a token of one never authenticates. Failures to authenticate
// wrap both tokens.ErrUnauthenticated and domain.ErrUnauthenticated.
func owner(ctx context.Context, owners Owners, sub string) (domain.Principal, error) {
	if tokens.OwnerKindOf(sub) != tokens.OwnerUser {
		return domain.Principal{}, fmt.Errorf("%w: %w: the API has no service accounts",
			tokens.ErrUnauthenticated, domain.ErrUnauthenticated)
	}

	p, err := owners.AuthenticateSubject(ctx, sub)
	if errors.Is(err, domain.ErrUnauthenticated) {
		return domain.Principal{}, fmt.Errorf("%w: %w", tokens.ErrUnauthenticated, err)
	}

	return p, err
}

// Authorizer is the mcptoken.Authorizer of the API. It is safe for
// concurrent use.
type Authorizer struct {
	owners  Owners
	choices Choices
}

var (
	_ mcptoken.Authorizer      = (*Authorizer)(nil)
	_ mcptoken.GrantChecker    = (*Authorizer)(nil)
	_ mcptoken.GrantSetChecker = (*Authorizer)(nil)
)

// NewAuthorizer returns the Authorizer checking owners with owners and
// their user functions with choices.
func NewAuthorizer(owners Owners, choices Choices) *Authorizer {
	return &Authorizer{owners: owners, choices: choices}
}

// Held returns every grant of a known, enabled owner: the cap by the
// owner's current rights is applied per request (see the package doc), as
// it is for sessions.
func (a *Authorizer) Held(ctx context.Context, sub string, scopes []string) ([]string, error) {
	if _, err := owner(ctx, a.owners, sub); err != nil {
		return nil, err
	}

	return scopes, nil
}

// CheckGrant refuses a user function grant the owner may not work as.
func (a *Authorizer) CheckGrant(ctx context.Context, sub, scope string) error {
	functionID, scopeID, ok := parseFunction(scope)
	if !ok {
		return nil
	}

	if functionID == domain.AllPermissionsFunctionID {
		return fmt.Errorf("%w: an MCP token cannot work as the All permissions function", tokens.ErrInvalid)
	}

	p, err := owner(ctx, a.owners, sub)
	if err != nil {
		return err
	}

	_, err = a.choices.CheckChoice(ctx, p, usecase.SessionChoice{FunctionID: functionID, ScopeID: scopeID})
	if errors.Is(err, domain.ErrForbidden) || errors.Is(err, domain.ErrInvalid) || errors.Is(err, domain.ErrInvalidReference) {
		return fmt.Errorf("%w: %w", tokens.ErrInvalid, err)
	}

	return err
}

// CheckGrants refuses more than one user function on a token: a request
// works as one function, as in a session.
func (a *Authorizer) CheckGrants(_ context.Context, _ string, scopes []string) error {
	functions := 0

	for _, sc := range scopes {
		if _, _, ok := parseFunction(sc); ok {
			functions++
		}
	}

	if functions > 1 {
		return fmt.Errorf("%w: an MCP token works as at most one user function", tokens.ErrInvalid)
	}

	return nil
}

// Authenticator authenticates the API's static tokens as their owners. It
// is safe for concurrent use.
type Authenticator struct {
	api    *apitoken.Service
	mcp    *mcptoken.Service
	owners Owners
}

// NewAuthenticator returns the Authenticator of api's and mcp's tokens. mcp
// is nil when MCP is disabled: MCP tokens are then refused.
func NewAuthenticator(api *apitoken.Service, mcp *mcptoken.Service, owners Owners) *Authenticator {
	return &Authenticator{api: api, mcp: mcp, owners: owners}
}

// AuthenticateAPIToken returns the principal of the owner of the static API
// token raw, which acts as its owner. Failures wrap
// domain.ErrUnauthenticated unless a backend failed.
func (a *Authenticator) AuthenticateAPIToken(ctx context.Context, raw string) (domain.Principal, error) {
	t, err := a.api.Authenticate(ctx, raw)
	if err != nil {
		return domain.Principal{}, unauthenticated(err)
	}

	p, err := owner(ctx, a.owners, t.Owner)
	if err != nil {
		return domain.Principal{}, err
	}

	p.APITokenID = t.ID
	if t.ExpiresAt != nil {
		p.ExpiresAt = *t.ExpiresAt
	}

	return p, nil
}

// AuthenticateMCPToken returns the principal of the owner of the MCP token
// raw, limited to the token's grants (domain.Principal.Token). Failures
// wrap domain.ErrUnauthenticated unless a backend failed.
func (a *Authenticator) AuthenticateMCPToken(ctx context.Context, raw string) (domain.Principal, error) {
	if a.mcp == nil {
		return domain.Principal{}, fmt.Errorf("%w: MCP is disabled", domain.ErrUnauthenticated)
	}

	t, err := a.mcp.Authenticate(ctx, raw)
	if err != nil {
		return domain.Principal{}, unauthenticated(err)
	}

	p, err := owner(ctx, a.owners, t.Owner)
	if err != nil {
		return domain.Principal{}, err
	}

	auth := &domain.TokenAuth{ID: t.ID, Scopes: make([]string, 0, len(t.Scopes))}

	for _, sc := range t.Scopes {
		if functionID, scopeID, ok := parseFunction(sc); ok {
			auth.FunctionID, auth.ScopeID = functionID, scopeID
			continue
		}

		auth.Scopes = append(auth.Scopes, sc)
	}

	p.Token = auth
	if t.ExpiresAt != nil {
		p.ExpiresAt = *t.ExpiresAt
	}

	return p, nil
}

// unauthenticated adds domain.ErrUnauthenticated to a token the kit
// refused; backend failures stay as they are.
func unauthenticated(err error) error {
	if errors.Is(err, tokens.ErrUnauthenticated) && !errors.Is(err, domain.ErrUnauthenticated) {
		return fmt.Errorf("%w: %w", domain.ErrUnauthenticated, err)
	}

	return err
}
