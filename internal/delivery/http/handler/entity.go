package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// maxJSONBody limits JSON request bodies.
const maxJSONBody = 1 << 20

// readOnlyFields are response fields that requests may echo back; they are
// ignored on input.
var readOnlyFields = []string{"id", "created_at", "created_by", "updated_at", "updated_by"}

// writeError maps an error of a use case to a problem response.
func writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, usecase.ErrPDFUnavailable):
		problem.Write(c, http.StatusServiceUnavailable, usecase.ErrPDFUnavailable.Error())
		return
	case errors.Is(err, usecase.ErrPDFConversion):
		// The converter's message stays in the log.
		slog.ErrorContext(c.Request.Context(), "PDF conversion failed", "path", c.FullPath(), "error", err)
		problem.Write(c, http.StatusBadGateway, usecase.ErrPDFConversion.Error())

		return
	}

	if errors.Is(err, domain.ErrChatDisabled) {
		problem.WriteTyped(c, http.StatusForbidden, problem.TypeChatDisabled, domain.ErrChatDisabled.Error(), "")
		return
	}

	if errors.Is(err, domain.ErrSessionRequired) {
		problem.WriteTyped(c, http.StatusForbidden, problem.TypeSessionRequired, detailOf(err, domain.ErrForbidden), "")
		return
	}

	if status, detail, ok := classifyError(err); ok {
		problem.Write(c, status, detail)
		return
	}

	internalError(c, err)
}

// errorStatuses maps the use case errors that callers can act on to their
// HTTP status; anything else is an internal error.
var errorStatuses = []struct {
	target error
	status int
}{
	{domain.ErrNotFound, http.StatusNotFound},
	{domain.ErrInvalid, http.StatusBadRequest},
	{usecase.ErrInvalidFilter, http.StatusBadRequest},
	{domain.ErrInvalidReference, http.StatusUnprocessableEntity},
	{domain.ErrDuplicate, http.StatusConflict},
	{domain.ErrMissionClosed, http.StatusConflict},
	{domain.ErrConflict, http.StatusConflict},
	{domain.ErrPreconditionFailed, http.StatusPreconditionFailed},
	{domain.ErrNoActor, http.StatusForbidden},
	{domain.ErrForbidden, http.StatusForbidden},
	{usecase.ErrTemplateRender, http.StatusUnprocessableEntity},
	{usecase.ErrNotPDF, http.StatusUnsupportedMediaType},
}

// classifyError returns the status and client-safe detail of a use case error
// listed in errorStatuses; ok is false for an internal error.
func classifyError(err error) (status int, detail string, ok bool) {
	for _, m := range errorStatuses {
		if errors.Is(err, m.target) {
			return m.status, detailOf(err, m.target), true
		}
	}

	return 0, "", false
}

// detailOf returns the part of err's message from target onward, dropping the
// internal context added while the error travelled up.
func detailOf(err, target error) string {
	msg := err.Error()
	if i := strings.LastIndex(msg, target.Error()); i >= 0 {
		return msg[i:]
	}

	return target.Error()
}

// writeList writes a page of items under key with the next page cursor.
func writeList[T any](c *gin.Context, key string, items []T, next string) {
	resp := gin.H{key: items}
	if next != "" {
		resp["next_before"] = next
	}

	c.JSON(http.StatusOK, resp)
}

// writeCreated writes v with 201 and the Location of the new entity.
func writeCreated(c *gin.Context, location string, v any) {
	c.Header("Location", location)
	writeEntity(c, http.StatusCreated, v)
}

// writeCreatedOrError writes err when it is set and the entity resp returns,
// created at location, otherwise.
func writeCreatedOrError(c *gin.Context, err error, location string, resp func() any) {
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, location, resp())
}

// parsePage reads the before and limit query parameters. It writes a 400
// response and returns false if limit is malformed.
func parsePage(c *gin.Context) (domain.Page, bool) {
	p := domain.Page{Before: c.Query("before")}
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			problem.Write(c, http.StatusBadRequest, "limit must be an integer")
			return p, false
		}

		p.Limit = n
	}

	return p, true
}

// parseBool reads an optional boolean query parameter.
func parseBool(c *gin.Context, name string) (bool, bool) {
	v := c.Query(name)
	if v == "" {
		return false, true
	}

	b, err := strconv.ParseBool(v)
	if err != nil {
		problem.Write(c, http.StatusBadRequest, name+" must be a boolean")
		return false, false
	}

	return b, true
}

// parsePositiveInt reads an optional query parameter that must be an integer
// of at least 1; 0 stands for its absence.
func parsePositiveInt(c *gin.Context, name string) (int, bool) {
	v := c.Query(name)
	if v == "" {
		return 0, true
	}

	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		problem.Write(c, http.StatusBadRequest, name+" must be a positive integer")
		return 0, false
	}

	return n, true
}

// parseTime reads an optional RFC 3339 timestamp query parameter.
func parseTime(c *gin.Context, name string) (time.Time, bool) {
	v := c.Query(name)
	if v == "" {
		return time.Time{}, true
	}

	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		problem.Write(c, http.StatusBadRequest, name+" must be an RFC 3339 timestamp")
		return time.Time{}, false
	}

	return t, true
}

// decodeMode is how a request body is decoded.
type decodeMode int

const (
	// modeCreate: fields are optional unless declared required.
	modeCreate decodeMode = iota
	// modePut: the full representation, every writable field is required.
	modePut
	// modePatch: a JSON merge patch, every field is optional.
	modePatch
)

