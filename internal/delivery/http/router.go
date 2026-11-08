// Package http wires the gin router for the delivery layer.
package http

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/docs"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/handler"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// Deps are the dependencies of the HTTP router.
type Deps struct {
	Logger *slog.Logger
	Auth   middleware.Authenticator
	// ProxyAuthHeader is the header carrying the client certificate subject DN
	// set by the reverse proxy. Empty disables proxy authentication.
	ProxyAuthHeader string
	Identity        *usecase.IdentityService
	Groups          *usecase.GroupService
	Users           *usecase.UserService
	Audit           *usecase.AuditService
	// AdminGroup is required for the admin endpoints (/api/v1/users,
	// /api/v1/groups, /api/v1/audit-log). Empty denies them to everyone.
	AdminGroup     string
	AuthConfig     handler.AuthConfig
	Docs           *docs.Handler
	AllowedOrigins []string
}

// NewRouter builds the gin engine with all routes:
//
//	/api/...  application endpoints
//	/auth/... auth helpers for the SPA
//	/docs/... OpenAPI spec and Swagger UI
func NewRouter(d Deps) (*gin.Engine, error) {
	r := gin.New()
	// Do not trust X-Forwarded-For unless proxies are configured explicitly.
	if err := r.SetTrustedProxies(nil); err != nil {
		return nil, fmt.Errorf("setting trusted proxies: %w", err)
	}
	r.HandleMethodNotAllowed = true
	// Match routes on the escaped path so that path parameters may contain
	// encoded slashes (group DNs); parameter values are still unescaped.
	r.UseRawPath = true
	r.UnescapePathValues = true

	r.Use(middleware.RequestID(), middleware.Recovery(d.Logger), middleware.Logger(d.Logger))
	if len(d.AllowedOrigins) > 0 {
		r.Use(middleware.CORS(d.AllowedOrigins))
	}

	authn := middleware.Authenticate(d.Auth, d.ProxyAuthHeader)

	api := r.Group("/api")
	api.GET("/health", handler.Health)
	v1 := api.Group("/v1", authn)
	v1.GET("/whoami", handler.NewWhoAmIHandler(d.Identity).Get)

	admin := v1.Group("", requireAdmin(d.AdminGroup))
	usersH := handler.NewUsersHandler(d.Users)
	admin.GET("/users", usersH.List)
	admin.GET("/users/:id", usersH.Get)
	groupsH := handler.NewGroupsHandler(d.Groups)
	admin.GET("/groups", groupsH.List)
	admin.GET("/groups/:id/members", groupsH.Members)
	admin.GET("/audit-log", handler.NewAuditHandler(d.Audit).List)

	authH := handler.NewAuthHandler(d.AuthConfig)
	auth := r.Group("/auth")
	auth.GET("/config", authH.Config)
	auth.GET("/me", authn, authH.Me)

	r.GET("/docs", func(c *gin.Context) { c.Redirect(http.StatusMovedPermanently, "/docs/") })
	r.GET("/docs/*filepath", d.Docs.Serve)

	r.NoRoute(func(c *gin.Context) { problem.Write(c, http.StatusNotFound, "") })
	r.NoMethod(func(c *gin.Context) { problem.Write(c, http.StatusMethodNotAllowed, "") })

	return r, nil
}

// requireAdmin restricts a route group to members of adminGroup, or denies it
// entirely when no admin group is configured.
func requireAdmin(adminGroup string) gin.HandlerFunc {
	if adminGroup == "" {
		return middleware.DenyAll("no admin group configured")
	}
	return middleware.RequireGroup(adminGroup)
}
