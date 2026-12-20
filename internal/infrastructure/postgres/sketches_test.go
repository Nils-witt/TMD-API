package postgres_test

import (
	"encoding/json"
	"strings"
	"testing"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/usecase"
)

const (
	sketchShapeA = "0190a000-0000-7000-8000-00000000000a"
	sketchShapeB = "0190a000-0000-7000-8000-00000000000b"
	sketchGroupX = "0190a000-0000-7000-8000-0000000000f1"
)

func sketchPoint(x, y float64) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"type": "Point", "coordinates": []float64{x, y}})
	return b
}

// TestSketches walks through a scope's sketch: each subtest builds on the
// state the ones before left.
//
//nolint:paralleltest // subtests build on each other's state and run in order.
func TestSketches(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	svc := usecase.NewSketchService(postgres.NewSketchRepository(s.pool))

	admin := withPerms(t.Context(), userAdmin, domain.PermissionSketchesEdit, domain.PermissionSketchesView)
	north := must[domain.CatalogEntry](t)(s.scopes.Create(admin, "North"))
	global := inSession(admin, domain.AllPermissionsFunctionID, "", "")
	inNorth := inSession(admin, domain.AllPermissionsFunctionID, north.ID, "")
	viewer := inSession(withPerms(t.Context(), userAdmin, domain.PermissionSketchesView), "f", "", "")

	sign := domain.SketchShape{
		ID: sketchShapeA, Name: "Command post", Kind: domain.SketchKindSign, Color: "#F00000",
		Geometry: sketchPoint(7, 50), Sign: map[string]string{"grundzeichen": "stelle"},
	}

	t.Run("permissions and sessions are checked", func(t *testing.T) {
		_, _, err := svc.PutShape(viewer, sign)
		wantErr(t, err, domain.ErrForbidden)

		_, _, err = svc.ListShapes(admin, domain.Page{})
		wantErr(t, err, domain.ErrSessionRequired)
	})

	t.Run("a shape is created with the client's id and replaced", func(t *testing.T) {
		got, created, err := svc.PutShape(global, sign)
		if err != nil || !created || got.ID != sketchShapeA || got.Color != "#f00000" || got.Meta.CreatedBy != userAdmin {
			t.Fatalf("created %+v %v %v", got, created, err)
		}

		sign.Geometry = sketchPoint(7.1, 50.1)

		got, created, err = svc.PutShape(global, sign)
		if err != nil || created || !strings.Contains(string(got.Geometry), "[7.1,50.1]") {
			t.Fatalf("replaced %+v %v %v", got, created, err)
		}
	})

	t.Run("each scope has its own sketch and the ids stay apart", func(t *testing.T) {
		list, _ := mustList[domain.SketchShape](t)(svc.ListShapes(inNorth, domain.Page{}))
		if len(list) != 0 {
			t.Fatalf("north sees %+v", list)
		}

		_, _, err := svc.PutShape(inNorth, sign)
		wantErr(t, err, domain.ErrConflict)

		list, _ = mustList[domain.SketchShape](t)(svc.ListShapes(viewer, domain.Page{}))
		if len(list) != 1 || list[0].Sign["grundzeichen"] != "stelle" {
			t.Fatalf("global sees %+v", list)
		}
	})

	t.Run("a scope reads its sub scopes' sketches apart from its own", func(t *testing.T) {
		stage := must[domain.CatalogEntry](t)(s.scopes.CreateEntry(admin, domain.CatalogEntry{Name: "Stage", ParentID: north.ID}))
		inStage := inSession(admin, domain.AllPermissionsFunctionID, stage.ID, "")
		northWithSub := domain.WithSession(admin, domain.Session{
			ID: "s", FunctionID: domain.AllPermissionsFunctionID, ScopeID: north.ID, SubScopeIDs: []string{stage.ID},
		})

		const stageShape = "0190a000-0000-7000-8000-0000000000c1"

		if _, _, err := svc.PutShape(inStage, domain.SketchShape{
			ID: stageShape, Name: "Gate", Kind: domain.SketchKindPoint, Color: "#000000", Geometry: sketchPoint(7, 50),
		}); err != nil {
			t.Fatal(err)
		}

		sub, _ := mustList[domain.SketchShape](t)(svc.ListSubScopeShapes(northWithSub, domain.Page{}))
		if len(sub) != 1 || sub[0].ID != stageShape || sub[0].ScopeID != stage.ID {
			t.Fatalf("north's sub scopes hold %+v", sub)
		}

		own, _ := mustList[domain.SketchShape](t)(svc.ListShapes(northWithSub, domain.Page{}))
		if len(own) != 0 {
			t.Fatalf("north's own sketch holds %+v", own)
		}

		sub, _ = mustList[domain.SketchShape](t)(svc.ListSubScopeShapes(inStage, domain.Page{}))
		groups, _ := mustList[domain.SketchGroup](t)(svc.ListSubScopeGroups(global, domain.Page{}))

		if len(sub) != 0 || len(groups) != 0 {
			t.Fatalf("without sub scopes: shapes %+v, groups %+v", sub, groups)
		}

		_, _, err := svc.ListSubScopeShapes(admin, domain.Page{})
		wantErr(t, err, domain.ErrSessionRequired)

		if err := svc.Clear(inStage); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a second move merges into the history entry", func(t *testing.T) {
		sign.Geometry = sketchPoint(7.2, 50.2)
		must[domain.SketchShape](t)(first(svc.PutShape(global, sign)))

		hist, _ := mustList[domain.SketchHistoryEntry](t)(svc.History(global, domain.Page{}))
		if len(hist) != 2 || hist[0].Action != domain.SketchActionMoved || hist[1].Action != domain.SketchActionCreated {
			t.Fatalf("history %+v", hist)
		}

		// The writes were within a minute: one timeline point.
		tl, _ := mustList[domain.SketchTimelinePoint](t)(svc.Timeline(global, domain.Page{}))
		if len(tl) != 1 || tl[0].ShapeCount != 1 || tl[0].Snapshot != nil {
			t.Fatalf("timeline %+v", tl)
		}
	})

	t.Run("a change group is one entry and a sealed point", func(t *testing.T) {
		after, err := svc.Commit(global, "Phase 2", []domain.SketchOp{
			{Op: domain.SketchOpPutGroup, Group: domain.SketchGroup{ID: sketchGroupX, Name: "Sector"}},
			{Op: domain.SketchOpPutShape, Shape: domain.SketchShape{
				ID: sketchShapeB, GroupID: sketchGroupX, Name: "Road", Kind: domain.SketchKindLine, Color: "#0000ff",
				Geometry: json.RawMessage(`{"type":"LineString","coordinates":[[7,50],[7.1,50.1]]}`),
			}},
		})
		if err != nil || len(after.Shapes) != 2 || len(after.Groups) != 1 {
			t.Fatalf("committed %+v %v", after, err)
		}

		hist, _ := mustList[domain.SketchHistoryEntry](t)(svc.History(global, domain.Page{}))
		if hist[0].Action != domain.SketchActionChangeset || hist[0].Description != "Phase 2" || len(hist[0].Changes) != 2 {
			t.Fatalf("history %+v", hist[0])
		}

		tl, _ := mustList[domain.SketchTimelinePoint](t)(svc.Timeline(global, domain.Page{}))
		if len(tl) != 2 || !tl[0].Sealed || tl[0].GroupCount != 1 {
			t.Fatalf("timeline %+v", tl)
		}

		p := must[domain.SketchTimelinePoint](t)(svc.TimelinePoint(viewer, tl[0].ID))

		var snap struct {
			Shapes []map[string]any `json:"shapes"`
		}
		if err := json.Unmarshal(p.Snapshot, &snap); err != nil || len(snap.Shapes) != 2 {
			t.Fatalf("snapshot %s %v", p.Snapshot, err)
		}

		_, err = svc.TimelinePoint(inNorth, tl[0].ID)
		wantErr(t, err, domain.ErrNotFound)
	})

	t.Run("deleting the group lifts the road; a failed change group changes nothing", func(t *testing.T) {
		if err := svc.DeleteGroup(global, sketchGroupX); err != nil {
			t.Fatal(err)
		}

		list, _ := mustList[domain.SketchShape](t)(svc.ListShapes(global, domain.Page{}))
		for _, sh := range list {
			if sh.GroupID != "" {
				t.Errorf("shape %s still in %s", sh.ID, sh.GroupID)
			}
		}

		_, err := svc.Commit(global, "", []domain.SketchOp{
			{Op: domain.SketchOpDeleteShape, ID: sketchShapeA},
			{Op: domain.SketchOpDeleteShape, ID: sketchGroupX},
		})
		wantErr(t, err, domain.ErrNotFound)

		list, _ = mustList[domain.SketchShape](t)(svc.ListShapes(global, domain.Page{}))
		if len(list) != 2 {
			t.Errorf("after the failed group %+v", list)
		}
	})

	t.Run("a deleted shape comes back under its id; clearing empties the sketch", func(t *testing.T) {
		if err := svc.DeleteShape(global, sketchShapeA); err != nil {
			t.Fatal(err)
		}

		_, created, err := svc.PutShape(global, sign)
		if err != nil || !created {
			t.Fatalf("restored %v %v", created, err)
		}

		if err := svc.Clear(global); err != nil {
			t.Fatal(err)
		}

		list, _ := mustList[domain.SketchShape](t)(svc.ListShapes(global, domain.Page{}))
		hist, _ := mustList[domain.SketchHistoryEntry](t)(svc.History(global, domain.Page{}))

		if len(list) != 0 || hist[0].Action != domain.SketchActionCleared {
			t.Fatalf("after clearing %+v, history %+v", list, hist[0])
		}

		if err := svc.ClearHistory(global); err != nil {
			t.Fatal(err)
		}

		hist, _ = mustList[domain.SketchHistoryEntry](t)(svc.History(global, domain.Page{}))
		if len(hist) != 0 {
			t.Errorf("history %+v", hist)
		}
	})
}

// first drops the created flag of a put.
func first[T any](v T, _ bool, err error) (T, error) { return v, err }
