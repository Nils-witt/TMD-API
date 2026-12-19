package domain_test

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
)

const (
	shapeA = "0190a000-0000-7000-8000-00000000000a"
	shapeB = "0190a000-0000-7000-8000-00000000000b"
	groupX = "0190a000-0000-7000-8000-0000000000f1"
	groupY = "0190a000-0000-7000-8000-0000000000f2"
	black  = "#000000"
)

func point(x, y float64) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"type": "Point", "coordinates": []float64{x, y}})
	return b
}

func TestSketchShapeNormalize(t *testing.T) {
	t.Parallel()

	square := json.RawMessage(`{"type":"Polygon","coordinates":[[[7,50],[7.1,50],[7.1,50.1],[7,50]]],"bbox":[1]}`)

	tests := []struct {
		name  string
		shape domain.SketchShape
		check func(t *testing.T, s domain.SketchShape)
		err   bool
	}{
		{
			name:  "an area keeps its fill and loses foreign members",
			shape: domain.SketchShape{Name: " Area ", Kind: domain.SketchKindPolygon, Geometry: square, Color: "#FF0000", Fill: true},
			check: func(t *testing.T, s domain.SketchShape) {
				t.Helper()

				if s.Name != "Area" || s.Color != "#ff0000" || !s.Fill ||
					string(s.Geometry) != `{"type":"Polygon","coordinates":[[[7,50],[7.1,50],[7.1,50.1],[7,50]]]}` {
					t.Errorf("normalized %+v %s", s, s.Geometry)
				}
			},
		},
		{
			name:  "a line drops fill, radius and sign",
			shape: domain.SketchShape{Name: "L", Kind: domain.SketchKindLine, Color: black, Fill: true, Radius: 4, Sign: map[string]string{"text": "x"}, Geometry: json.RawMessage(`{"type":"LineString","coordinates":[[7,50],[8,51]]}`)},
			check: func(t *testing.T, s domain.SketchShape) {
				t.Helper()

				if s.Fill || s.Radius != 0 || s.Sign != nil {
					t.Errorf("normalized %+v", s)
				}
			},
		},
		{
			name:  "a sign drops unknown and empty parts and truncates long ones",
			shape: domain.SketchShape{Name: "S", Kind: domain.SketchKindSign, Color: black, Geometry: point(7, 50), Sign: map[string]string{"text": "ABCDEFGHIJKLMNOP", "grundzeichen": "taktische-formation", "evil": "x", "name": " "}},
			check: func(t *testing.T, s domain.SketchShape) {
				t.Helper()

				if len(s.Sign) != 2 || s.Sign["text"] != "ABCDEFGHIJKL" || s.Sign["grundzeichen"] != "taktische-formation" {
					t.Errorf("sign %v", s.Sign)
				}
			},
		},
		{name: "a blank name", shape: domain.SketchShape{Name: " ", Kind: domain.SketchKindPoint, Color: black, Geometry: point(7, 50)}, err: true},
		{name: "an unknown kind", shape: domain.SketchShape{Name: "x", Kind: "blob", Color: black, Geometry: point(7, 50)}, err: true},
		{name: "a bad colour", shape: domain.SketchShape{Name: "x", Kind: domain.SketchKindPoint, Color: "red", Geometry: point(7, 50)}, err: true},
		{name: "a geometry of the wrong type", shape: domain.SketchShape{Name: "x", Kind: domain.SketchKindLine, Color: black, Geometry: point(7, 50)}, err: true},
		{name: "a position outside WGS 84", shape: domain.SketchShape{Name: "x", Kind: domain.SketchKindPoint, Color: black, Geometry: point(200, 50)}, err: true},
		{name: "an open ring", shape: domain.SketchShape{Name: "x", Kind: domain.SketchKindPolygon, Color: black, Geometry: json.RawMessage(`{"type":"Polygon","coordinates":[[[7,50],[7.1,50],[7.1,50.1],[7,50.1]]]}`)}, err: true},
		{name: "malformed coordinates", shape: domain.SketchShape{Name: "x", Kind: domain.SketchKindPoint, Color: black, Geometry: json.RawMessage(`{"type":"Point","coordinates":"x"}`)}, err: true},
		{
			name:  "a line resets its fill opacity",
			shape: domain.SketchShape{Name: "L", Kind: domain.SketchKindLine, Color: black, FillOpacity: 0.8, Geometry: json.RawMessage(`{"type":"LineString","coordinates":[[7,50],[8,51]]}`)},
			check: func(t *testing.T, s domain.SketchShape) {
				t.Helper()

				if s.FillOpacity != domain.DefaultSketchFillOpacity {
					t.Errorf("fill opacity %v", s.FillOpacity)
				}
			},
		},
		{
			name:  "an area keeps its fill opacity",
			shape: domain.SketchShape{Name: "A", Kind: domain.SketchKindPolygon, Color: black, Fill: true, FillOpacity: 0.6, Geometry: square},
			check: func(t *testing.T, s domain.SketchShape) {
				t.Helper()

				if s.FillOpacity != 0.6 {
					t.Errorf("fill opacity %v", s.FillOpacity)
				}
			},
		},
		{name: "a fill opacity above 1", shape: domain.SketchShape{Name: "x", Kind: domain.SketchKindPolygon, Color: black, FillOpacity: 1.5, Geometry: square}, err: true},
		{name: "a negative fill opacity", shape: domain.SketchShape{Name: "x", Kind: domain.SketchKindPolygon, Color: black, FillOpacity: -0.1, Geometry: square}, err: true},
		{name: "a fill opacity of NaN", shape: domain.SketchShape{Name: "x", Kind: domain.SketchKindPolygon, Color: black, FillOpacity: math.NaN(), Geometry: square}, err: true},
		{name: "a negative radius", shape: domain.SketchShape{Name: "x", Kind: domain.SketchKindCircle, Color: black, Radius: -1, Geometry: square}, err: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := tt.shape

			err := s.Normalize()
			if tt.err {
				if !errors.Is(err, domain.ErrInvalid) {
					t.Fatalf("got %v, want ErrInvalid", err)
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			tt.check(t, s)
		})
	}
}

func TestApplySketchOps(t *testing.T) {
	t.Parallel()

	base := domain.Sketch{
		Groups: []domain.SketchGroup{{ID: groupX, Name: "X"}, {ID: groupY, ParentID: groupX, Name: "Y"}},
		Shapes: []domain.SketchShape{{ID: shapeA, GroupID: groupY, Name: "A"}},
	}

	t.Run("deleting a group lifts its contents into its parent", func(t *testing.T) {
		t.Parallel()

		got, err := domain.ApplySketchOps(base, []domain.SketchOp{{Op: domain.SketchOpDeleteGroup, ID: groupY}})
		if err != nil {
			t.Fatal(err)
		}

		if len(got.Groups) != 1 || got.Shapes[0].GroupID != groupX || base.Shapes[0].GroupID != groupY {
			t.Errorf("got %+v, base %+v", got, base)
		}

		changes := domain.DiffSketch(base, got)
		if want := []string{domain.SketchActionGrouped, domain.SketchActionGroupDeleted}; !slices.Equal(actions(changes), want) {
			t.Errorf("changes %v, want %v", actions(changes), want)
		}
	})

	t.Run("a group cannot be inside itself", func(t *testing.T) {
		t.Parallel()

		_, err := domain.ApplySketchOps(base, []domain.SketchOp{{Op: domain.SketchOpPutGroup, Group: domain.SketchGroup{ID: groupX, ParentID: groupY, Name: "X"}}})
		if !errors.Is(err, domain.ErrConflict) {
			t.Errorf("got %v", err)
		}
	})

	t.Run("a shape needs an existing group", func(t *testing.T) {
		t.Parallel()

		_, err := domain.ApplySketchOps(base, []domain.SketchOp{{Op: domain.SketchOpPutShape, Shape: domain.SketchShape{ID: shapeB, GroupID: shapeA, Name: "B"}}})
		if !errors.Is(err, domain.ErrInvalidReference) {
			t.Errorf("got %v", err)
		}
	})

	t.Run("deleting what is not there", func(t *testing.T) {
		t.Parallel()

		_, err := domain.ApplySketchOps(base, []domain.SketchOp{{Op: domain.SketchOpDeleteShape, ID: shapeB}})
		if !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("got %v", err)
		}
	})
}

