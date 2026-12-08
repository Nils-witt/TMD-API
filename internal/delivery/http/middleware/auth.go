// Package middleware contains gin middleware for the HTTP delivery layer.
package middleware

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-kit/auth"
	"nilswitt.dev/tmd-kit/oidcauth"
	"nilswitt.dev/tmd-kit/tokens"
	"nilswitt.dev/tmd-kit/tokens/tokenhttp"

	"nilswitt.dev/tmd-api/internal/delivery/http/problem"
	"nilswitt.dev/tmd-api/internal/dn"
	"nilswitt.dev/tmd-api/internal/domain"
)

const principalKey = "auth.principal"

var errInvalidSubject = errors.New("invalid client certificate subject")

// Authenticator authenticates callers. Implementations must return an error
// wrapping domain.ErrUnauthenticated when the caller is not allowed in; any
// other error is treated as a backend failure.
type Authenticator interface {
	AuthenticateBearer(ctx context.Context, rawToken string) (domain.Principal, error)
	AuthenticateUsername(ctx context.Context, username string) (domain.Principal, error)
}

// TokenAuthenticator authenticates the API's static tokens, tmd-kit's
// "tmd_api_api_…" and "tmd_api_mcp_…" (kittokens.Authenticator). Errors
// must wrap domain.ErrUnauthenticated when the token is not accepted; any
// other error is treated as a backend failure.
type TokenAuthenticator interface {
	AuthenticateAPIToken(ctx context.Context, rawToken string) (domain.Principal, error)
	AuthenticateMCPToken(ctx context.Context, rawToken string) (domain.Principal, error)
}

// The prefixes of the API's static tokens.
var (
	apiTokenPrefix = tokens.Prefix(domain.ServiceName, tokens.KindAPI)
	mcpTokenPrefix = tokens.Prefix(domain.ServiceName, tokens.KindMCP)
)

// Authenticate identifies the caller and stores the resulting
// domain.Principal in the context.
//
// If proxy authentication is enabled and a trusted proxy forwarded the
// client certificate subject DN (see ProxyAuth), the first CN is used as
// username, and on any failure the request is rejected without falling back
// to the Authorization header. Otherwise "Authorization: Bearer <token>" is
// required: an OIDC access token, or a static API token of static (nil
// accepts none). MCP tokens are rejected; only AuthenticateMCP accepts them.
func Authenticate(a Authenticator, proxy ProxyAuth, static TokenAuthenticator) gin.HandlerFunc {
	return authenticate(a, proxy, static, false)
}

// AuthenticateMCP is Authenticate for the MCP endpoint: it accepts the MCP
// tokens of static instead of its API tokens, as tmd-kit does. The principal
// of an MCP token carries its grants (domain.Principal.Token), which
// Permissions applies.
func AuthenticateMCP(a Authenticator, proxy ProxyAuth, static TokenAuthenticator) gin.HandlerFunc {
	return authenticate(a, proxy, static, true)
}

func authenticate(a Authenticator, proxy ProxyAuth, static TokenAuthenticator, mcp bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if v, ok := proxy.Subject(c.Request); ok {
			authenticateProxy(c, a, v)
			return
		}

		raw, ok := bearerToken(c.GetHeader("Authorization"))
		if !ok {
			c.Header("WWW-Authenticate", `Bearer`)
			problem.Write(c, http.StatusUnauthorized, "missing bearer token")

			return
		}

		method, refused := bearerMethod(raw, static, mcp)
		if refused != "" {
			c.Header("WWW-Authenticate", `Bearer error="invalid_token"`)
			problem.Write(c, http.StatusUnauthorized, refused)

			return
		}

		var (
			p   domain.Principal
			err error
		)

		switch method {
		case auth.MethodAPIToken:
			p, err = static.AuthenticateAPIToken(c.Request.Context(), raw)
		case auth.MethodMCPToken:
			p, err = static.AuthenticateMCPToken(c.Request.Context(), raw)
		case auth.MethodOIDC:
			p, err = a.AuthenticateBearer(c.Request.Context(), raw)
		default:
			// Fails closed should bearerMethod ever name another method.
			err = fmt.Errorf("authenticating a bearer token: unknown method %q", method)
		}

		if err != nil {
			if !errors.Is(err, domain.ErrUnauthenticated) {
				backendFailure(c, err)
				return
			}

			slog.DebugContext(c.Request.Context(), "bearer authentication rejected", "error", err)
			c.Header("WWW-Authenticate", `Bearer error="invalid_token"`)
			problem.Write(c, http.StatusUnauthorized, "invalid or expired access token")

			return
		}

		if p.ReadOnly && !readOnlyAllowed(c) {
			c.Header("WWW-Authenticate", `Bearer error="insufficient_scope"`)
			problem.Write(c, http.StatusForbidden, "a token of a read-only issuer may only read")

			return
		}

		setPrincipal(c, p)
		c.Request = c.Request.WithContext(auth.WithPrincipal(c.Request.Context(), kitPrincipal(p, method)))
		c.Next()
	}
}

