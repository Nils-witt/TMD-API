// Package domain holds the core types of the application. It has no
// dependencies on frameworks or infrastructure.
package domain

import (
	"errors"
	"slices"
	"time"
)

// ErrUnauthenticated is returned when a caller could not be authenticated.
var ErrUnauthenticated = errors.New("unauthenticated")

// Principal is the authenticated caller, derived from a validated access token
// or from a proxy-supplied client certificate subject.
type Principal struct {
	Subject   string    `json:"sub"`
	Username  string    `json:"username,omitempty"`
	Email     string    `json:"email,omitempty"`
	Name      string    `json:"name,omitempty"`
	Groups    []string  `json:"groups"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
	// IssuedAt (iat) and ProviderSID (sid, the provider session) of the
	// access token, which a ProviderLogout revokes by; zero for proxy auth
	// and MCP tokens.
	IssuedAt    time.Time `json:"-"`
	ProviderSID string    `json:"-"`
	// AuthTime is when the user last entered their credentials at the
	// provider (auth_time), which issuing static tokens asks for; zero if
	// unknown.
	AuthTime time.Time `json:"-"`
	// Claims holds all raw claims of the validated token (nil for proxy auth).
	Claims map[string]any `json:"-"`
	// Token is set when the caller authenticated with a static MCP token,
	// whose scopes limit its permissions; nil otherwise.
	Token *TokenAuth `json:"-"`
	// APITokenID is set when the caller authenticated with a static API
	// token (tmd-kit apitoken), which acts as its owner.
	APITokenID string `json:"-"`
	// ReadOnly is set for the access tokens of a read-only issuer
	// (OIDC_READONLY_ISSUERS): the delivery layer lets them only read.
	ReadOnly bool `json:"read_only,omitempty"`
	// OfflinePass is set with ReadOnly for an offline pass, which only a
	// read-only cache accepts.
	OfflinePass bool `json:"-"`
	// Screen is set, with ReadOnly, for a screen: no user, but a browser that
	// may read what its link allows. It has no username, so nothing can be
	// changed on its behalf.
	Screen *Screen `json:"-"`
}

// PersonalOnly reports whether the principal has its personal permissions
// only and no sessions: that of a read-only issuer. The holder of an offline
// pass works as a user function like anyone, at an instance nobody can
// change.
func (p Principal) PersonalOnly() bool { return p.ReadOnly && !p.OfflinePass }

// InGroup reports whether the principal is a member of group.
func (p Principal) InGroup(group string) bool {
	return slices.Contains(p.Groups, group)
}

// ServiceName is the API's short name among the TMD services: its static
// tokens start with "tmd_api_api_" and "tmd_api_mcp_" (tmd-kit tokens).
const ServiceName = "api"

// TokenAuth marks a principal authenticated by a static MCP token.
type TokenAuth struct {
	// ID is the token's ID.
	ID string
	// Scopes limit the principal's permissions (PermissionSet.Intersect).
	Scopes []string
	// FunctionID and ScopeID are the user function the token works as and
	// its mission scope (empty for Global); FunctionID is empty for none.
	FunctionID string
	ScopeID    string
}
