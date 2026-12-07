package handler

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// multipartMemory is how much of a multipart body is kept in memory; the
// rest is buffered in temporary files.
const multipartMemory = 8 << 20

// LogEntryResponse is the JSON representation of a log entry.
type LogEntryResponse struct {
	ID       string  `json:"id"`
	Mission  string  `json:"mission"`
	TypeID   *string `json:"type_id"`
	Text     string  `json:"text"`
	Sender   string  `json:"sender"`
	Receiver string  `json:"receiver"`
	RevocationResponse
	MetaResponse
}

// LogFileResponse is the JSON representation of a log file's metadata.
type LogFileResponse struct {
	ID          string `json:"id"`
	Mission     string `json:"mission"`
	Entry       string `json:"entry"`
	Name        string `json:"name"`
	ContentText string `json:"content_text"`
	Type        string `json:"type"`
	MediaType   string `json:"media_type"`
	Size        int64  `json:"size"`
	Digest      string `json:"digest"`
	// PinnedAt and PinnedBy are null unless the file is pinned.
	PinnedAt *string `json:"pinned_at"`
	PinnedBy *string `json:"pinned_by"`
	RevocationResponse
	MetaResponse
}

// LogEntryCreatedResponse is returned by POST /api/v1/log-entries.
type LogEntryCreatedResponse struct {
	Entry LogEntryResponse  `json:"entry"`
	Files []LogFileResponse `json:"files"`
}

// fileMeta describes one uploaded file in the entry JSON.
type fileMeta struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	ContentText string `json:"content_text"`
}

// LogbookHandler serves the /api/v1/log-entries and /api/v1/log-files routes.
type LogbookHandler struct {
	logbook   LogbookService
	maxUpload int64
}

// NewLogbookHandler creates a LogbookHandler accepting request bodies of up
// to maxUpload bytes when creating entries with files.
func NewLogbookHandler(logbook LogbookService, maxUpload int64) *LogbookHandler {
	return &LogbookHandler{logbook: logbook, maxUpload: maxUpload}
}

// ListEntries returns a page of a mission's log entries (mission, before,
// limit, include_revoked).
func (h *LogbookHandler) ListEntries(c *gin.Context) {
	f, ok := parseLogFilter(c)
	if !ok {
		return
	}

	if c.Query("entry") != "" {
		problem.Write(c, http.StatusBadRequest, "unknown query parameter entry")
		return
	}

	entries, next, err := h.logbook.ListEntries(c.Request.Context(), f)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]LogEntryResponse, 0, len(entries))
	for _, e := range entries {
		resp = append(resp, toLogEntryResponse(e))
	}

	writeList(c, "log_entries", resp, next)
}

// GetEntry returns the active log entry with the id path parameter.
func (h *LogbookHandler) GetEntry(c *gin.Context) {
	e, err := h.logbook.GetEntry(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toLogEntryResponse(e))
}

// CreateEntry adds a log entry, from a JSON body (no files) or a
// multipart/form-data body with an "entry" JSON part and one "files" part per
// file, matched in order to entry.files.
func (h *LogbookHandler) CreateEntry(c *gin.Context) {
	d, uploads, cleanup := readBodyWithFiles(c, h.maxUpload, "entry")
	defer cleanup()

	if d == nil {
		return
	}

	e := domain.LogEntry{
		MissionID: requiredField[string](d, "mission").Value,
		TypeID:    nullableID(field[*string](d, "type_id")).Value,
		Text:      requiredField[string](d, "text").Value,
		Sender:    field[string](d, "sender").Value,
		Receiver:  field[string](d, "receiver").Value,
	}

	metas := field[[]fileMeta](d, "files").Value
	if !d.finish(c) {
		return
	}

	if len(metas) != len(uploads) {
		problem.Write(c, http.StatusBadRequest,
			fmt.Sprintf("entry.files describes %d files but %d files parts were sent", len(metas), len(uploads)))

		return
	}

	files, closeAll, err := openUploads(metas, uploads)
	defer closeAll()

	if err != nil {
		internalError(c, err)
		return
	}

	entry, stored, err := h.logbook.CreateEntry(c.Request.Context(), e, files)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := LogEntryCreatedResponse{Entry: toLogEntryResponse(entry), Files: make([]LogFileResponse, 0, len(stored))}
	for _, f := range stored {
		resp.Files = append(resp.Files, toLogFileResponse(f))
	}

	writeCreated(c, "/api/v1/log-entries/"+entry.ID, resp)
}