// bearerMethod tells how raw authenticates, or why it is refused here: a
// static token only where tmd-kit accepts its kind, and never another
// service's.
func bearerMethod(raw string, static TokenAuthenticator, mcp bool) (method auth.Method, refused string) {
	switch {
	case strings.HasPrefix(raw, apiTokenPrefix):
		if mcp {
			return "", "API tokens are not accepted on the MCP endpoint"
		}

		if static == nil {
			return "", "static tokens are not set up"
		}

		return auth.MethodAPIToken, ""
	case strings.HasPrefix(raw, mcpTokenPrefix):
		if !mcp || static == nil {
			return "", "MCP tokens are only accepted on /api/v1/mcp"
		}

		return auth.MethodMCPToken, ""
	case tokens.IsToken(raw):
		return "", "not a token of this service"
	default:
		return auth.MethodOIDC, ""
	}
}

// kitPrincipal is p, authenticated by method, as tmd-kit's token routes
// (tokenhttp) see it: they manage the tokens of the OIDC subject, and only
// for a full-access OIDC sign-in.
func kitPrincipal(p domain.Principal, method auth.Method) auth.Principal {
	kp := auth.Principal{
		Method: method, Subject: p.Subject, OwnerKind: tokens.OwnerUser, ReadOnly: p.ReadOnly, ExpiresAt: p.ExpiresAt,
	}

	switch method {
	case auth.MethodOIDC:
		issuer, _ := p.Claims["iss"].(string)
		kp.OIDC = &oidcauth.Principal{
			Issuer: issuer, Subject: p.Subject, Username: p.Username, Email: p.Email, Name: p.Name,
			Groups: slices.Clone(p.Groups), IssuedAt: p.IssuedAt, ExpiresAt: p.ExpiresAt, SID: p.ProviderSID,
			ReadOnly: p.ReadOnly, Claims: p.Claims,
		}
	case auth.MethodAPIToken:
		kp.TokenID = p.APITokenID
	case auth.MethodMCPToken:
		if p.Token != nil {
			kp.TokenID = p.Token.ID
		}
	}

	return kp
}

// SubjectAuthenticator authenticates a user by OIDC subject
// (usecase.AuthService.AuthenticateSubject). Unknown and disabled users are
// errors wrapping domain.ErrUnauthenticated.
type SubjectAuthenticator interface {
	AuthenticateSubject(ctx context.Context, sub string) (domain.Principal, error)
}

// RequireLinkedSubject refuses an OIDC caller whose subject does not lead
// back to their own user. The static tokens they manage belong to the
// subject, and authenticate as the user whose directory ID it is: the
// identity provider must send the LDAP entryUUID as sub. Without the check,
// a misconfigured provider would let callers issue tokens that never work,
// or that act as someone else. Other callers pass on to tokenhttp, which
// refuses them. It must run after Authenticate.
func RequireLinkedSubject(users SubjectAuthenticator) gin.HandlerFunc {
	return func(c *gin.Context) {
		if kp, ok := auth.From(c); !ok || !kp.IsOIDC() {
			c.Next()
			return
		}

		p, _ := PrincipalFrom(c)

		owner, err := users.AuthenticateSubject(c.Request.Context(), p.Subject)
		if err != nil && !errors.Is(err, domain.ErrUnauthenticated) {
			backendFailure(c, err)
			return
		}

		if err != nil || domain.NormalizeUsername(owner.Username) != domain.NormalizeUsername(p.Username) {
			slog.WarnContext(c.Request.Context(), "token management refused: the OIDC subject is not the user's directory ID",
				"username", p.Username, "error", err)
			problem.Write(c, http.StatusForbidden,
				"your sign-in's subject is not your directory ID, so static tokens can't be issued for you; "+
					"the identity provider must send the LDAP entryUUID as sub")

			return
		}

		c.Next()
	}
}

