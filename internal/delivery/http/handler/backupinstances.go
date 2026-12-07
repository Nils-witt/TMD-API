package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/slicesx"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// BackupInstanceResponse is the JSON representation of a go-backup-tool
// instance. The token is never returned; has_token tells whether one is
// stored.
type BackupInstanceResponse struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	URL      string   `json:"url"`
	Jobs     []string `json:"jobs"`
	HasToken bool     `json:"has_token"`
	MetaResponse
}

// BackupInstancesHandler serves the /api/v1/backup-instances routes.
type BackupInstancesHandler struct {
	instances BackupInstanceService
}

// NewBackupInstancesHandler creates a BackupInstancesHandler.
func NewBackupInstancesHandler(instances BackupInstanceService) *BackupInstancesHandler {
	return &BackupInstancesHandler{instances: instances}
}

// List returns every instance by name, unpaged: there are few.
func (h *BackupInstancesHandler) List(c *gin.Context) {
	list, err := h.instances.List(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]BackupInstanceResponse, 0, len(list))
	for _, b := range list {
		resp = append(resp, toBackupInstanceResponse(b))
	}

	writeList(c, "backup_instances", resp, "")
}

// Get returns the instance with the id path parameter.
func (h *BackupInstancesHandler) Get(c *gin.Context) {
	b, err := h.instances.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toBackupInstanceResponse(b))
}

// Create adds an instance with its token.
func (h *BackupInstancesHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	name := requiredField[string](d, "name")
	u := requiredField[string](d, "url")
	token := requiredField[string](d, "token")

	jobs := field[[]string](d, "jobs")
	if !d.finish(c) {
		return
	}

	b, err := h.instances.Create(c.Request.Context(),
		domain.BackupInstance{Name: name.Value, URL: u.Value, Jobs: jobs.Value}, token.Value)
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, "/api/v1/backup-instances/"+b.ID, toBackupInstanceResponse(b))
}

// Patch (PATCH) applies a JSON merge patch to the instance. A token in it
// replaces the stored one; without one the stored token is kept.
func (h *BackupInstancesHandler) Patch(c *gin.Context) {
	d := readBody(c, modePatch)
	if d == nil {
		return
	}

	p := usecase.BackupInstancePatch{
		Name:  field[string](d, "name"),
		URL:   field[string](d, "url"),
		Jobs:  field[[]string](d, "jobs"),
		Token: field[string](d, "token"),
	}
	if !d.finish(c) {
		return
	}

	b, err := h.instances.Update(c.Request.Context(), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toBackupInstanceResponse(b))
}

// Delete soft-deletes the instance with the id path parameter.
func (h *BackupInstancesHandler) Delete(c *gin.Context) {
	if err := h.instances.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

func toBackupInstanceResponse(b domain.BackupInstance) BackupInstanceResponse {
	jobs := b.Jobs
	jobs = slicesx.NonNil(jobs)

	return BackupInstanceResponse{
		ID: b.ID, Name: b.Name, URL: b.URL, Jobs: jobs, HasToken: b.HasToken, MetaResponse: toMetaResponse(b.Meta),
	}
}
