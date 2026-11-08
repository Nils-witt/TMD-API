// Package handler contains the HTTP handlers of the delivery layer.
package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/buildinfo"
)

// HealthResponse is returned by GET /api/health.
type HealthResponse struct {
	Status string `json:"status"`
}

// Health reports liveness.
func Health(c *gin.Context) {
	c.JSON(http.StatusOK, HealthResponse{Status: "ok"})
}

// NewVersion returns a handler for GET /api/version that reports the build
// information of the running binary.
func NewVersion(info buildinfo.Info) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, info)
	}
}
