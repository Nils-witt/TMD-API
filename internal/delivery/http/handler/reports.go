package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/delivery/http/problem"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/slicesx"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// immutableCacheControl caches a digest-addressed response for a year.
// dispositionFilename is the Content-Disposition parameter naming a download.
const dispositionFilename = "filename"

const immutableCacheControl = "private, max-age=31536000, immutable"

// SignatureResponse is one signature of a signed report: a user (user_id) or
// an external signer (name).
type SignatureResponse struct {
	UserID   *string `json:"user_id"`
	Name     string  `json:"name"`
	SignedAt string  `json:"signed_at"`
}

// ReportSigningResponse is the signed PDF of a report.
type ReportSigningResponse struct {
	Size       int64               `json:"size"`
	Signatures []SignatureResponse `json:"signatures"`
	Note       string              `json:"note"`
	UploadedBy string              `json:"uploaded_by"`
	UploadedAt string              `json:"uploaded_at"`
}

// ReportResponse is the JSON representation of a report. Data is only sent
// for a single report, not in lists.
type ReportResponse struct {
	ID       string                 `json:"id"`
	Mission  string                 `json:"mission"`
	Template string                 `json:"template"`
	PDFSize  int64                  `json:"pdf_size"`
	Signed   *ReportSigningResponse `json:"signed"`
	// SharedUsers (users.id) and SharedGroups (group names) may read the
	// report too.
	SharedUsers  []string `json:"shared_users"`
	SharedGroups []string `json:"shared_groups"`
	// Embeds are the files the PDF attaches; SignatureFields its fields for
	// digital signatures, with what the signed PDF fills.
	Embeds          []EmbeddedFileResponse         `json:"embeds"`
	SignatureFields []ReportSignatureFieldResponse `json:"signature_fields"`
	Data            json.RawMessage                `json:"data,omitempty"`
	MetaResponse
}

// ReportsHandler serves the /api/v1/reports routes.
type ReportsHandler struct {
	reports   ReportService
	maxUpload int64
}

// NewReportsHandler creates a ReportsHandler accepting signed PDFs of up to
// maxUpload bytes.
func NewReportsHandler(reports ReportService, maxUpload int64) *ReportsHandler {
	return &ReportsHandler{reports: reports, maxUpload: maxUpload}
}

// viewer returns the caller as a report viewer, or writes the error.
func (h *ReportsHandler) viewer(c *gin.Context) (domain.ReportViewer, bool) {
	v, err := h.reports.Viewer(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return v, false
	}

	return v, true
}

// List returns a page of the reports the caller sees (mission, signed, before,
// limit).
func (h *ReportsHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	f := domain.ReportFilter{MissionID: c.Query("mission"), Page: p}
	if c.Query("signed") != "" {
		signed, ok := parseBool(c, "signed")
		if !ok {
			return
		}

		f.Signed = &signed
	}

	if f.Viewer, ok = h.viewer(c); !ok {
		return
	}

	list, next, err := h.reports.List(c.Request.Context(), f)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]ReportResponse, 0, len(list))
	for _, r := range list {
		resp = append(resp, toReportSummary(r))
	}

	writeList(c, "reports", resp, next)
}

// Get returns the report with the id path parameter, with its data.
func (h *ReportsHandler) Get(c *gin.Context) {
	v, ok := h.viewer(c)
	if !ok {
		return
	}

	r, err := h.reports.Get(c.Request.Context(), c.Param("id"), v)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toReportDetail(r))
}

// Create makes a report of a done or closed mission ({"mission",
// "template"}).
func (h *ReportsHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	mission := requiredField[string](d, "mission")

	tpl := requiredField[string](d, "template")
	if !d.finish(c) {
		return
	}

	r, err := h.reports.Create(c.Request.Context(), mission.Value, tpl.Value)
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, "/api/v1/reports/"+r.ID, toReportDetail(r))
}

// signingRequest is the "signing" part of POST /api/v1/reports/{id}/signed.
type signingRequest struct {
	Signatures []struct {
		UserID   *string   `json:"user_id"`
		Name     string    `json:"name"`
		SignedAt time.Time `json:"signed_at"`
	} `json:"signatures"`
	Note string `json:"note"`
}