// readBodyWithFiles reads a create body that is either JSON (no files) or
// multipart/form-data with the JSON object as the part named part and one
// "files" part per file, limited to maxUpload bytes. On a bad body it writes
// the problem and returns a nil decoder. cleanup removes the buffered files
// and must be called in either case.
func readBodyWithFiles(c *gin.Context, maxUpload int64, part string) (*bodyDecoder, []*multipart.FileHeader, func()) {
	noop := func() {}

	mediaType, _, _ := mime.ParseMediaType(c.ContentType())
	switch mediaType {
	case "multipart/form-data":
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxUpload)
		if err := c.Request.ParseMultipartForm(multipartMemory); err != nil {
			if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
				problem.Write(c, http.StatusRequestEntityTooLarge, fmt.Sprintf("request body larger than %d bytes", maxUpload))
				return nil, nil, noop
			}

			problem.Write(c, http.StatusBadRequest, "malformed multipart body")

			return nil, nil, noop
		}

		form := c.Request.MultipartForm
		cleanup := func() { _ = form.RemoveAll() }

		body, err := jsonPart(form, part)
		if err != nil {
			problem.Write(c, http.StatusBadRequest, err.Error())
			return nil, nil, cleanup
		}

		d, err := decodeObject(body, modeCreate)
		if err != nil {
			problem.Write(c, http.StatusBadRequest, part+": "+err.Error())
			return nil, nil, cleanup
		}

		return d, form.File["files"], cleanup
	case "application/json":
		return readBody(c, modeCreate), nil, noop
	default:
		problem.Write(c, http.StatusUnsupportedMediaType, "use application/json or multipart/form-data")
		return nil, nil, noop
	}
}

// jsonPart returns the JSON part name of a multipart form, sent either as a
// plain field or as a file part.
func jsonPart(form *multipart.Form, name string) ([]byte, error) {
	values, files := form.Value[name], form.File[name]
	switch {
	case len(values) == 1 && len(files) == 0:
		return []byte(values[0]), nil
	case len(values) == 0 && len(files) == 1:
		f, err := files[0].Open()
		if err != nil {
			return nil, fmt.Errorf("reading %s part: %w", name, err)
		}
		defer func() { _ = f.Close() }()

		b, err := io.ReadAll(io.LimitReader(f, maxJSONBody+1))
		if err != nil {
			return nil, fmt.Errorf("reading %s part: %w", name, err)
		}

		if len(b) > maxJSONBody {
			return nil, fmt.Errorf("%s part too large", name)
		}

		return b, nil
	default:
		return nil, fmt.Errorf("exactly one %s part is required", name)
	}
}

// openUploads opens the uploaded files. The returned function closes them.
func openUploads(metas []fileMeta, uploads []*multipart.FileHeader) ([]usecase.FileUpload, func(), error) {
	var opened []io.Closer

	closeAll := func() {
		for _, f := range opened {
			_ = f.Close()
		}
	}

	files := make([]usecase.FileUpload, 0, len(uploads))
	for i, fh := range uploads {
		f, err := fh.Open()
		if err != nil {
			return nil, closeAll, fmt.Errorf("opening upload %d: %w", i, err)
		}

		opened = append(opened, f)

		name := metas[i].Name
		if name == "" {
			name = fh.Filename
		}

		files = append(files, usecase.FileUpload{
			Name: name, TypeID: metas[i].Type, ContentText: metas[i].ContentText,
			MediaType: fh.Header.Get("Content-Type"), Content: f,
		})
	}

	return files, closeAll, nil
}

