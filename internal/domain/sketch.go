package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// A scope's tactical sketch: shapes and DV 102 signs drawn on the map,
// organised in groups. Each mission scope (Global included) has one. Every
// write records an entry in the sketch's drawing history and a point on its
// timeline (SketchHistoryRules, SketchTimelineRules).

// Shape kinds.
const (
	SketchKindPoint     = "point"
	SketchKindLine      = "line"
	SketchKindPolygon   = "polygon"
	SketchKindRectangle = "rectangle"
	SketchKindCircle    = "circle"
	SketchKindFreehand  = "freehand"
	SketchKindSign      = "sign"
)

// Limits of the sketch's fields.
const (
	SketchNameMaxLen      = 200
	SketchGroupNameMaxLen = 80
	// SketchGeometryMaxBytes caps a shape's GeoJSON, a freehand area
	// included.
	SketchGeometryMaxBytes = 256 << 10
	SketchMaxVertices      = 10000
	// SketchChangesetMaxOps caps the operations of one change group.
	SketchChangesetMaxOps = 2000
	// SketchDescriptionMaxLen caps a change group's description.
	SketchDescriptionMaxLen = 500
)

// SketchShape is a shape or sign of a sketch. Its ID is chosen by the client
// (a UUID, v7 so IDs sort by drawing time), as it is the shape's GeoJSON id
// from the moment it is drawn.
type SketchShape struct {
	ID      string
	ScopeID string // empty for Global
	GroupID string // empty: not in a group
	Name    string
	Kind    string
	// Geometry is a GeoJSON Point (point, sign), LineString (line) or
	// Polygon (the areas).
	Geometry json.RawMessage
	Color    string // #rrggbb
	Fill     bool
	// FillOpacity is how opaque an area's fill is drawn, 0 to 1; other kinds
	// keep DefaultSketchFillOpacity.
	FillOpacity float64
	// Radius is a circle's radius in metres, 0 for other kinds.
	Radius float64
	// Sign describes a sign's parts (SketchSignParts), nil for other kinds.
	Sign map[string]string
	Meta Meta
}

// SketchGroup is a group of shapes, possibly inside another group.
type SketchGroup struct {
	ID       string
	ScopeID  string
	ParentID string // empty at the top level
	Name     string
	Meta     Meta
}

// Sketch is the current state of a scope's sketch.
type Sketch struct {
	Shapes []SketchShape
	Groups []SketchGroup
}

// SketchSignParts are the parts of a sign (the taktische-zeichen library's
// fields) with their maximum length. Others are dropped.
var SketchSignParts = map[string]int{
	"grundzeichen":     64,
	"organisation":     64,
	"fachaufgabe":      64,
	"einheit":          64,
	"verwaltungsstufe": 64,
	"funktion":         64,
	"symbol":           64,
	sketchSignText:     12,
	"name":             24,
	"typ":              24,
	"organisationName": 24,
	"farbe":            32,
}

// sketchSignText is the sign part with the text inside the sign.
const sketchSignText = "text"

// DefaultSketchFillOpacity is the fill opacity of a shape that names none.
const DefaultSketchFillOpacity = 0.25

var sketchColor = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// IsSketchArea reports whether kind is an area, which may be filled.
func IsSketchArea(kind string) bool {
	switch kind {
	case SketchKindPolygon, SketchKindRectangle, SketchKindCircle, SketchKindFreehand:
		return true
	default:
		return false
	}
}

func geometryTypeOf(kind string) (string, bool) {
	switch kind {
	case SketchKindPoint, SketchKindSign:
		return "Point", true
	case SketchKindLine:
		return "LineString", true
	case SketchKindPolygon, SketchKindRectangle, SketchKindCircle, SketchKindFreehand:
		return "Polygon", true
	default:
		return "", false
	}
}

