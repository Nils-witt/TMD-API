package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/delivery/http/problem"
	"nilswitt.dev/tmd-api/internal/domain"
)

// maxChangesetBody caps a change group's body, which may carry many
// shapes; a single shape fits maxJSONBody.
const maxChangesetBody = 16 << 20

// SketchShapeResponse is the JSON representation of a sketch shape.
type SketchShapeResponse struct {
	ID string `json:"id"`
	// ScopeID is the scope whose sketch holds the shape, null for Global.
	ScopeID     *string         `json:"scope_id"`
	GroupID     *string         `json:"group_id"`
	Name        string          `json:"name"`
	Kind        string          `json:"kind"`
	Geometry    json.RawMessage `json:"geometry"`
	Color       string          `json:"color"`
	Fill        bool            `json:"fill"`
	FillOpacity float64         `json:"fill_opacity"`
	// Radius is a circle's radius in metres, null for other kinds.
	Radius *float64 `json:"radius"`
	// Sign holds a sign's parts, null for other kinds.
	Sign map[string]string `json:"sign"`
	MetaResponse
}

// SketchGroupResponse is the JSON representation of a sketch group.
type SketchGroupResponse struct {
	ID string `json:"id"`
	// ScopeID is the scope whose sketch holds the group, null for Global.
	ScopeID  *string `json:"scope_id"`
	ParentID *string `json:"parent_id"`
	Name     string  `json:"name"`
	MetaResponse
}

// SketchChangeResponse is one change listed by the history or timeline.
type SketchChangeResponse struct {
	Action string `json:"action"`
	ID     string `json:"id"`
	Name   string `json:"name"`
}

// SketchHistoryResponse is an entry of the drawing history.
type SketchHistoryResponse struct {
	ID          string                 `json:"id"`
	Action      string                 `json:"action"`
	Description string                 `json:"description"`
	Changes     []SketchChangeResponse `json:"changes"`
	CreatedAt   string                 `json:"created_at"`
	CreatedBy   string                 `json:"created_by"`
	UpdatedAt   string                 `json:"updated_at"`
}

// SketchTimelineResponse is a point of the timeline; Snapshot only when
// the point is read on its own.
type SketchTimelineResponse struct {
	ID          string                 `json:"id"`
	Description string                 `json:"description"`
	Changes     []SketchChangeResponse `json:"changes"`
	Sealed      bool                   `json:"sealed"`
	ShapeCount  int                    `json:"shape_count"`
	GroupCount  int                    `json:"group_count"`
	CreatedAt   string                 `json:"created_at"`
	CreatedBy   string                 `json:"created_by"`
	UpdatedAt   string                 `json:"updated_at"`
	Snapshot    json.RawMessage        `json:"snapshot,omitempty"`
}

// SketchesHandler serves the sketch routes of /api/v1.
type SketchesHandler struct {
	sketches SketchService
}

// NewSketchesHandler creates a SketchesHandler.
func NewSketchesHandler(sketches SketchService) *SketchesHandler {
	return &SketchesHandler{sketches: sketches}
}

// ListShapes returns a page of the sketch's shapes (before, limit), or with
// sub_scopes those of the sub scopes' sketches.
func (h *SketchesHandler) ListShapes(c *gin.Context) {
	listSketch(c, "sketch_shapes", h.sketches.ListShapes, h.sketches.ListSubScopeShapes, toSketchShapeResponse)
}

// listSketch writes a page of a sketch table: the session scope's own rows,
// or with sub_scopes those of its sub scopes' sketches.
func listSketch[T, R any](
	c *gin.Context,
	key string,
	own, sub func(context.Context, domain.Page) ([]T, string, error),
	toResponse func(T) R,
) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	subScopes, ok := parseBool(c, "sub_scopes")
	if !ok {
		return
	}

	list := own
	if subScopes {
		list = sub
	}

	rows, next, err := list(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]R, 0, len(rows))
	for _, r := range rows {
		resp = append(resp, toResponse(r))
	}

	writeList(c, key, resp, next)
}

// PutShape creates or replaces the shape with the id path parameter.
func (h *SketchesHandler) PutShape(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	sh := decodeSketchShape(d)
	if !d.finish(c) {
		return
	}

	sh.ID = c.Param("id")

	out, created, err := h.sketches.PutShape(c.Request.Context(), sh)
	writePut(c, err, created, "/api/v1/sketch-shapes/"+out.ID, func() any { return toSketchShapeResponse(out) })
}

// writePut writes the outcome of a PUT that creates or replaces: err, the
// new entity with 201, or the replaced one with 200.
func writePut(c *gin.Context, err error, created bool, location string, resp func() any) {
	switch {
	case err != nil:
		writeError(c, err)
	case created:
		writeCreated(c, location, resp())
	default:
		writeEntity(c, http.StatusOK, resp())
	}
}

