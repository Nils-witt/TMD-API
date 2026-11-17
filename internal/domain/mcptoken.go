package domain

import "time"

// MCPTokenPrefix starts every static MCP token, telling it apart from an
// OIDC access token and letting secret scanners spot leaked ones.
const MCPTokenPrefix = "ugmcp_"

// MCPToken is a static token a user created for an MCP client. It acts as
// its owner on POST /api/v1/mcp, limited to the permissions in Scopes. The
// secret is never stored, only its hash.
type MCPToken struct {
	ID string
	// UserID and Username name the owner.
	UserID   string
	Username string
	Name     string
	// Scopes are grantable permission names (GrantablePermissions); the
	// token holds those of them its owner holds.
	Scopes []string
	// FunctionID is the user function the token works as, in the mission
	// scope ScopeID (empty for Global); without one it holds personal
	// permissions only. Never AllPermissionsFunctionID.
	FunctionID string
	ScopeID    string
	// ExpiresAt is nil for a token that never expires.
	ExpiresAt *time.Time
	// LastUsedAt is when the token last authenticated a request, updated at
	// most every few minutes; nil if never.
	LastUsedAt *time.Time
	Meta
}

// Expired reports whether t has expired at now.
func (t MCPToken) Expired(now time.Time) bool {
	return t.ExpiresAt != nil && !now.Before(*t.ExpiresAt)
}

// TokenAuth marks a principal authenticated by a static MCP token.
type TokenAuth struct {
	// ID is the token's ID.
	ID string
	// Scopes limit the principal's permissions (PermissionSet.Intersect).
	Scopes []string
	// FunctionID and ScopeID are the token's user function and mission
	// scope (MCPToken.FunctionID); FunctionID is empty for none.
	FunctionID string
	ScopeID    string
}
