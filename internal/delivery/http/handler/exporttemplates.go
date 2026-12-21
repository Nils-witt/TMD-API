package handler

import (
	"mime"
	"net/http"
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// ExportTemplateResponse is the JSON representation of an export template.
type ExportTemplateResponse struct {
	ID     string     `json:"id"`
	Name   string     `json:"name"`
	Source string     `json:"source"`
	Embeds EmbedsJSON `json:"embeds"`
	// SignatureFields are the fields a report's PDF gets for digital
	// signatures, in order.
	SignatureFields []SignatureFieldJSON `json:"signature_fields"`
	MetaResponse
}

// PreviewResponse is a rendered preview: the HTML page an export converts to
// PDF.
type PreviewResponse struct {
	HTML string `json:"html"`
}

// ExportTemplatesHandler serves the /api/v1/export-templates routes and the
// mission export.
type ExportTemplatesHandler struct {
	templates ExportTemplateService
	export    MissionExportService
}

// NewExportTemplatesHandler creates an ExportTemplatesHandler.
func NewExportTemplatesHandler(templates ExportTemplateService, export MissionExportService) *ExportTemplatesHandler {
	return &ExportTemplatesHandler{templates: templates, export: export}
}

// List returns a page of export templates (before, limit).
func (h *ExportTemplatesHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	list, next, err := h.templates.List(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]ExportTemplateResponse, 0, len(list))
	for _, t := range list {
		resp = append(resp, toExportTemplateResponse(t))
	}

	writeList(c, "export_templates", resp, next)
}

// Get returns the export template with the id path parameter.
func (h *ExportTemplatesHandler) Get(c *gin.Context) {
	t, err := h.templates.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toExportTemplateResponse(t))
}

// Create adds an export template.
func (h *ExportTemplatesHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	name := requiredField[string](d, "name")

	source := field[string](d, "source")
	embeds := field[EmbedsJSON](d, "embeds")

	fields := field[[]SignatureFieldJSON](d, "signature_fields")
	if !d.finish(c) {
		return
	}

	t, err := h.templates.Create(c.Request.Context(), domain.ExportTemplate{
		Name: name.Value, Source: source.Value,
		Embeds: embeds.Value.domain(), SignatureFields: signatureFieldsDomain(fields.Value),
	})
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, "/api/v1/export-templates/"+t.ID, toExportTemplateResponse(t))
}

// Replace (PUT) replaces the export template with the id path parameter.
func (h *ExportTemplatesHandler) Replace(c *gin.Context) { h.update(c, modePut) }

// Patch (PATCH) applies a JSON merge patch to the export template.
func (h *ExportTemplatesHandler) Patch(c *gin.Context) { h.update(c, modePatch) }

func (h *ExportTemplatesHandler) update(c *gin.Context, mode decodeMode) {
	d := readBody(c, mode)
	if d == nil {
		return
	}

	embeds := field[EmbedsJSON](d, "embeds")
	fields := field[[]SignatureFieldJSON](d, "signature_fields")
	p := usecase.ExportTemplatePatch{
		Name: field[string](d, "name"), Source: field[string](d, "source"),
		Embeds:          usecase.Field[domain.ReportEmbeds]{Set: embeds.Set, Value: embeds.Value.domain()},
		SignatureFields: usecase.Field[[]domain.SignatureField]{Set: fields.Set, Value: signatureFieldsDomain(fields.Value)},
	}

	if !d.finish(c) {
		return
	}

	t, err := h.templates.Update(c.Request.Context(), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toExportTemplateResponse(t))
}

// Delete soft-deletes the export template with the id path parameter.
func (h *ExportTemplatesHandler) Delete(c *gin.Context) {
	if err := h.templates.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// Preview renders a mission with an unsaved template source
// ({"mission", "source", "is_intermediate", "embeds", "signature_fields"}) as
// the HTML page its export converts to PDF.
func (h *ExportTemplatesHandler) Preview(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	mission := requiredField[string](d, "mission")
	source := requiredField[string](d, "source")

	intermediate := field[bool](d, "is_intermediate")
	embeds := field[EmbedsJSON](d, "embeds")

	fields := field[[]SignatureFieldJSON](d, "signature_fields")
	if !d.finish(c) {
		return
	}

	page, err := h.export.Preview(c.Request.Context(), usecase.TemplatePreview{
		MissionID: mission.Value, Source: source.Value, Intermediate: intermediate.Value,
		Embeds: embeds.Value.domain(), SignatureFields: signatureFieldsDomain(fields.Value),
	})
	if err != nil {
		writeError(c, err)
		return
	}

	c.JSON(http.StatusOK, PreviewResponse{HTML: page})
}

// IntermediateReport renders the mission with the id path parameter with the
// export template of the body ({"template"}) as a watermarked intermediate
// report PDF, shown inline, and records that it was made. It is a POST, as it
// writes to the audit log.
func (h *ExportTemplatesHandler) IntermediateReport(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	tpl := requiredField[string](d, "template")
	if !d.finish(c) {
		return
	}

	pdf, err := h.export.IntermediateReport(c.Request.Context(), c.Param("id"), tpl.Value)
	if err != nil {
		writeError(c, err)
		return
	}

	hdr := c.Writer.Header()
	hdr.Set("Content-Type", "application/pdf")
	hdr.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{dispositionFilename: pdfFilename(pdf.Title)}))
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("Cache-Control", "no-store")
	c.Status(http.StatusOK)
	_, _ = c.Writer.Write(pdf.Content)
}

// pdfFilename returns the file name of the PDF of a mission titled title: the
// title without path separators and control characters, mission.pdf for an
// empty one.
func pdfFilename(title string) string {
	name := strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || unicode.IsControl(r) {
			return '_'
		}

		return r
	}, title))
	if name == "" {
		name = "mission"
	}

	return name + ".pdf"
}

func toExportTemplateResponse(t domain.ExportTemplate) ExportTemplateResponse {
	return ExportTemplateResponse{
		ID: t.ID, Name: t.Name, Source: t.Source,
		Embeds: toEmbedsJSON(t.Embeds), SignatureFields: toSignatureFieldsJSON(t.SignatureFields),
		MetaResponse: toMetaResponse(t.Meta),
	}
}