// fullAccessRoutes are the route prefixes a read-only principal may not read
// either: static tokens, which outlive the access token, are managed only
// with full access, as in tmd-kit.
var fullAccessRoutes = []string{tokenhttp.APITokensPath, tokenhttp.MCPTokensPath, tokenhttp.ServiceAccountsPath}

// readOnlyAllowed reports whether a read-only principal (the access token of
// one of OIDC_READONLY_ISSUERS) may make the request: GET and HEAD only, so
// it changes nothing. The use cases give it its user's personal permissions
// only (usecase.IdentityService.Access). The route template is matched
// rather than the path, so no spelling of a path reaches another route.
func readOnlyAllowed(c *gin.Context) bool {
	if m := c.Request.Method; m != http.MethodGet && m != http.MethodHead {
		return false
	}

	route := c.FullPath()

	return !slices.ContainsFunc(fullAccessRoutes, func(prefix string) bool {
		return route == prefix || strings.HasPrefix(route, prefix+"/")
	})
}

func authenticateProxy(c *gin.Context, a Authenticator, subjectDN string) {
	p, err := ProxyPrincipal(c.Request.Context(), a, subjectDN)
	if err != nil {
		WriteProxyError(c, err)
		return
	}

	setPrincipal(c, p)
	c.Next()
}

// ProxyPrincipal authenticates the user named by the first CN of subjectDN,
// the client certificate subject forwarded by the reverse proxy. Errors wrap
// domain.ErrUnauthenticated unless the identity backend failed.
func ProxyPrincipal(ctx context.Context, a Authenticator, subjectDN string) (domain.Principal, error) {
	cn, err := dn.FirstCN(subjectDN)
	if err != nil {
		return domain.Principal{}, fmt.Errorf("%w: %w: %w", domain.ErrUnauthenticated, errInvalidSubject, err)
	}

	p, err := a.AuthenticateUsername(ctx, cn)
	if err != nil && errors.Is(err, domain.ErrUnauthenticated) {
		return domain.Principal{}, fmt.Errorf("%w: unknown client certificate user %q: %w", domain.ErrUnauthenticated, cn, err)
	}

	return p, err
}

// WriteProxyError answers a request whose ProxyPrincipal failed.
func WriteProxyError(c *gin.Context, err error) {
	if !errors.Is(err, domain.ErrUnauthenticated) {
		backendFailure(c, err)
		return
	}

	slog.DebugContext(c.Request.Context(), "client certificate rejected", "error", err)

	detail := "unknown client certificate user"
	if errors.Is(err, errInvalidSubject) {
		detail = "invalid client certificate subject"
	}

	problem.Write(c, http.StatusUnauthorized, detail)
}

// setPrincipal stores p for PrincipalFrom and makes its username the actor of
// changes made while handling the request (domain.WithActor).
func setPrincipal(c *gin.Context, p domain.Principal) {
	c.Set(principalKey, p)

	if p.Username != "" {
		c.Request = c.Request.WithContext(domain.WithActor(c.Request.Context(), domain.NormalizeUsername(p.Username)))
	}
}

func backendFailure(c *gin.Context, err error) {
	slog.ErrorContext(c.Request.Context(), "authentication backend failure", "error", err)
	problem.Write(c, http.StatusServiceUnavailable, "identity backend unavailable")
}

// RequireGroup allows the request only if the authenticated principal is a
// member of group. It must run after Authenticate.
func RequireGroup(group string) gin.HandlerFunc {
	return func(c *gin.Context) {
		p, ok := PrincipalFrom(c)
		if !ok {
			problem.Write(c, http.StatusUnauthorized, "not authenticated")
			return
		}

		if !p.InGroup(group) {
			c.Header("WWW-Authenticate", `Bearer error="insufficient_scope"`)
			problem.Write(c, http.StatusForbidden, "missing required group")

			return
		}

		c.Next()
	}
}

// PrincipalFrom returns the principal stored by Authenticate.
func PrincipalFrom(c *gin.Context) (domain.Principal, bool) {
	v, ok := c.Get(principalKey)
	if !ok {
		return domain.Principal{}, false
	}

	p, ok := v.(domain.Principal)

	return p, ok
}

func bearerToken(header string) (string, bool) {
	scheme, token, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}

	token = strings.TrimSpace(token)

	return token, token != ""
}

// DenyAll rejects every request with 403. It stands in for RequireGroup on
// routes whose required group is not configured, so they fail closed.
func DenyAll(detail string) gin.HandlerFunc {
	return func(c *gin.Context) {
		problem.Write(c, http.StatusForbidden, detail)
	}
}