// RevokeEntry revokes the log entry with the id path parameter and its files.
func (h *LogbookHandler) RevokeEntry(c *gin.Context) {
	reason, ok := readRevokeReason(c)
	if !ok {
		return
	}

	e, err := h.logbook.RevokeEntry(c.Request.Context(), c.Param("id"), reason)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toLogEntryResponse(e))
}

// ListFiles returns a page of a mission's log files (mission, entry, before,
// limit, include_revoked).
func (h *LogbookHandler) ListFiles(c *gin.Context) {
	f, ok := parseLogFilter(c)
	if !ok {
		return
	}

	f.EntryID = c.Query("entry")

	files, next, err := h.logbook.ListFiles(c.Request.Context(), f)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]LogFileResponse, 0, len(files))
	for _, lf := range files {
		resp = append(resp, toLogFileResponse(lf))
	}

	writeList(c, "log_files", resp, next)
}

// GetFile returns the metadata of the active log file with the id path
// parameter.
func (h *LogbookHandler) GetFile(c *gin.Context) {
	f, err := h.logbook.GetFile(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toLogFileResponse(f))
}

// FileContent streams the content of the active log file with the id path
// parameter as an attachment (range requests supported).
func (h *LogbookHandler) FileContent(c *gin.Context) {
	f, content, err := h.logbook.OpenFile(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}
	defer func() { _ = content.Close() }()

	hdr := c.Writer.Header()
	hdr.Set("Content-Type", f.MediaType)
	hdr.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{dispositionFilename: f.Name}))
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	hdr.Set("ETag", `"`+f.Digest+`"`)
	http.ServeContent(c.Writer, c.Request, "", f.CreatedAt, content)
}

// RevokeFile revokes the log file with the id path parameter.
func (h *LogbookHandler) RevokeFile(c *gin.Context) {
	reason, ok := readRevokeReason(c)
	if !ok {
		return
	}

	f, err := h.logbook.RevokeFile(c.Request.Context(), c.Param("id"), reason)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toLogFileResponse(f))
}

// PinFile (PUT) pins the log file with the id path parameter.
func (h *LogbookHandler) PinFile(c *gin.Context) {
	f, err := h.logbook.PinFile(c.Request.Context(), c.Param("id"))
	h.writeLogFile(c, f, err)
}

// UnpinFile (DELETE) unpins the log file with the id path parameter.
func (h *LogbookHandler) UnpinFile(c *gin.Context) {
	f, err := h.logbook.UnpinFile(c.Request.Context(), c.Param("id"))
	h.writeLogFile(c, f, err)
}

func (h *LogbookHandler) writeLogFile(c *gin.Context, f domain.LogFile, err error) {
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toLogFileResponse(f))
}

func parseLogFilter(c *gin.Context) (domain.LogFilter, bool) {
	p, ok := parsePage(c)
	if !ok {
		return domain.LogFilter{}, false
	}

	revoked, ok := parseBool(c, "include_revoked")
	if !ok {
		return domain.LogFilter{}, false
	}

	return domain.LogFilter{MissionID: c.Query("mission"), IncludeRevoked: revoked, Page: p}, true
}

func toLogEntryResponse(e domain.LogEntry) LogEntryResponse {
	return LogEntryResponse{
		ID: e.ID, Mission: e.MissionID, TypeID: optionalID(e.TypeID), Text: e.Text,
		Sender: e.Sender, Receiver: e.Receiver,
		RevocationResponse: toRevocationResponse(e.Revoked), MetaResponse: toMetaResponse(e.Meta),
	}
}

func toLogFileResponse(f domain.LogFile) LogFileResponse {
	r := LogFileResponse{
		ID: f.ID, Mission: f.MissionID, Entry: f.EntryID, Name: f.Name, ContentText: f.ContentText,
		Type: f.TypeID, MediaType: f.MediaType, Size: f.Size, Digest: f.Digest,
		RevocationResponse: toRevocationResponse(f.Revoked), MetaResponse: toMetaResponse(f.Meta),
	}
	if f.Pinned != nil {
		at := formatTime(f.Pinned.At)
		r.PinnedAt, r.PinnedBy = &at, &f.Pinned.By
	}

	return r
}
