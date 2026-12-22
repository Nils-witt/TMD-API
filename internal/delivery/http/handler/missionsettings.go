package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/slicesx"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// MissionSettingsResponse is the JSON representation of the mission settings.
// The metadata is absent before the first change.
type MissionSettingsResponse struct {
	RequiredFields []domain.MissionField `json:"required_fields"`
	*MetaResponse
}

// etag is empty before the first change, when there is no metadata.
func (r MissionSettingsResponse) etag() string {
	if r.MetaResponse == nil {
		return ""
	}

	return r.MetaResponse.etag()
}

// MissionSettingsHandler serves the /api/v1/mission-settings routes.
type MissionSettingsHandler struct {
	settings MissionSettingsService
}

// NewMissionSettingsHandler creates a MissionSettingsHandler.
func NewMissionSettingsHandler(settings MissionSettingsService) *MissionSettingsHandler {
	return &MissionSettingsHandler{settings: settings}
}

// Get returns the mission settings.
func (h *MissionSettingsHandler) Get(c *gin.Context) {
	m, err := h.settings.Get(c.Request.Context())
	h.write(c, m, err)
}

// Replace (PUT) replaces the mission settings.
func (h *MissionSettingsHandler) Replace(c *gin.Context) {
	d := readBody(c, modePut)
	if d == nil {
		return
	}

	p := usecase.MissionSettingsPatch{RequiredFields: field[[]domain.MissionField](d, "required_fields")}
	if !d.finish(c) {
		return
	}

	m, err := h.settings.Update(c.Request.Context(), p)
	h.write(c, m, err)
}

func (h *MissionSettingsHandler) write(c *gin.Context, m domain.MissionSettings, err error) {
	if err != nil {
		writeError(c, err)
		return
	}

	out := MissionSettingsResponse{RequiredFields: slicesx.NonNil(m.RequiredFields)}

	if !m.CreatedAt.IsZero() {
		meta := toMetaResponse(m.Meta)
		out.MetaResponse = &meta
	}

	writeEntity(c, http.StatusOK, out)
}
