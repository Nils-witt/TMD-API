package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"nilswitt.dev/tmd-api/internal/delivery/http/handler"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// actorMissions is a fakeMissions recording the actor of each call.
type actorMissions struct {
	*fakeMissions
	actor string
}

func (f *actorMissions) Get(ctx context.Context, id string) (domain.Mission, error) {
	f.actor, _ = domain.ActorFrom(ctx)
	return f.fakeMissions.Get(ctx, id)
}

// fakeUnitsList is a handler.Units with one unit.
type fakeUnitsList struct{}

func (fakeUnitsList) Units() []domain.Unit                           { return []domain.Unit{{ID: "u1", Name: "RTW 1"}} }
func (fakeUnitsList) Connected() bool                                { return true }
func (fakeUnitsList) StatusChanges(int) []domain.UnitStatusChange    { return nil }
func (fakeUnitsList) Acknowledge(context.Context, string, int) error { return nil }

func (fakeUnitsList) PositionsAt(context.Context, time.Time) ([]domain.UnitPositionAt, error) {
	return nil, nil
}

// connectMCP serves h as the caller jdoe and returns a connected client
// session.
func connectMCP(t *testing.T, h http.Handler) *mcp.ClientSession {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(domain.WithActor(r.Context(), "jdoe")))
	}))
	t.Cleanup(srv.Close)

	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil)

	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: srv.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = session.Close() })

	return session
}

func callTool(t *testing.T, s *mcp.ClientSession, name string, args any) *mcp.CallToolResult {
	t.Helper()

	res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("calling %s: %v", name, err)
	}

	return res
}

func toolText(res *mcp.CallToolResult) string {
	var b strings.Builder

	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}

	return b.String()
}

func TestMCPTools_ReadOnly(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		units handler.Units
		want  []string
	}{
		{"without units", nil, []string{"get_mission", "list_log_entries", "list_mission_units", "list_tasks", "search_missions"}},
		{"with units", fakeUnitsList{}, []string{"get_mission", "list_log_entries", "list_mission_units", "list_tasks", "list_units", "search_missions"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := connectMCP(t, handler.NewMCPHandler(handler.MCPDeps{Units: tc.units}))

			res, err := s.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}

			var names []string
			for _, tool := range res.Tools {
				names = append(names, tool.Name)
				if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
					t.Errorf("%s is not marked read-only", tool.Name)
				}
			}

			slices.Sort(names)

			if !slices.Equal(names, tc.want) {
				t.Errorf("tools = %v, want %v", names, tc.want)
			}
		})
	}
}

func TestMCPGetMission_ActsAsCaller(t *testing.T) {
	t.Parallel()

	f := &actorMissions{fakeMissions: &fakeMissions{mission: domain.Mission{ID: "m1", OccurredEvent: eventFire, Status: domain.MissionStatus("open")}}}
	s := connectMCP(t, handler.NewMCPHandler(handler.MCPDeps{Missions: f}))

	res := callTool(t, s, "get_mission", map[string]any{"id": "m1"})
	if res.IsError {
		t.Fatalf("tool error: %s", toolText(res))
	}

	if f.gotID != "m1" || f.actor != "jdoe" {
		t.Errorf("got id %q as %q, want m1 as jdoe", f.gotID, f.actor)
	}

	var m handler.MissionResponse

	raw, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}

	if m.ID != "m1" || m.OccurredEvent != eventFire || !timestampRE.MatchString(m.CreatedAt) {
		t.Errorf("mission = %+v", m)
	}
}

func TestMCPSearchMissions_MapsArguments(t *testing.T) {
	t.Parallel()

	f := &fakeMissions{mission: domain.Mission{ID: "m1"}}
	s := connectMCP(t, handler.NewMCPHandler(handler.MCPDeps{Missions: f}))

	res := callTool(t, s, "search_missions", map[string]any{
		"query": "  fire ", "city": "Bonn", "unit": "RTW", "created_from": "2026-01-01T00:00:00Z", "page": 2, "page_size": 5,
	})
	if res.IsError {
		t.Fatalf("tool error: %s", toolText(res))
	}

	q := f.gotSearch
	if q.Text != "fire" || q.City != "Bonn" || q.Unit != "RTW" || q.Page != 2 || q.PageSize != 5 || q.CreatedFrom.Year() != 2026 {
		t.Errorf("search = %+v", q)
	}

	res = callTool(t, s, "search_missions", map[string]any{"created_to": "yesterday"})
	if !res.IsError || !strings.Contains(toolText(res), "created_to must be an RFC 3339 time") {
		t.Errorf("bad time: error %v %q", res.IsError, toolText(res))
	}
}

func TestMCPErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"not found", domain.ErrNotFound, "not found"},
		{"invalid", usecase.ErrInvalidFilter, usecase.ErrInvalidFilter.Error()},
		{"forbidden", domain.ErrForbidden, domain.ErrForbidden.Error()},
		{"internal stays in the log", errors.New("pq: connection refused to 10.0.0.5"), "internal error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := &fakeMissions{err: tc.err}
			s := connectMCP(t, handler.NewMCPHandler(handler.MCPDeps{Missions: f}))

			res := callTool(t, s, "get_mission", map[string]any{"id": "m1"})
			if !res.IsError {
				t.Fatal("want a tool error")
			}

			if got := toolText(res); !strings.Contains(got, tc.want) || strings.Contains(got, "10.0.0.5") {
				t.Errorf("message = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMCPListUnits(t *testing.T) {
	t.Parallel()
	s := connectMCP(t, handler.NewMCPHandler(handler.MCPDeps{Units: fakeUnitsList{}}))

	res := callTool(t, s, "list_units", map[string]any{})
	if res.IsError {
		t.Fatalf("tool error: %s", toolText(res))
	}

	var out handler.UnitsResponse

	raw, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}

	if !out.Enabled || !out.Connected || len(out.Units) != 1 || out.Units[0].Name != "RTW 1" {
		t.Errorf("units = %+v", out)
	}
}
