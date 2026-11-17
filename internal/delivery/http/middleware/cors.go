package middleware

import (
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
)

// CORS allows the configured SPA origins to call the API with bearer tokens.
// Credentials are allowed because browsers only present a TLS client
// certificate (proxy mTLS auth) on cross-origin requests made with
// credentials. The API sets no cookies, and origins are an explicit list,
// never a wildcard.
func CORS(allowedOrigins []string) gin.HandlerFunc {
	return cors.New(cors.Config{
		AllowOrigins:     allowedOrigins,
		AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Authorization", "Content-Type", "If-Match", RequestIDHeader, SessionHeader},
		ExposeHeaders:    []string{RequestIDHeader, "WWW-Authenticate", "ETag", "Location"},
		AllowCredentials: true,
		MaxAge:           12 * time.Hour,
	})
}