// bodyDecoder decodes the fields of a JSON object one by one and remembers
// the first problem.
type bodyDecoder struct {
	fields map[string]json.RawMessage
	mode   decodeMode
	err    error
}

// readBody reads the JSON object of the request. It writes a 400 (or 413)
// response and returns nil on failure.
func readBody(c *gin.Context, mode decodeMode) *bodyDecoder {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxJSONBody))
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			problem.Write(c, http.StatusRequestEntityTooLarge, "request body too large")
			return nil
		}

		problem.Write(c, http.StatusBadRequest, "reading request body failed")

		return nil
	}

	d, err := decodeObject(raw, mode)
	if err != nil {
		problem.Write(c, http.StatusBadRequest, err.Error())
		return nil
	}

	return d
}

// decodeObject parses raw as a JSON object.
func decodeObject(raw []byte, mode decodeMode) (*bodyDecoder, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return nil, errors.New("request body must be a JSON object")
	}

	return &bodyDecoder{fields: fields, mode: mode}, nil
}

func (d *bodyDecoder) fail(format string, args ...any) {
	if d.err == nil {
		d.err = fmt.Errorf(format, args...)
	}
}

// finish ignores the read-only fields and reports the first problem, or an
// unknown field. It writes a 400 response and returns false on failure.
func (d *bodyDecoder) finish(c *gin.Context, readOnly ...string) bool {
	for _, k := range append(readOnly, readOnlyFields...) {
		delete(d.fields, k)
	}

	if d.err == nil && len(d.fields) > 0 {
		keys := make([]string, 0, len(d.fields))
		for k := range d.fields {
			keys = append(keys, k)
		}

		slices.Sort(keys)
		d.fail("unknown field %q", keys[0])
	}

	if d.err != nil {
		problem.Write(c, http.StatusBadRequest, d.err.Error())
		return false
	}

	return true
}

// field decodes the optional field key (required in modePut).
func field[T any](d *bodyDecoder, key string) usecase.Field[T] {
	return decodeField[T](d, key, d.mode == modePut)
}

// requiredField decodes the field key, which must be present except in
// modePatch.
func requiredField[T any](d *bodyDecoder, key string) usecase.Field[T] {
	return decodeField[T](d, key, d.mode != modePatch)
}

func decodeField[T any](d *bodyDecoder, key string, required bool) usecase.Field[T] {
	raw, ok := d.fields[key]
	delete(d.fields, key)

	if !ok {
		if required {
			d.fail("%s is required", key)
		}

		return usecase.Field[T]{}
	}

	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		if typeErr, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
			d.fail("%s must be of type %s", key, jsonType(typeErr.Type.Kind().String()))
		} else {
			d.fail("%s is malformed", key)
		}

		return usecase.Field[T]{}
	}

	return usecase.Set(v)
}

func jsonType(goKind string) string {
	switch goKind {
	case "string":
		return "string"
	case "slice":
		return "array"
	case "struct", "map":
		return "object"
	case "bool":
		return "boolean"
	default:
		return "number"
	}
}

// nullableID turns a decoded nullable ID into the domain form ("" for none).
func nullableID(f usecase.Field[*string]) usecase.Field[string] {
	if !f.Set {
		return usecase.Field[string]{}
	}

	if f.Value == nil {
		return usecase.Set("")
	}

	return usecase.Set(*f.Value)
}

// nullableTime parses a decoded nullable RFC 3339 timestamp.
func nullableTime(d *bodyDecoder, key string, f usecase.Field[*string]) usecase.Field[*time.Time] {
	if !f.Set {
		return usecase.Field[*time.Time]{}
	}

	if f.Value == nil {
		return usecase.Set[*time.Time](nil)
	}

	t, err := time.Parse(time.RFC3339Nano, *f.Value)
	if err != nil {
		d.fail("%s must be an RFC 3339 timestamp", key)
		return usecase.Field[*time.Time]{}
	}

	return usecase.Set(&t)
}

// optionalID renders a domain ID ("" for none) as a nullable JSON value.
func optionalID(id string) *string {
	if id == "" {
		return nil
	}

	return &id
}

// optionalString renders a text ("" for none) as a nullable JSON value.
func optionalString(s string) *string {
	if s == "" {
		return nil
	}

	return &s
}

// optionalTime renders a nullable timestamp.
func optionalTime(t *time.Time) *string {
	if t == nil {
		return nil
	}

	s := formatTime(*t)

	return &s
}

// RevocationResponse is embedded in revocable entities; all fields are null
// while the entity is active.
type RevocationResponse struct {
	RevokedAt    *string `json:"revoked_at"`
	RevokeReason *string `json:"revoke_reason"`
	RevokedBy    *string `json:"revoked_by"`
}

func toRevocationResponse(r *domain.Revocation) RevocationResponse {
	if r == nil {
		return RevocationResponse{}
	}

	at := formatTime(r.At)

	return RevocationResponse{RevokedAt: &at, RevokeReason: &r.Reason, RevokedBy: &r.By}
}

// readRevokeReason reads the reason of a revoke request.
func readRevokeReason(c *gin.Context) (string, bool) {
	d := readBody(c, modeCreate)
	if d == nil {
		return "", false
	}

	reason := requiredField[string](d, "reason")
	if !d.finish(c) {
		return "", false
	}

	return reason.Value, true
}