// DeleteShape deletes the shape with the id path parameter.
func (h *SketchesHandler) DeleteShape(c *gin.Context) {
	if err := h.sketches.DeleteShape(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// ListGroups returns a page of the sketch's groups (before, limit), or with
// sub_scopes those of the sub scopes' sketches.
func (h *SketchesHandler) ListGroups(c *gin.Context) {
	listSketch(c, "sketch_groups", h.sketches.ListGroups, h.sketches.ListSubScopeGroups, toSketchGroupResponse)
}

// PutGroup creates or replaces the group with the id path parameter.
func (h *SketchesHandler) PutGroup(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	g := decodeSketchGroup(d)
	if !d.finish(c) {
		return
	}

	g.ID = c.Param("id")

	out, created, err := h.sketches.PutGroup(c.Request.Context(), g)
	writePut(c, err, created, "/api/v1/sketch-groups/"+out.ID, func() any { return toSketchGroupResponse(out) })
}

// DeleteGroup deletes the group with the id path parameter; its contents
// move into its parent.
func (h *SketchesHandler) DeleteGroup(c *gin.Context) {
	if err := h.sketches.DeleteGroup(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// Clear deletes every shape and group of the sketch.
func (h *SketchesHandler) Clear(c *gin.Context) {
	if err := h.sketches.Clear(c.Request.Context()); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

type sketchOpRequest struct {
	Op    string          `json:"op"`
	ID    string          `json:"id"`
	Shape json.RawMessage `json:"shape"`
	Group json.RawMessage `json:"group"`
}

// Commit applies a change group ({description, ops}) and returns the
// sketch after it.
func (h *SketchesHandler) Commit(c *gin.Context) {
	ops, description, ok := readChangeset(c)
	if !ok {
		return
	}

	after, err := h.sketches.Commit(c.Request.Context(), description, ops)
	if err != nil {
		writeError(c, err)
		return
	}

	shapes := make([]SketchShapeResponse, 0, len(after.Shapes))
	for _, s := range after.Shapes {
		shapes = append(shapes, toSketchShapeResponse(s))
	}

	groups := make([]SketchGroupResponse, 0, len(after.Groups))
	for _, g := range after.Groups {
		groups = append(groups, toSketchGroupResponse(g))
	}

	c.JSON(http.StatusOK, gin.H{"sketch_shapes": shapes, "sketch_groups": groups})
}

// readChangeset decodes a change group's body. It writes a 400 (or 413)
// response and returns false on failure.
func readChangeset(c *gin.Context) ([]domain.SketchOp, string, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxChangesetBody))
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			problem.Write(c, http.StatusRequestEntityTooLarge, "request body too large")
			return nil, "", false
		}

		problem.Write(c, http.StatusBadRequest, "reading request body failed")

		return nil, "", false
	}

	var body struct {
		Description string            `json:"description"`
		Ops         []sketchOpRequest `json:"ops"`
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&body); err != nil {
		problem.Write(c, http.StatusBadRequest, "request body must be a JSON object with description and ops")
		return nil, "", false
	}

	if len(body.Ops) > domain.SketchChangesetMaxOps {
		problem.Write(c, http.StatusBadRequest, fmt.Sprintf("a change group has at most %d operations", domain.SketchChangesetMaxOps))
		return nil, "", false
	}

	ops := make([]domain.SketchOp, 0, len(body.Ops))

	for i, o := range body.Ops {
		op, err := toSketchOp(o)
		if err != nil {
			problem.Write(c, http.StatusBadRequest, fmt.Sprintf("operation %d: %v", i, err))
			return nil, "", false
		}

		ops = append(ops, op)
	}

	return ops, body.Description, true
}

func toSketchOp(o sketchOpRequest) (domain.SketchOp, error) {
	op := domain.SketchOp{Op: o.Op, ID: o.ID}

	var (
		raw  json.RawMessage
		read func(*bodyDecoder)
	)

	switch o.Op {
	case domain.SketchOpPutShape:
		raw = o.Shape
		read = func(d *bodyDecoder) {
			op.Shape = decodeSketchShape(d)
			op.Shape.ID = requiredField[string](d, "id").Value
		}
	case domain.SketchOpPutGroup:
		raw = o.Group
		read = func(d *bodyDecoder) {
			op.Group = decodeSketchGroup(d)
			op.Group.ID = requiredField[string](d, "id").Value
		}
	case domain.SketchOpDeleteShape, domain.SketchOpDeleteGroup:
		if o.ID == "" {
			return op, errors.New("id is required")
		}

		return op, nil
	default:
		return op, fmt.Errorf("unknown op %q", o.Op)
	}

	d, err := decodeObject(raw, modeCreate)
	if err != nil {
		return op, fmt.Errorf("%s needs an object: %w", o.Op, err)
	}

	read(d)

	for _, k := range readOnlyFields {
		delete(d.fields, k)
	}

	if d.err == nil && len(d.fields) > 0 {
		d.fail("unknown field %q", slices.Min(slices.Collect(maps.Keys(d.fields))))
	}

	return op, d.err
}

func decodeSketchShape(d *bodyDecoder) domain.SketchShape {
	s := domain.SketchShape{
		GroupID:  nullableID(field[*string](d, "group_id")).Value,
		Name:     requiredField[string](d, "name").Value,
		Kind:     requiredField[string](d, "kind").Value,
		Geometry: requiredField[json.RawMessage](d, "geometry").Value,
		Color:    requiredField[string](d, "color").Value,
		Fill:     field[bool](d, "fill").Value,
		Sign:     field[map[string]string](d, "sign").Value,
	}

	if r := field[*float64](d, "radius").Value; r != nil {
		s.Radius = *r
	}

	// Optional even in a PUT, so clients from before it keep working.
	s.FillOpacity = domain.DefaultSketchFillOpacity
	if o := decodeField[*float64](d, "fill_opacity", false).Value; o != nil {
		s.FillOpacity = *o
	}

	return s
}

func decodeSketchGroup(d *bodyDecoder) domain.SketchGroup {
	return domain.SketchGroup{
		ParentID: nullableID(field[*string](d, "parent_id")).Value,
		Name:     requiredField[string](d, "name").Value,
	}
}

// History returns a page of the drawing history (before, limit).
func (h *SketchesHandler) History(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	es, next, err := h.sketches.History(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]SketchHistoryResponse, 0, len(es))
	for _, e := range es {
		resp = append(resp, SketchHistoryResponse{
			ID: e.ID, Action: e.Action, Description: e.Description, Changes: toSketchChanges(e.Changes),
			CreatedAt: formatTime(e.CreatedAt), CreatedBy: e.CreatedBy, UpdatedAt: formatTime(e.UpdatedAt),
		})
	}

	writeList(c, "sketch_history", resp, next)
}

