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
	// Claims holds all raw claims of the validated token (nil for proxy auth).
	Claims map[string]any `json:"-"`
	// Token is set when the caller authenticated with a static MCP token,
	// whose scopes limit its permissions; nil otherwise.
	Token *TokenAuth `json:"-"`
	// ReadOnly is set for the access tokens of a read-only issuer
	// (OIDC_READONLY_ISSUERS): the delivery layer lets them only read.
	ReadOnly bool `json:"read_only,omitempty"`
}

// InGroup reports whether the principal is a member of group.
func (p Principal) InGroup(group string) bool {
	return slices.Contains(p.Groups, group)
}