func actions(cs []domain.SketchChange) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Action)
	}

	return out
}

func TestDiffSketch(t *testing.T) {
	t.Parallel()

	a := domain.SketchShape{ID: shapeA, Name: "A", Kind: domain.SketchKindPoint, Color: black, Geometry: point(7, 50)}

	tests := []struct {
		name   string
		change func(s *domain.SketchShape)
		want   []string
	}{
		{"moved", func(s *domain.SketchShape) { s.Geometry = point(7.5, 50.5) }, []string{domain.SketchActionMoved}},
		{"recoloured and renamed", func(s *domain.SketchShape) { s.Color, s.Name = "#ffffff", "B" }, []string{domain.SketchActionRecoloured, domain.SketchActionRenamed}},
		{"fill opacity changed", func(s *domain.SketchShape) { s.FillOpacity = 0.5 }, []string{domain.SketchActionOpacityChanged}},
		{"unchanged", func(*domain.SketchShape) {}, []string{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			b := a
			tt.change(&b)

			got := actions(domain.DiffSketch(domain.Sketch{Shapes: []domain.SketchShape{a}}, domain.Sketch{Shapes: []domain.SketchShape{b}}))
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIsTranslation(t *testing.T) {
	t.Parallel()

	line := func(c string) json.RawMessage {
		return json.RawMessage(`{"type":"LineString","coordinates":` + c + `}`)
	}

	if !domain.IsTranslation(line(`[[7,50],[8,51]]`), line(`[[7.5,50.25],[8.5,51.25]]`)) {
		t.Error("a shifted line is a translation")
	}

	if domain.IsTranslation(line(`[[7,50],[8,51]]`), line(`[[7,50],[8,52]]`)) {
		t.Error("a moved vertex is a reshape")
	}
}

func TestSketchHistoryRules(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	move := []domain.SketchChange{{Action: domain.SketchActionMoved, ID: shapeA, Name: "A"}}

	e, ok := domain.HistoryEntryFor(move, false, false, "")
	if !ok || e.Action != domain.SketchActionMoved {
		t.Fatalf("entry %+v", e)
	}

	if _, ok := domain.HistoryEntryFor(nil, false, false, ""); ok {
		t.Error("an empty write records nothing")
	}

	if e, _ := domain.HistoryEntryFor(nil, true, false, "Phase 2"); e.Action != domain.SketchActionChangeset || e.Description != "Phase 2" {
		t.Errorf("an empty change group is still recorded: %+v", e)
	}

	last := e
	last.UpdatedAt = now.Add(-time.Minute)

	if !domain.MergesIntoHistory(last, e, now) {
		t.Error("a second move of the same shape merges")
	}

	if domain.MergesIntoHistory(last, e, now.Add(2*time.Minute)) {
		t.Error("an old entry takes no merge")
	}

	other, _ := domain.HistoryEntryFor([]domain.SketchChange{{Action: domain.SketchActionMoved, ID: shapeB}}, false, false, "")
	if domain.MergesIntoHistory(last, other, now) {
		t.Error("a move of another shape does not merge")
	}

	point := domain.SketchTimelinePoint{CreatedAt: now.Add(-30 * time.Second)}
	if !domain.MergesIntoTimeline(point, false, now) || domain.MergesIntoTimeline(point, true, now) {
		t.Error("writes merge into a recent point, change groups never")
	}

	point.Sealed = true
	if domain.MergesIntoTimeline(point, false, now) {
		t.Error("a sealed point takes no merge")
	}

	merged := domain.MergeChanges(move, append(move, domain.SketchChange{Action: domain.SketchActionCreated, ID: shapeB}))
	if len(merged) != 2 {
		t.Errorf("merged %v", merged)
	}
}

func TestSketchSnapshotIsStable(t *testing.T) {
	t.Parallel()

	a := domain.SketchShape{ID: shapeA, Name: "A", Kind: domain.SketchKindCircle, Color: black, Radius: 5, Geometry: point(7, 50)}
	b := domain.SketchShape{ID: shapeB, Name: "B", Kind: domain.SketchKindPoint, Color: black, Geometry: point(7, 50)}

	one, err := domain.SketchSnapshot(domain.Sketch{Shapes: []domain.SketchShape{a, b}})
	if err != nil {
		t.Fatal(err)
	}

	two, _ := domain.SketchSnapshot(domain.Sketch{Shapes: []domain.SketchShape{b, a}})
	if string(one) != string(two) {
		t.Errorf("order changed the snapshot:\n%s\n%s", one, two)
	}

	empty, _ := domain.SketchSnapshot(domain.Sketch{})
	if string(empty) != `{"shapes":[],"groups":[]}` {
		t.Errorf("empty snapshot %s", empty)
	}
}
