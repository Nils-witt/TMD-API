package http_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	httpdelivery "nilswitt.dev/tmd-api/internal/delivery/http"
	"nilswitt.dev/tmd-api/internal/testutil"
)

// bearerTransport adds a bearer token to every request.
type bearerTransport struct{ token, session string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)

	if b.session != "" {
		r.Header.Set(sessionHeader, b.session)
	}

	return http.DefaultTransport.RoundTrip(r)
}

// mcpSession connects an MCP client to router's /api/v1/mcp as token, in
// the API session (user function and scope) session if given.
func mcpSession(t *testing.T, router http.Handler, token string, apiSession ...string) *mcp.ClientSession {
	t.Helper()

	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil)

	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint:   srv.URL + "/api/v1/mcp",
		HTTPClient: &http.Client{Transport: bearerTransport{token: token, session: strings.Join(apiSession, "")}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = session.Close() })

	return session
}

func TestMCPDisabledByDefault(t *testing.T) {
	t.Parallel()
	env := newEnv(t)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mcp", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

func TestMCPAuthentication(t *testing.T) {
	t.Parallel()
	env := newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) { d.MCPEnabled = true })

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/problem+json") {
		t.Errorf("without a token: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}

	// No sessions: GET (the SSE stream) is not routed.
	rec = env.get("/api/v1/mcp", env.provider.Token(t, env.provider.Claims()))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d, want 405", rec.Code)
	}

	s := mcpSession(t, env.router, env.provider.Token(t, env.provider.Claims()))

	tools, err := s.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(tools.Tools) == 0 {
		t.Error("no tools listed")
	}
}

func TestMCPTools_EndToEnd(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	id := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Kitchen fire"}`, 201)["id"])
	e.json(false, http.MethodPost, "/api/v1/tasks", `{"mission":"`+id+`","name":"Call back"}`, 201)
	s := mcpSession(t, e.router, e.admin, e.sessions[true])

	call := func(name string, args map[string]any) (map[string]any, bool) {
		t.Helper()

		res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		if res.IsError {
			return nil, true
		}

		var out map[string]any

		raw, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}

		return out, false
	}

	found, isErr := call("search_missions", map[string]any{"query": "kitchen"})
	if isErr || found["total"] != float64(1) {
		t.Fatalf("search: %v", found)
	}

	m, isErr := call("get_mission", map[string]any{"id": id})
	if isErr || m["occurred_event"] != "Kitchen fire" || m["created_by"] != userSvcBackup {
		t.Errorf("get: %v", m)
	}

	tasks, isErr := call("list_tasks", map[string]any{"mission": id})
	if list, _ := tasks["tasks"].([]any); isErr || len(list) != 1 {
		t.Errorf("tasks: %v", tasks)
	}

	if _, isErr := call("get_mission", map[string]any{"id": "019a0000-0000-7000-8000-000000000000"}); !isErr {
		t.Error("unknown mission: want a tool error")
	}

	e.json(false, http.MethodPatch, "/api/v1/missions/"+id, `{"status":"open"}`, 200)
	patient := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/patients", `{"last_name":"Doe","missions":["`+id+`"]}`, 201)["id"])

	patients, isErr := call("list_patients", map[string]any{"mission": id, "query": "do"})
	if list, _ := patients["patients"].([]any); isErr || len(list) != 1 {
		t.Errorf("patients: %v", patients)
	}

	if p, isErr := call("get_patient", map[string]any{"id": patient}); isErr || p["last_name"] != "Doe" {
		t.Errorf("patient: %v", p)
	}

	// The mission has no type, so the AAO has no rule for it.
	if p, isErr := call("aao_proposal", map[string]any{"mission_id": id}); isErr || p["status"] != "no_rule" {
		t.Errorf("aao_proposal: %v", p)
	}

	// Reads change nothing: no audit entries beyond the two creations.
	if got := len(e.auditOf(entityMissions, id)); got != 2 {
		t.Errorf("mission audit entries = %d, want 2", got)
	}
}