// Normalize validates s and brings it into its stored form: the colour in
// lower case, the geometry compacted, unknown and empty sign parts dropped,
// the fill and its opacity only for areas and the radius only for circles. It does not check
// the group, which needs the sketch (CheckSketch).
func (s *SketchShape) Normalize() error {
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" {
		return fmt.Errorf("%w: name must not be blank", ErrInvalid)
	}

	if utf8.RuneCountInString(s.Name) > SketchNameMaxLen {
		return fmt.Errorf("%w: name is longer than %d characters", ErrInvalid, SketchNameMaxLen)
	}

	geomType, ok := geometryTypeOf(s.Kind)
	if !ok {
		return fmt.Errorf("%w: unknown kind %q", ErrInvalid, s.Kind)
	}

	s.Color = strings.ToLower(s.Color)
	if !sketchColor.MatchString(s.Color) {
		return fmt.Errorf("%w: color must be #rrggbb", ErrInvalid)
	}

	geometry, err := normalizeGeometry(s.Geometry, geomType)
	if err != nil {
		return err
	}

	s.Geometry = geometry

	if err := s.normalizeFill(); err != nil {
		return err
	}

	if s.Kind != SketchKindCircle {
		s.Radius = 0
	} else if s.Radius < 0 || math.IsNaN(s.Radius) || math.IsInf(s.Radius, 0) {
		return fmt.Errorf("%w: radius must be a positive number of metres", ErrInvalid)
	}

	if s.Kind != SketchKindSign {
		s.Sign = nil
		return nil
	}

	s.Sign = normalizeSign(s.Sign)

	return nil
}

func (s *SketchShape) normalizeFill() error {
	if !IsSketchArea(s.Kind) {
		s.Fill = false
		s.FillOpacity = DefaultSketchFillOpacity

		return nil
	}

	if !(s.FillOpacity >= 0 && s.FillOpacity <= 1) { // also NaN
		return fmt.Errorf("%w: fill_opacity must be between 0 and 1", ErrInvalid)
	}

	return nil
}

func normalizeSign(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))

	for k, v := range in {
		maxLen, known := SketchSignParts[k]
		v = strings.TrimSpace(v)

		if !known || v == "" {
			continue
		}

		if utf8.RuneCountInString(v) > maxLen {
			v = string([]rune(v)[:maxLen])
		}

		out[k] = v
	}

	return out
}

type geoJSONGeometry struct {
	Type        string          `json:"type"`
	Coordinates json.RawMessage `json:"coordinates"`
}

// normalizeGeometry checks that raw is a GeoJSON geometry of geomType with
// valid WGS 84 positions and returns it compacted, without other members.
func normalizeGeometry(raw json.RawMessage, geomType string) (json.RawMessage, error) {
	if len(raw) > SketchGeometryMaxBytes {
		return nil, fmt.Errorf("%w: geometry is larger than %d bytes", ErrInvalid, SketchGeometryMaxBytes)
	}

	var g geoJSONGeometry
	if err := json.Unmarshal(raw, &g); err != nil {
		return nil, fmt.Errorf("%w: geometry is not a GeoJSON geometry", ErrInvalid)
	}

	if g.Type != geomType {
		return nil, fmt.Errorf("%w: geometry must be a %s", ErrInvalid, geomType)
	}

	coords, count, err := parseCoordinates(g.Coordinates, geomType)
	if err != nil {
		if !errors.Is(err, ErrInvalid) {
			err = fmt.Errorf("%w: geometry coordinates are malformed", ErrInvalid)
		}

		return nil, err
	}

	if count > SketchMaxVertices {
		return nil, fmt.Errorf("%w: geometry has more than %d vertices", ErrInvalid, SketchMaxVertices)
	}

	out, err := json.Marshal(struct {
		Type        string `json:"type"`
		Coordinates any    `json:"coordinates"`
	}{geomType, coords})
	if err != nil {
		return nil, fmt.Errorf("encoding geometry: %w", err)
	}

	return out, nil
}

