package handler

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// ClusterStatus reports the instances of the cluster.
type ClusterStatus interface {
	Status(ctx context.Context) (usecase.ClusterStatus, error)
}

// ClusterHandler serves GET /api/v1/cluster.
type ClusterHandler struct {
	cluster ClusterStatus
}

// NewClusterHandler creates a ClusterHandler.
func NewClusterHandler(cluster ClusterStatus) *ClusterHandler {
	return &ClusterHandler{cluster: cluster}
}

// Get returns the instances alive and the leases they hold.
func (h *ClusterHandler) Get(c *gin.Context) {
	s, err := h.cluster.Status(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}

	c.JSON(http.StatusOK, s)
}
