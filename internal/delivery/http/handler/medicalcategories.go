package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// MedicalCategoryResponse is the JSON representation of a medical category.
type MedicalCategoryResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// ParentID is the parent category, null at the top level.
	ParentID *string `json:"parent_id"`
	MetaResponse
}

// MedicalCategoriesHandler serves the /api/v1/medical-categories routes.
type MedicalCategoriesHandler struct {
	categories MedicalCategoryService
}

// NewMedicalCategoriesHandler creates a MedicalCategoriesHandler.
func NewMedicalCategoriesHandler(categories MedicalCategoryService) *MedicalCategoriesHandler {
	return &MedicalCategoriesHandler{categories: categories}
}

// List returns a page of medical categories (before, limit).
func (h *MedicalCategoriesHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	cs, next, err := h.categories.List(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]MedicalCategoryResponse, 0, len(cs))
	for _, mc := range cs {
		resp = append(resp, toMedicalCategoryResponse(mc))
	}

	writeList(c, "medical_categories", resp, next)
}

// Get returns the medical category with the id path parameter.
func (h *MedicalCategoriesHandler) Get(c *gin.Context) {
	mc, err := h.categories.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toMedicalCategoryResponse(mc))
}

// Create adds a medical category.
func (h *MedicalCategoriesHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	name := requiredField[string](d, "name")

	parent := nullableID(field[*string](d, "parent_id"))
	if !d.finish(c) {
		return
	}

	mc, err := h.categories.Create(c.Request.Context(), domain.MedicalCategory{Name: name.Value, ParentID: parent.Value})
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, "/api/v1/medical-categories/"+mc.ID, toMedicalCategoryResponse(mc))
}

// Replace (PUT) replaces the medical category with the id path parameter.
func (h *MedicalCategoriesHandler) Replace(c *gin.Context) { h.update(c, modePut) }

// Patch (PATCH) applies a JSON merge patch to the medical category.
func (h *MedicalCategoriesHandler) Patch(c *gin.Context) { h.update(c, modePatch) }

func (h *MedicalCategoriesHandler) update(c *gin.Context, mode decodeMode) {
	d := readBody(c, mode)
	if d == nil {
		return
	}

	p := usecase.MedicalCategoryPatch{
		Name:     field[string](d, "name"),
		ParentID: nullableID(field[*string](d, "parent_id")),
	}
	if !d.finish(c) {
		return
	}

	mc, err := h.categories.Update(c.Request.Context(), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toMedicalCategoryResponse(mc))
}

// Delete soft-deletes the medical category with the id path parameter.
func (h *MedicalCategoriesHandler) Delete(c *gin.Context) {
	if err := h.categories.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

func toMedicalCategoryResponse(mc domain.MedicalCategory) MedicalCategoryResponse {
	return MedicalCategoryResponse{
		ID: mc.ID, Name: mc.Name, ParentID: optionalID(mc.ParentID), MetaResponse: toMetaResponse(mc.Meta),
	}
}