// parseCoordinates decodes and checks the coordinates of a geometry of
// geomType and counts its positions.
func parseCoordinates(raw json.RawMessage, geomType string) (coords any, count int, err error) {
	switch geomType {
	case "Point":
		var p []float64
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, 0, err //nolint:wrapcheck // replaced by the caller.
		}

		return p, 1, checkPosition(p)
	case "LineString":
		var line [][]float64
		if err := json.Unmarshal(raw, &line); err != nil {
			return nil, 0, err //nolint:wrapcheck // replaced by the caller.
		}

		return line, len(line), checkRing(line, 2, false)
	default:
		var rings [][][]float64
		if err := json.Unmarshal(raw, &rings); err != nil {
			return nil, 0, err //nolint:wrapcheck // replaced by the caller.
		}

		if len(rings) == 0 {
			return nil, 0, fmt.Errorf("%w: a polygon needs a ring", ErrInvalid)
		}

		for _, r := range rings {
			if err := checkRing(r, 4, true); err != nil {
				return nil, 0, err
			}

			count += len(r)
		}

		return rings, count, nil
	}
}

func checkPosition(p []float64) error {
	if len(p) < 2 || len(p) > 3 {
		return fmt.Errorf("%w: a position has two or three numbers", ErrInvalid)
	}

	if p[0] < -180 || p[0] > 180 || p[1] < -90 || p[1] > 90 {
		return fmt.Errorf("%w: a position is outside of WGS 84", ErrInvalid)
	}

	return nil
}

func checkRing(r [][]float64, minLen int, closed bool) error {
	if len(r) < minLen {
		return fmt.Errorf("%w: geometry has fewer than %d positions", ErrInvalid, minLen)
	}

	for _, p := range r {
		if err := checkPosition(p); err != nil {
			return err
		}
	}

	if closed && !slices.Equal(r[0], r[len(r)-1]) {
		return fmt.Errorf("%w: a polygon ring must be closed", ErrInvalid)
	}

	return nil
}

// Normalize validates g's name.
func (g *SketchGroup) Normalize() error {
	g.Name = strings.TrimSpace(g.Name)
	if g.Name == "" {
		return fmt.Errorf("%w: name must not be blank", ErrInvalid)
	}

	if utf8.RuneCountInString(g.Name) > SketchGroupNameMaxLen {
		return fmt.Errorf("%w: name is longer than %d characters", ErrInvalid, SketchGroupNameMaxLen)
	}

	return nil
}

// CheckSketch checks the references of s: every group a shape or group names
// exists, and no group is inside itself.
func CheckSketch(s Sketch) error {
	parent := make(map[string]string, len(s.Groups))
	for _, g := range s.Groups {
		parent[g.ID] = g.ParentID
	}

	for _, sh := range s.Shapes {
		if _, ok := parent[sh.GroupID]; sh.GroupID != "" && !ok {
			return fmt.Errorf("%w: group %q of shape %q does not exist", ErrInvalidReference, sh.GroupID, sh.ID)
		}
	}

	for _, g := range s.Groups {
		seen := map[string]bool{g.ID: true}

		for p := g.ParentID; p != ""; p = parent[p] {
			if _, ok := parent[p]; !ok {
				return fmt.Errorf("%w: parent %q of group %q does not exist", ErrInvalidReference, p, g.ID)
			}

			if seen[p] {
				return fmt.Errorf("%w: group %q cannot be inside itself", ErrConflict, g.ID)
			}

			seen[p] = true
		}
	}

	return nil
}

// SketchOp is one change of a sketch: put (create or replace) or delete a
// shape or group.
type SketchOp struct {
	Op    string // SketchOpPutShape, …
	Shape SketchShape
	Group SketchGroup
	ID    string // of the shape or group deleted
}

// Sketch operations.
const (
	SketchOpPutShape    = "put_shape"
	SketchOpDeleteShape = "delete_shape"
	SketchOpPutGroup    = "put_group"
	SketchOpDeleteGroup = "delete_group"
)

