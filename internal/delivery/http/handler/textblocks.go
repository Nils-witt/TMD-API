package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// TextBlockResponse is the JSON representation of a text block.
type TextBlockResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Text string `json:"text"`
	// LogbookTypeID is the logbook type the entry form selects with the
	// block, null without one.
	LogbookTypeID *string `json:"logbook_type_id"`
	MetaResponse
}

// TextBlocksHandler serves the /api/v1/text-blocks routes.
type TextBlocksHandler struct {
	blocks TextBlockService
}

// NewTextBlocksHandler creates a TextBlocksHandler.
func NewTextBlocksHandler(blocks TextBlockService) *TextBlocksHandler {
	return &TextBlocksHandler{blocks: blocks}
}

// List returns a page of text blocks (before, limit).
func (h *TextBlocksHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	bs, next, err := h.blocks.List(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]TextBlockResponse, 0, len(bs))
	for _, b := range bs {
		resp = append(resp, toTextBlockResponse(b))
	}

	writeList(c, "text_blocks", resp, next)
}

// Get returns the text block with the id path parameter.
func (h *TextBlocksHandler) Get(c *gin.Context) {
	b, err := h.blocks.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toTextBlockResponse(b))
}

// Create adds a text block.
func (h *TextBlocksHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	name := requiredField[string](d, "name")
	text := requiredField[string](d, "text")

	logbookType := nullableID(field[*string](d, "logbook_type_id"))
	if !d.finish(c) {
		return
	}

	b, err := h.blocks.Create(c.Request.Context(), domain.TextBlock{
		Name: name.Value, Text: text.Value, LogbookTypeID: logbookType.Value,
	})
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, "/api/v1/text-blocks/"+b.ID, toTextBlockResponse(b))
}

// Replace (PUT) replaces the text block with the id path parameter.
func (h *TextBlocksHandler) Replace(c *gin.Context) { h.update(c, modePut) }

// Patch (PATCH) applies a JSON merge patch to the text block.
func (h *TextBlocksHandler) Patch(c *gin.Context) { h.update(c, modePatch) }

func (h *TextBlocksHandler) update(c *gin.Context, mode decodeMode) {
	d := readBody(c, mode)
	if d == nil {
		return
	}

	p := usecase.TextBlockPatch{
		Name:          field[string](d, "name"),
		Text:          field[string](d, "text"),
		LogbookTypeID: nullableID(field[*string](d, "logbook_type_id")),
	}
	if !d.finish(c) {
		return
	}

	b, err := h.blocks.Update(c.Request.Context(), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toTextBlockResponse(b))
}

// Delete soft-deletes the text block with the id path parameter.
func (h *TextBlocksHandler) Delete(c *gin.Context) {
	if err := h.blocks.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

func toTextBlockResponse(b domain.TextBlock) TextBlockResponse {
	return TextBlockResponse{
		ID: b.ID, Name: b.Name, Text: b.Text, LogbookTypeID: optionalID(b.LogbookTypeID),
		MetaResponse: toMetaResponse(b.Meta),
	}
}
