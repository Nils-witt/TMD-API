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
	AuthConfig      handler.AuthConfig
	Docs            *docs.Handler
	AllowedOrigins  []string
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

	r.Use(middleware.RequestID(), middleware.Recovery(d.Logger), middleware.Logger(d.Logger))
	if len(d.AllowedOrigins) > 0 {
		r.Use(middleware.CORS(d.AllowedOrigins))
	}

	authn := middleware.Authenticate(d.Auth, d.ProxyAuthHeader)

	api := r.Group("/api")
	api.GET("/health", handler.Health)
	v1 := api.Group("/v1", authn)
	v1.GET("/whoami", handler.NewWhoAmIHandler(d.Identity).Get)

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