// ApplySketchOps returns s with ops applied in order. Shapes and groups put
// must be normalized. Deleting a group moves its shapes and groups into its
// parent. Deleting what does not exist fails with ErrNotFound. The result is
// checked with CheckSketch. s is not changed.
func ApplySketchOps(s Sketch, ops []SketchOp) (Sketch, error) {
	out := Sketch{Shapes: slices.Clone(s.Shapes), Groups: slices.Clone(s.Groups)}

	for _, op := range ops {
		if err := out.apply(op); err != nil {
			return Sketch{}, err
		}
	}

	if err := CheckSketch(out); err != nil {
		return Sketch{}, err
	}

	return out, nil
}

func (s *Sketch) apply(op SketchOp) error {
	switch op.Op {
	case SketchOpPutShape:
		s.Shapes = putByID(s.Shapes, op.Shape, func(x SketchShape) string { return x.ID },
			func(x *SketchShape, old SketchShape) { x.Meta = old.Meta })
	case SketchOpPutGroup:
		s.Groups = putByID(s.Groups, op.Group, func(x SketchGroup) string { return x.ID },
			func(x *SketchGroup, old SketchGroup) { x.Meta = old.Meta })
	case SketchOpDeleteShape:
		i := slices.IndexFunc(s.Shapes, func(x SketchShape) bool { return x.ID == op.ID })
		if i < 0 {
			return fmt.Errorf("%w: shape %q", ErrNotFound, op.ID)
		}

		s.Shapes = slices.Delete(s.Shapes, i, i+1)
	case SketchOpDeleteGroup:
		return s.deleteGroup(op.ID)
	default:
		return fmt.Errorf("%w: unknown op %q", ErrInvalid, op.Op)
	}

	return nil
}

// putByID replaces the item with v's ID by v, keeping what keep copies from
// the old one, or appends v.
func putByID[T any](items []T, v T, id func(T) string, keep func(*T, T)) []T {
	i := slices.IndexFunc(items, func(x T) bool { return id(x) == id(v) })
	if i < 0 {
		return append(items, v)
	}

	keep(&v, items[i])
	items[i] = v

	return items
}

// deleteGroup deletes the group id and moves its contents into its parent.
func (s *Sketch) deleteGroup(id string) error {
	i := slices.IndexFunc(s.Groups, func(x SketchGroup) bool { return x.ID == id })
	if i < 0 {
		return fmt.Errorf("%w: group %q", ErrNotFound, id)
	}

	parent := s.Groups[i].ParentID
	s.Groups = slices.Delete(s.Groups, i, i+1)

	for j := range s.Groups {
		if s.Groups[j].ParentID == id {
			s.Groups[j].ParentID = parent
		}
	}

	for j := range s.Shapes {
		if s.Shapes[j].GroupID == id {
			s.Shapes[j].GroupID = parent
		}
	}

	return nil
}

// Actions of a sketch change, as the history lists them.
const (
	SketchActionCreated        = "created"
	SketchActionMoved          = "moved"
	SketchActionReshaped       = "reshaped"
	SketchActionRecoloured     = "recoloured"
	SketchActionFilled         = "filled"
	SketchActionUnfilled       = "unfilled"
	SketchActionOpacityChanged = "opacity_changed"
	SketchActionRenamed        = "renamed"
	SketchActionSignChanged    = "sign_changed"
	SketchActionGrouped        = "grouped"
	SketchActionDeleted        = "deleted"
	SketchActionGroupCreated   = "group_created"
	SketchActionGroupRenamed   = "group_renamed"
	SketchActionGroupMoved     = "group_moved"
	SketchActionGroupDeleted   = "group_deleted"
	SketchActionCleared        = "cleared"
	SketchActionChangeset      = "changeset"
	SketchActionChangesetItem  = "changes"
)

