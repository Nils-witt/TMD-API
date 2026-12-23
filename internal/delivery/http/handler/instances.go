package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-kit/auth"
	"nilswitt.dev/tmd-kit/oidcauth"

	"nilswitt.dev/tmd-api/internal/delivery/http/problem"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// InstanceResponse is the JSON representation of an instance.
type InstanceResponse struct {
	ID             string              `json:"id"`
	Name           string              `json:"name"`
	Kind           domain.InstanceKind `json:"kind"`
	ServerID       string              `json:"server_id"`
	PublicKey      string              `json:"public_key"`
	APIURL         string              `json:"api_url"`
	MTLSAPIURL     string              `json:"mtls_api_url"`
	AddressURL     string              `json:"address_url"`
	MTLSAddressURL string              `json:"mtls_address_url"`
	TilesURL       string              `json:"tiles_url"`
	MTLSTilesURL   string              `json:"mtls_tiles_url"`
	UnitsURL       string              `json:"units_url"`
	Enabled        bool                `json:"enabled"`
	MetaResponse
}

// InstancesHandler serves the /api/v1/instances routes.
type InstancesHandler struct {
	instances InstanceService
}

// NewInstancesHandler creates an InstancesHandler.
func NewInstancesHandler(instances InstanceService) *InstancesHandler {
	return &InstancesHandler{instances: instances}
}

// List returns every instance, unpaged: there are few.
func (h *InstancesHandler) List(c *gin.Context) {
	list, err := h.instances.List(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]InstanceResponse, 0, len(list))
	for i := range list {
		resp = append(resp, toInstanceResponse(&list[i]))
	}

	writeList(c, "instances", resp, "")
}

// Get returns the instance with the id path parameter.
func (h *InstancesHandler) Get(c *gin.Context) {
	in, err := h.instances.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toInstanceResponse(&in))
}

// Create adds an instance.
func (h *InstancesHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	name, kind, apiURL := requiredField[string](d, "name"), requiredField[string](d, "kind"), requiredField[string](d, "api_url")

	p := instancePatch(d)
	if !d.finish(c) {
		return
	}

	in, err := h.instances.Create(c.Request.Context(), domain.Instance{
		Name: name.Value, Kind: domain.InstanceKind(kind.Value), ServerID: p.ServerID.Value, PublicKey: p.PublicKey.Value,
		APIURL: apiURL.Value, MTLSAPIURL: p.MTLSAPIURL.Value, AddressURL: p.AddressURL.Value, MTLSAddressURL: p.MTLSAddressURL.Value,
		TilesURL: p.TilesURL.Value, MTLSTilesURL: p.MTLSTilesURL.Value, UnitsURL: p.UnitsURL.Value, Enabled: !p.Enabled.Set || p.Enabled.Value,
	})
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, "/api/v1/instances/"+in.ID, toInstanceResponse(&in))
}

// Patch (PATCH) applies a JSON merge patch to the instance.
func (h *InstancesHandler) Patch(c *gin.Context) {
	d := readBody(c, modePatch)
	if d == nil {
		return
	}

	kind := field[string](d, "kind")
	p := instancePatch(d)
	p.Name, p.APIURL = field[string](d, "name"), field[string](d, "api_url")
	p.Kind = usecase.Field[domain.InstanceKind]{Set: kind.Set, Value: domain.InstanceKind(kind.Value)}

	if !d.finish(c) {
		return
	}

	in, err := h.instances.Update(c.Request.Context(), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toInstanceResponse(&in))
}

// instancePatch reads the fields that are optional when creating too.
func instancePatch(d *bodyDecoder) usecase.InstancePatch {
	return usecase.InstancePatch{
		ServerID: field[string](d, "server_id"), PublicKey: field[string](d, "public_key"),
		MTLSAPIURL: field[string](d, "mtls_api_url"),
		AddressURL: field[string](d, "address_url"), MTLSAddressURL: field[string](d, "mtls_address_url"),
		TilesURL: field[string](d, "tiles_url"), MTLSTilesURL: field[string](d, "mtls_tiles_url"),
		UnitsURL: field[string](d, "units_url"),
		Enabled:  field[bool](d, "enabled"),
	}
}

// Delete soft-deletes the instance with the id path parameter.
func (h *InstancesHandler) Delete(c *gin.Context) {
	if err := h.instances.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

func toInstanceResponse(in *domain.Instance) InstanceResponse {
	return InstanceResponse{
		ID: in.ID, Name: in.Name, Kind: in.Kind, ServerID: in.ServerID, PublicKey: in.PublicKey,
		APIURL: in.APIURL, MTLSAPIURL: in.MTLSAPIURL, AddressURL: in.AddressURL, MTLSAddressURL: in.MTLSAddressURL,
		TilesURL: in.TilesURL, MTLSTilesURL: in.MTLSTilesURL, UnitsURL: in.UnitsURL, Enabled: in.Enabled, MetaResponse: toMetaResponse(in.Meta),
	}
}

// InstanceStatusFunc returns what this instance says about itself.
type InstanceStatusFunc func(ctx context.Context) (domain.InstanceStatus, error)

// InstanceStatusResponse answers GET /api/instance.
type InstanceStatusResponse struct {
	Kind     domain.InstanceKind `json:"kind"`
	ServerID string              `json:"server_id"`
	Epoch    string              `json:"epoch"`
	Position int64               `json:"position"`
	SyncedAt *time.Time          `json:"synced_at"`
}

// NewInstanceStatus answers what this instance is and how new its data is.
// It needs no sign-in: a client compares the instances before it picks one.
func NewInstanceStatus(status InstanceStatusFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		st, err := status(c.Request.Context())
		if err != nil {
			writeError(c, err)
			return
		}

		resp := InstanceStatusResponse{Kind: st.Kind, ServerID: st.ServerID, Epoch: st.Epoch, Position: st.Position}
		if !st.SyncedAt.IsZero() {
			at := st.SyncedAt.UTC().Truncate(time.Millisecond)
			resp.SyncedAt = &at
		}

		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, resp)
	}
}

// OfflinePassIssuer issues offline passes (*offlinepass.Issuer).
type OfflinePassIssuer interface {
	Issue(p *oidcauth.Principal) (raw string, expires time.Time, err error)
}

// OfflinePassResponse is a pass for the caches.
type OfflinePassResponse struct {
	Pass      string    `json:"pass"`
	ExpiresAt time.Time `json:"expires_at"`
}

// NewOfflinePass issues the caller a pass the caches accept while the OpenID
// provider cannot be reached. Only an access token gets one, so a pass or a
// static token cannot prolong itself; read-only principals are refused by
// the authentication already, as this is no read.
func NewOfflinePass(issuer OfflinePassIssuer) gin.HandlerFunc {
	return func(c *gin.Context) {
		p, ok := auth.From(c)
		if !ok || !p.IsOIDC() || p.OIDC == nil || p.ReadOnly {
			problem.Write(c, http.StatusForbidden, "an offline pass needs a full sign-in with an access token")
			return
		}

		raw, expires, err := issuer.Issue(p.OIDC)
		if err != nil {
			writeError(c, err)
			return
		}

		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, OfflinePassResponse{Pass: raw, ExpiresAt: expires.UTC()})
	}
}
