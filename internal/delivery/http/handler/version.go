// Package handler contains the HTTP handlers of the delivery layer.
package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-kit/buildinfo"
)

// NewVersion returns a handler for GET /api/version that reports the build
// information of the running binary.
func NewVersion(info buildinfo.Info) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, info)
	}
}
