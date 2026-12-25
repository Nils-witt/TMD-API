package http_test

import (
	"net/http"
	"strings"
	"testing"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/testutil"
)

// auditOf returns the audit log entries of the entity, newest first.
func (e entityEnv) auditOf(table, id string) []domain.AuditEntry {
	e.t.Helper()

	entries, err := e.audit.List(e.t.Context(), domain.AuditFilter{EntityType: domain.EntityType(table), EntityID: id, Limit: 100})
	if err != nil {
		e.t.Fatal(err)
	}

	return entries
}

// TestEntityConvention checks the entity convention (CLAUDE.md) end to end
// for several entity kinds: created_by / updated_by and timestamps are set,
// every change lands in the audit log with the actor and the changed
// fields, and a deleted entity answers 404.
//
//nolint:paralleltest // subtests share one mission and run in order.
func TestEntityConvention(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	mission := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire"}`, 201)["id"])

	for _, tc := range []struct {
		name, path, table, create, patch, field string
		asAdmin, deletable                      bool
	}{
		{"scope", "/api/v1/scopes", "scopes", `{"name":"North"}`, `{"name":"South"}`, fieldName, true, true},
		{"logbook type", "/api/v1/logbook-types", "logbook_types", `{"name":"Radio"}`, `{"name":"Phone"}`, fieldName, true, true},
		{"file type", "/api/v1/file-types", "file_types", `{"name":"Photo"}`, `{"name":"Video"}`, fieldName, true, true},
		{"medical category", "/api/v1/medical-categories", "medical_categories", `{"name":"Trauma"}`, `{"name":"Burns"}`, fieldName, true, true},
		{"text block", "/api/v1/text-blocks", "text_blocks", `{"name":"Arrived","text":"Arrived on scene"}`, `{"name":"On scene"}`, fieldName, true, true},
		{"mission type group", "/api/v1/mission-type-groups", "mission_type_groups", `{"name":"Fire"}`, `{"name":"Water"}`, fieldName, true, true},
		{"map style", "/api/v1/map-styles", "map_styles", `{"name":"OSM","url":"https://tiles.example.com/style.json"}`, `{"name":"Topo"}`, fieldName, true, true},
		{"WMTS layer", pathWMTSLayers, "wmts_layers", wmtsLayerBody, `{"name":"Topo"}`, fieldName, true, true},
		{"mission", "/api/v1/missions", entityMissions, `{"occurred_event":"Flood"}`, `{"occurred_event":"Flood, cellar"}`, "occurred_event", false, true},
		{"task", "/api/v1/tasks", "tasks", `{"mission":"` + mission + `","name":"Pump"}`, `{"name":"Pump out"}`, fieldName, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			created := e.json(tc.asAdmin, http.MethodPost, tc.path, tc.create, 201)
			id, _ := created["id"].(string)

			wantUser := userSvcBackup
			if tc.asAdmin {
				wantUser = userJDoe
			}

			for _, k := range []string{"created_at", "updated_at"} {
				if s, _ := created[k].(string); !timestampRE.MatchString(s) {
					t.Errorf("%s = %v", k, created[k])
				}
			}

			if created["created_by"] != wantUser || created["updated_by"] != wantUser {
				t.Errorf("created %v", created)
			}

			path := tc.path + "/" + id
			e.json(tc.asAdmin, http.MethodPatch, path, tc.patch, 200)

			entries := e.auditOf(tc.table, id)
			actions := map[string]domain.AuditEntry{}

			for _, entry := range entries {
				if entry.Actor != wantUser {
					t.Errorf("audit actor %q, want %s", entry.Actor, wantUser)
				}

				actions[entry.Action] = entry
			}

			if _, ok := actions[domain.AuditCreate]; !ok {
				t.Fatalf("audit log %+v lacks create", entries)
			}

			update, ok := actions[domain.AuditUpdate]
			if !ok {
				t.Fatalf("audit log %+v lacks update", entries)
			}

			if change, ok := update.Changes[tc.field]; !ok || change.Old == change.New {
				t.Errorf("update entry does not record %s: %+v", tc.field, update)
			}

			for k := range update.Changes {
				if strings.HasPrefix(k, "updated_") || strings.HasPrefix(k, "created_") {
					t.Errorf("metadata column %s recorded as a change", k)
				}
			}

			if !tc.deletable {
				return
			}

			rec := e.do(tc.asAdmin, http.MethodDelete, path, "", nil)
			expect(t, rec, http.StatusNoContent)
			e.json(tc.asAdmin, http.MethodGet, path, "", 404)
			e.json(tc.asAdmin, http.MethodPatch, path, tc.patch, 404)
			e.json(tc.asAdmin, http.MethodDelete, path, "", 404)

			if newest := e.auditOf(tc.table, id)[0]; newest.Action != domain.AuditDelete {
				t.Errorf("newest audit entry %+v, want delete", newest)
			}
		})
	}
}

func TestEntityLists(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	group := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/mission-type-groups", `{"name":"Fire"}`, 201)["id"])
	for _, name := range []string{"A", "B", "C"} {
		e.json(true, http.MethodPost, "/api/v1/mission-types", `{"name":"`+name+`","group_id":"`+group+`"}`, 201)
	}
	// Newest first, paged with before / limit.
	page := e.json(false, http.MethodGet, "/api/v1/mission-types?limit=2", "", 200)
	items, _ := page["mission_types"].([]any)

	next, _ := page["next_before"].(string)
	if len(items) != 2 || testutil.As[map[string]any](t, items[0])[fieldName] != "C" || next == "" {
		t.Fatalf("first page %v", page)
	}

	page = e.json(false, http.MethodGet, "/api/v1/mission-types?limit=2&before="+next, "", 200)
	if items, _ := page["mission_types"].([]any); len(items) != 1 || page["next_before"] != nil {
		t.Fatalf("last page %v", page)
	}

	e.json(false, http.MethodGet, "/api/v1/mission-types?before=not-a-uuid", "", 400)
	e.json(false, http.MethodGet, "/api/v1/mission-types?limit=-1", "", 400)

	// A mission type is deleted like any catalog entry.
	id := testutil.As[string](t, testutil.As[map[string]any](t, items[0])["id"])
	e.json(true, http.MethodDelete, "/api/v1/mission-types/"+id, "", 204)
	e.json(false, http.MethodGet, "/api/v1/mission-types/"+id, "", 404)
}
