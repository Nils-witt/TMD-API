package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// Connections reports the API instance's connections to the configured
// external services.
type Connections interface {
	Connections() []domain.ServiceConnection
}

// ConnectionResponse is a service of GET /api/v1/connections.
type ConnectionResponse struct {
	Service string `json:"service"`
	State   string `json:"state"`
	Since   string `json:"since"`
	// Error is a short reason while disconnected; null otherwise.
	Error *string `json:"error"`
	// Version is the service's release or short commit; null when unknown.
	Version *string `json:"version"`
}

// ConnectionsResponse is GET /api/v1/connections.
type ConnectionsResponse struct {
	Connections []ConnectionResponse `json:"connections"`
}

// ConnectionsHandler serves the connections to the external services.
// Without any (nil connections) it answers an empty list.
type ConnectionsHandler struct {
	connections Connections
}

// NewConnectionsHandler creates a ConnectionsHandler; connections may be nil.
func NewConnectionsHandler(connections Connections) *ConnectionsHandler {
	return &ConnectionsHandler{connections: connections}
}

// List returns the configured services' connections.
func (h *ConnectionsHandler) List(c *gin.Context) {
	out := ConnectionsResponse{Connections: []ConnectionResponse{}}
	if h.connections != nil {
		for _, s := range h.connections.Connections() {
			r := ConnectionResponse{Service: s.Service, State: string(s.State), Since: formatTime(s.Since)}
			if s.Error != "" {
				r.Error = &s.Error
			}

			if s.Version != "" {
				r.Version = &s.Version
			}

			out.Connections = append(out.Connections, r)
		}
	}

	c.JSON(http.StatusOK, out)
}