// SketchChange is one change of a shape or group.
type SketchChange struct {
	Action string `json:"action"`
	// ID is the shape's or group's.
	ID   string `json:"id"`
	Name string `json:"name"`
}

// DiffSketch lists what changed from before to after: per shape and group
// one change for each aspect that changed, in a stable order.
func DiffSketch(before, after Sketch) []SketchChange {
	return append(diffShapes(before.Shapes, after.Shapes), diffGroups(before.Groups, after.Groups)...)
}

func diffShapes(before, after []SketchShape) []SketchChange {
	var out []SketchChange

	old := make(map[string]SketchShape, len(before))
	for _, s := range before {
		old[s.ID] = s
	}

	kept := make(map[string]bool, len(after))

	for _, s := range sortedShapes(after) {
		kept[s.ID] = true

		if o, existed := old[s.ID]; existed {
			out = append(out, shapeChanges(o, s)...)
		} else {
			out = append(out, SketchChange{SketchActionCreated, s.ID, s.Name})
		}
	}

	for _, s := range sortedShapes(before) {
		if !kept[s.ID] {
			out = append(out, SketchChange{SketchActionDeleted, s.ID, s.Name})
		}
	}

	return out
}

func diffGroups(before, after []SketchGroup) []SketchChange {
	var out []SketchChange

	old := make(map[string]SketchGroup, len(before))
	for _, g := range before {
		old[g.ID] = g
	}

	kept := make(map[string]bool, len(after))
	for _, g := range after {
		kept[g.ID] = true
	}

	for _, g := range sortedGroups(after) {
		o, existed := old[g.ID]
		if !existed {
			out = append(out, SketchChange{SketchActionGroupCreated, g.ID, g.Name})
			continue
		}

		if o.Name != g.Name {
			out = append(out, SketchChange{SketchActionGroupRenamed, g.ID, g.Name})
		}

		// A group lifted because its parent was deleted is not moved by the
		// user.
		if o.ParentID != g.ParentID && (o.ParentID == "" || kept[o.ParentID]) {
			out = append(out, SketchChange{SketchActionGroupMoved, g.ID, g.Name})
		}
	}

	for _, g := range sortedGroups(before) {
		if !kept[g.ID] {
			out = append(out, SketchChange{SketchActionGroupDeleted, g.ID, g.Name})
		}
	}

	return out
}

func shapeChanges(o, s SketchShape) []SketchChange {
	var out []SketchChange

	add := func(action string) { out = append(out, SketchChange{action, s.ID, s.Name}) }

	if !bytes.Equal(o.Geometry, s.Geometry) || o.Radius != s.Radius {
		if IsTranslation(o.Geometry, s.Geometry) && o.Radius == s.Radius {
			add(SketchActionMoved)
		} else {
			add(SketchActionReshaped)
		}
	}

	if o.Color != s.Color {
		add(SketchActionRecoloured)
	}

	if o.Fill != s.Fill {
		if s.Fill {
			add(SketchActionFilled)
		} else {
			add(SketchActionUnfilled)
		}
	}

	if o.FillOpacity != s.FillOpacity {
		add(SketchActionOpacityChanged)
	}

	if o.Name != s.Name {
		add(SketchActionRenamed)
	}

	if !mapsEqual(o.Sign, s.Sign) || o.Kind != s.Kind {
		add(SketchActionSignChanged)
	}

	if o.GroupID != s.GroupID {
		add(SketchActionGrouped)
	}

	return out
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}

	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}

	return true
}

func sortedShapes(in []SketchShape) []SketchShape {
	out := slices.Clone(in)
	slices.SortFunc(out, func(a, b SketchShape) int { return strings.Compare(a.ID, b.ID) })

	return out
}

func sortedGroups(in []SketchGroup) []SketchGroup {
	out := slices.Clone(in)
	slices.SortFunc(out, func(a, b SketchGroup) int { return strings.Compare(a.ID, b.ID) })

	return out
}