// ClearHistory deletes the drawing history.
func (h *SketchesHandler) ClearHistory(c *gin.Context) {
	if err := h.sketches.ClearHistory(c.Request.Context()); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// Timeline returns a page of the timeline's points without snapshots
// (before, limit).
func (h *SketchesHandler) Timeline(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	ps, next, err := h.sketches.Timeline(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]SketchTimelineResponse, 0, len(ps))
	for _, pt := range ps {
		resp = append(resp, toSketchTimelineResponse(pt))
	}

	writeList(c, "sketch_timeline", resp, next)
}

// TimelinePoint returns the timeline point with the id path parameter with
// its snapshot.
func (h *SketchesHandler) TimelinePoint(c *gin.Context) {
	pt, err := h.sketches.TimelinePoint(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	c.JSON(http.StatusOK, toSketchTimelineResponse(pt))
}

func toSketchTimelineResponse(p domain.SketchTimelinePoint) SketchTimelineResponse {
	return SketchTimelineResponse{
		ID: p.ID, Description: p.Description, Changes: toSketchChanges(p.Changes), Sealed: p.Sealed,
		ShapeCount: p.ShapeCount, GroupCount: p.GroupCount,
		CreatedAt: formatTime(p.CreatedAt), CreatedBy: p.CreatedBy, UpdatedAt: formatTime(p.UpdatedAt),
		Snapshot: p.Snapshot,
	}
}

func toSketchChanges(cs []domain.SketchChange) []SketchChangeResponse {
	out := make([]SketchChangeResponse, 0, len(cs))
	for _, c := range cs {
		out = append(out, SketchChangeResponse(c))
	}

	return out
}

func toSketchShapeResponse(s domain.SketchShape) SketchShapeResponse {
	r := SketchShapeResponse{
		ID: s.ID, ScopeID: optionalID(s.ScopeID), GroupID: optionalID(s.GroupID), Name: s.Name, Kind: s.Kind, Geometry: s.Geometry,
		Color: s.Color, Fill: s.Fill, FillOpacity: s.FillOpacity, MetaResponse: toMetaResponse(s.Meta),
	}

	if s.Kind == domain.SketchKindCircle {
		r.Radius = &s.Radius
	}

	if s.Kind == domain.SketchKindSign {
		r.Sign = s.Sign
	}

	return r
}

func toSketchGroupResponse(g domain.SketchGroup) SketchGroupResponse {
	return SketchGroupResponse{
		ID: g.ID, ScopeID: optionalID(g.ScopeID), ParentID: optionalID(g.ParentID), Name: g.Name, MetaResponse: toMetaResponse(g.Meta),
	}
}