// Sign uploads the signed PDF of the report with the id path parameter, once:
// a multipart/form-data body with a "signing" JSON part (signatures, note) and
// a "file" part. The signatures may be left out when the PDF's signature
// fields are signed.
func (h *ReportsHandler) Sign(c *gin.Context) {
	if mediaType, _, _ := mime.ParseMediaType(c.ContentType()); mediaType != "multipart/form-data" {
		problem.Write(c, http.StatusUnsupportedMediaType, "use multipart/form-data")
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, h.maxUpload)
	if err := c.Request.ParseMultipartForm(multipartMemory); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			problem.Write(c, http.StatusRequestEntityTooLarge, fmt.Sprintf("request body larger than %d bytes", h.maxUpload))
			return
		}

		problem.Write(c, http.StatusBadRequest, "malformed multipart body")

		return
	}

	form := c.Request.MultipartForm
	defer func() { _ = form.RemoveAll() }()

	raw, err := jsonPart(form, "signing")
	if err != nil {
		problem.Write(c, http.StatusBadRequest, err.Error())
		return
	}

	var req signingRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		problem.Write(c, http.StatusBadRequest, "signing must be a JSON object with signatures and note")
		return
	}

	files := form.File["file"]
	if len(files) != 1 {
		problem.Write(c, http.StatusBadRequest, "exactly one file part is required")
		return
	}

	file, err := files[0].Open()
	if err != nil {
		internalError(c, fmt.Errorf("opening signed report upload: %w", err))
		return
	}

	defer func() { _ = file.Close() }()

	sigs := make([]domain.Signature, len(req.Signatures))
	for i, s := range req.Signatures {
		sigs[i] = domain.Signature{UserID: deref(s.UserID), Name: s.Name, SignedAt: s.SignedAt}
	}

	v, ok := h.viewer(c)
	if !ok {
		return
	}

	r, err := h.reports.Sign(c.Request.Context(), c.Param("id"), usecase.SignedReport{Content: file, Signatures: sigs, Note: req.Note}, v)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toReportDetail(r))
}

// Share replaces the users and groups the report with the id path parameter
// is shared with ({"users": [user IDs], "groups": [group names]}).
func (h *ReportsHandler) Share(c *gin.Context) {
	d := readBody(c, modePut)
	if d == nil {
		return
	}

	users := field[[]string](d, "users")

	groups := field[[]string](d, "groups")
	if !d.finish(c) {
		return
	}

	v, ok := h.viewer(c)
	if !ok {
		return
	}

	r, err := h.reports.Share(c.Request.Context(), c.Param("id"), usecase.ReportShares{Users: users.Value, Groups: groups.Value}, v)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toReportDetail(r))
}

// PDF serves the generated PDF of the report with the id path parameter.
func (h *ReportsHandler) PDF(c *gin.Context) { h.servePDF(c, h.reports.OpenPDF, generatedPDF) }

// SignedPDF serves the signed PDF of the report with the id path parameter.
func (h *ReportsHandler) SignedPDF(c *gin.Context) { h.servePDF(c, h.reports.OpenSignedPDF, signedPDF) }

// pdfOpener opens one of the PDFs of a report.
type pdfOpener func(ctx context.Context, id string, v domain.ReportViewer) (domain.Report, io.ReadSeekCloser, error)

// pdfFile names the PDF of a report a pdfOpener opens: its file name, when it
// was made and its digest.
type pdfFile func(r domain.Report) (name string, modified time.Time, digest string)

func generatedPDF(r domain.Report) (name string, modified time.Time, digest string) {
	return "report-" + r.ID + ".pdf", r.CreatedAt, r.PDFDigest
}

func signedPDF(r domain.Report) (name string, modified time.Time, digest string) {
	return "report-" + r.ID + "-signed.pdf", r.Signed.UploadedAt, r.Signed.Digest
}

func (h *ReportsHandler) servePDF(c *gin.Context, open pdfOpener, file pdfFile) {
	v, ok := h.viewer(c)
	if !ok {
		return
	}

	r, content, err := open(c.Request.Context(), c.Param("id"), v)
	if err != nil {
		writeError(c, err)
		return
	}

	defer func() { _ = content.Close() }()

	name, modified, digest := file(r)
	hdr := c.Writer.Header()
	hdr.Set("Content-Type", "application/pdf")
	hdr.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{dispositionFilename: name}))
	hdr.Set("X-Content-Type-Options", "nosniff")
	// The content is addressed by its digest, so it never changes.
	hdr.Set("ETag", `"`+digest+`"`)
	hdr.Set("Cache-Control", immutableCacheControl)
	http.ServeContent(c.Writer, c.Request, "", modified, content)
}

// toReportDetail is toReportSummary with the data the report was rendered
// from.
func toReportDetail(r domain.Report) ReportResponse {
	out := toReportSummary(r)
	out.Data = r.Data

	return out
}

// toReportSummary returns r without its data, as lists show it.
func toReportSummary(r domain.Report) ReportResponse {
	out := ReportResponse{
		ID: r.ID, Mission: r.MissionID, Template: r.TemplateID, PDFSize: r.PDFSize,
		SharedUsers: slicesx.NonNil(r.SharedUsers), SharedGroups: slicesx.NonNil(r.SharedGroups),
		Embeds: toEmbeddedFiles(r.Embedded), SignatureFields: toReportSignatureFields(r.SignatureFields),
		MetaResponse: toMetaResponse(r.Meta),
	}
	if s := r.Signed; s != nil {
		sigs := make([]SignatureResponse, len(s.Signatures))
		for i, x := range s.Signatures {
			sigs[i] = SignatureResponse{UserID: optionalID(x.UserID), Name: x.Name, SignedAt: formatTime(x.SignedAt)}
		}

		out.Signed = &ReportSigningResponse{
			Size: s.Size, Signatures: sigs, Note: s.Note, UploadedBy: s.UploadedBy, UploadedAt: formatTime(s.UploadedAt),
		}
	}

	return out
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}

	return *p
}