// translationEpsilon is the tolerance in degrees (about a centimetre) when
// telling a move from a reshape, as clients compute moved positions in
// floating point.
const translationEpsilon = 1e-7

// IsTranslation reports whether geometry b is geometry a shifted by one
// constant offset: the shape was moved, not reshaped.
func IsTranslation(a, b json.RawMessage) bool {
	pa, pb := flatPositions(a), flatPositions(b)
	if len(pa) == 0 || len(pa) != len(pb) {
		return false
	}

	dx, dy := pb[0][0]-pa[0][0], pb[0][1]-pa[0][1]
	for i := range pa {
		if math.Abs(pb[i][0]-pa[i][0]-dx) > translationEpsilon || math.Abs(pb[i][1]-pa[i][1]-dy) > translationEpsilon {
			return false
		}
	}

	return true
}

func flatPositions(raw json.RawMessage) [][]float64 {
	var g geoJSONGeometry
	if json.Unmarshal(raw, &g) != nil {
		return nil
	}

	switch g.Type {
	case "Point":
		var p []float64
		if json.Unmarshal(g.Coordinates, &p) != nil || len(p) < 2 {
			return nil
		}

		return [][]float64{p}
	case "LineString":
		var l [][]float64
		if json.Unmarshal(g.Coordinates, &l) != nil {
			return nil
		}

		return l
	case "Polygon":
		var rings [][][]float64
		if json.Unmarshal(g.Coordinates, &rings) != nil {
			return nil
		}

		var out [][]float64
		for _, r := range rings {
			out = append(out, r...)
		}

		return out
	default:
		return nil
	}
}

// SketchHistoryEntry is an entry of a sketch's drawing history.
type SketchHistoryEntry struct {
	ID      string
	ScopeID string
	// Action is a SketchAction*: that of the only change, SketchActionCleared,
	// SketchActionChangeset for a committed change group, or
	// SketchActionChangesetItem for a write that changed several things.
	Action      string
	Description string
	Changes     []SketchChange
	CreatedAt   time.Time
	CreatedBy   string
	UpdatedAt   time.Time
}

// SketchTimelinePoint is a point on a sketch's timeline: the state after
// the writes it covers.
type SketchTimelinePoint struct {
	ID          string
	ScopeID     string
	Description string
	Changes     []SketchChange
	// Sealed points (committed change groups) take no later writes.
	Sealed     bool
	ShapeCount int
	GroupCount int
	CreatedAt  time.Time
	CreatedBy  string
	UpdatedAt  time.Time
	// Snapshot is the state (SketchSnapshot), only when a point is read
	// on its own.
	Snapshot json.RawMessage
}

// Rules of the history and the timeline.
const (
	// SketchHistoryMergeWindow: a move, reshape, recolour or sign change of
	// a shape merges into the latest entry if that is the same change of
	// the same shape at most this long ago.
	SketchHistoryMergeWindow = 2 * time.Minute
	SketchHistoryKept        = 200
	// SketchTimelineMergeWindow: a write merges into the latest point if
	// that began at most this long ago and is not sealed.
	SketchTimelineMergeWindow = time.Minute
	SketchTimelineKept        = 100
	// sketchChangesKept caps the changes stored with an entry or point.
	sketchChangesKept = 100
)

var mergeableActions = []string{
	SketchActionMoved, SketchActionReshaped, SketchActionRecoloured, SketchActionSignChanged,
}

// HistoryEntryFor returns the history entry recording changes; description
// is a committed change group's (changeset true). ok is false when nothing
// changed and nothing is to be recorded.
func HistoryEntryFor(changes []SketchChange, changeset, cleared bool, description string) (SketchHistoryEntry, bool) {
	if len(changes) == 0 && !changeset {
		return SketchHistoryEntry{}, false
	}

	e := SketchHistoryEntry{Description: description, Changes: capChanges(changes)}

	switch {
	case changeset:
		e.Action = SketchActionChangeset
	case cleared:
		e.Action = SketchActionCleared
	case len(changes) == 1:
		e.Action = changes[0].Action
	default:
		e.Action = SketchActionChangesetItem
	}

	return e, true
}

