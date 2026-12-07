package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// ServiceURLsResponse is the JSON representation of the service URLs. The
// metadata is absent before the first change.
type ServiceURLsResponse struct {
	AddressURL     string `json:"address_url"`
	MTLSAddressURL string `json:"mtls_address_url"`
	TilesURL       string `json:"tiles_url"`
	MTLSTilesURL   string `json:"mtls_tiles_url"`
	*MetaResponse
}

// etag is empty before the first change, when there is no metadata.
func (r ServiceURLsResponse) etag() string {
	if r.MetaResponse == nil {
		return ""
	}

	return r.MetaResponse.etag()
}

// ServiceURLsHandler serves the /api/v1/service-urls routes.
type ServiceURLsHandler struct {
	urls ServiceURLsService
}

// NewServiceURLsHandler creates a ServiceURLsHandler.
func NewServiceURLsHandler(urls ServiceURLsService) *ServiceURLsHandler {
	return &ServiceURLsHandler{urls: urls}
}

// Get returns the service URLs.
func (h *ServiceURLsHandler) Get(c *gin.Context) {
	u, err := h.urls.Get(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toServiceURLsResponse(u))
}

// Replace (PUT) replaces the service URLs.
func (h *ServiceURLsHandler) Replace(c *gin.Context) { h.update(c, modePut) }

// Patch (PATCH) applies a JSON merge patch to the service URLs.
func (h *ServiceURLsHandler) Patch(c *gin.Context) { h.update(c, modePatch) }

func (h *ServiceURLsHandler) update(c *gin.Context, mode decodeMode) {
	d := readBody(c, mode)
	if d == nil {
		return
	}
	// null clears a URL, like "".
	str := func(key string) usecase.Field[string] {
		f := field[*string](d, key)

		out := usecase.Field[string]{Set: f.Set}
		if f.Value != nil {
			out.Value = *f.Value
		}

		return out
	}
	p := usecase.ServiceURLsPatch{
		AddressURL:     str("address_url"),
		MTLSAddressURL: str("mtls_address_url"),
		TilesURL:       str("tiles_url"),
		MTLSTilesURL:   str("mtls_tiles_url"),
	}

	if !d.finish(c) {
		return
	}

	u, err := h.urls.Update(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toServiceURLsResponse(u))
}

func toServiceURLsResponse(u domain.ServiceURLs) ServiceURLsResponse {
	out := ServiceURLsResponse{
		AddressURL: u.AddressURL, MTLSAddressURL: u.MTLSAddressURL,
		TilesURL: u.TilesURL, MTLSTilesURL: u.MTLSTilesURL,
	}
	if !u.CreatedAt.IsZero() {
		meta := toMetaResponse(u.Meta)
		out.MetaResponse = &meta
	}

	return out
}