func capChanges(c []SketchChange) []SketchChange {
	if len(c) > sketchChangesKept {
		return slices.Clone(c[:sketchChangesKept])
	}

	return slices.Clone(c)
}

// MergesIntoHistory reports whether entry e, recorded at now, merges into
// last, the latest entry of the history.
func MergesIntoHistory(last, e SketchHistoryEntry, now time.Time) bool {
	if len(e.Changes) != 1 || len(last.Changes) != 1 || e.Action != last.Action {
		return false
	}

	if !slices.Contains(mergeableActions, e.Action) || e.Changes[0].ID != last.Changes[0].ID {
		return false
	}

	return now.Sub(last.UpdatedAt) <= SketchHistoryMergeWindow
}

// MergesIntoTimeline reports whether a write at now merges into last, the
// latest point of the timeline. A committed change group never does.
func MergesIntoTimeline(last SketchTimelinePoint, changeset bool, now time.Time) bool {
	return !changeset && !last.Sealed && now.Sub(last.CreatedAt) <= SketchTimelineMergeWindow
}

// MergeChanges appends next to prev, keeping the latest change per shape or
// group and action, capped.
func MergeChanges(prev, next []SketchChange) []SketchChange {
	out := slices.Clone(prev)

	for _, c := range next {
		i := slices.IndexFunc(out, func(x SketchChange) bool { return x.ID == c.ID && x.Action == c.Action })
		if i >= 0 {
			out[i] = c
			continue
		}

		out = append(out, c)
	}

	return capChanges(out)
}

type snapshotShape struct {
	ID          string            `json:"id"`
	GroupID     *string           `json:"group_id"`
	Name        string            `json:"name"`
	Kind        string            `json:"kind"`
	Geometry    json.RawMessage   `json:"geometry"`
	Color       string            `json:"color"`
	Fill        bool              `json:"fill"`
	FillOpacity float64           `json:"fill_opacity"`
	Radius      *float64          `json:"radius"`
	Sign        map[string]string `json:"sign"`
}

type snapshotGroup struct {
	ID       string  `json:"id"`
	ParentID *string `json:"parent_id"`
	Name     string  `json:"name"`
}

func optional(s string) *string {
	if s == "" {
		return nil
	}

	return &s
}

// SketchSnapshot renders the content of s, without bookkeeping, sorted by
// ID, so equal states give equal snapshots. Its fields are named as in the
// API's shape and group resources.
func SketchSnapshot(s Sketch) (json.RawMessage, error) {
	snap := struct {
		Shapes []snapshotShape `json:"shapes"`
		Groups []snapshotGroup `json:"groups"`
	}{Shapes: []snapshotShape{}, Groups: []snapshotGroup{}}

	for _, sh := range sortedShapes(s.Shapes) {
		var radius *float64
		if sh.Kind == SketchKindCircle {
			radius = &sh.Radius
		}

		snap.Shapes = append(snap.Shapes, snapshotShape{
			ID: sh.ID, GroupID: optional(sh.GroupID), Name: sh.Name, Kind: sh.Kind,
			Geometry: sh.Geometry, Color: sh.Color, Fill: sh.Fill, FillOpacity: sh.FillOpacity, Radius: radius, Sign: sh.Sign,
		})
	}

	for _, g := range sortedGroups(s.Groups) {
		snap.Groups = append(snap.Groups, snapshotGroup{ID: g.ID, ParentID: optional(g.ParentID), Name: g.Name})
	}

	out, err := json.Marshal(snap)
	if err != nil {
		return nil, fmt.Errorf("encoding sketch snapshot: %w", err)
	}

	return out, nil
}
