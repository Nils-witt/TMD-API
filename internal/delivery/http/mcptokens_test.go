package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	httpdelivery "github.com/nils-witt/universal-go-api/internal/delivery/http"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/testutil"
)

// memMCPTokens is an in-memory usecase.MCPTokenRepository over the users of
// a memRepo.
type memMCPTokens struct {
	users *memRepo

	mu      sync.Mutex
	seq     int
	tokens  map[string]domain.MCPToken
	hashes  map[string][]byte
	revoked map[string]bool
}

func newMemMCPTokens(users *memRepo) *memMCPTokens {
	return &memMCPTokens{users: users, tokens: map[string]domain.MCPToken{}, hashes: map[string][]byte{}, revoked: map[string]bool{}}
}

func (m *memMCPTokens) Create(ctx context.Context, t domain.MCPToken, hash []byte) (domain.MCPToken, error) {
	u, err := m.users.GetByUsername(ctx, t.Username)
	if err != nil {
		return domain.MCPToken{}, fmt.Errorf("%w: unknown user", domain.ErrInvalidReference)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.seq++
	t.ID = fmt.Sprintf("0196f3a0-0000-7000-8000-%012d", 100+m.seq)
	t.UserID = u.ID
	t.Meta = domain.Meta{CreatedAt: storedAt, CreatedBy: t.Username, UpdatedAt: storedAt, UpdatedBy: t.Username}
	m.tokens[t.ID] = t
	m.hashes[t.ID] = bytes.Clone(hash)

	return t, nil
}

func (m *memMCPTokens) Get(_ context.Context, id string) (domain.MCPToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.tokens[id]
	if !ok || m.revoked[id] {
		return domain.MCPToken{}, fmt.Errorf("%w: MCP token", domain.ErrNotFound)
	}

	return t, nil
}

func (m *memMCPTokens) List(_ context.Context, username string) ([]domain.MCPToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out []domain.MCPToken

	for id, t := range m.tokens {
		if !m.revoked[id] && (username == "" || t.Username == username) {
			out = append(out, t)
		}
	}

	slices.SortFunc(out, func(a, b domain.MCPToken) int { return strings.Compare(b.ID, a.ID) })

	return out, nil
}

func (m *memMCPTokens) Revoke(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.tokens[id]; !ok || m.revoked[id] {
		return fmt.Errorf("%w: MCP token", domain.ErrNotFound)
	}

	m.revoked[id] = true

	return nil
}

func (m *memMCPTokens) ByHash(_ context.Context, hash []byte) (domain.MCPToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for id, h := range m.hashes {
		if bytes.Equal(h, hash) && !m.revoked[id] {
			return m.tokens[id], nil
		}
	}

	return domain.MCPToken{}, domain.ErrNotFound
}

func (m *memMCPTokens) TouchUsed(_ context.Context, id string, now time.Time, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	t := m.tokens[id]
	t.LastUsedAt = &now
	m.tokens[id] = t

	return nil
}

// tokenCall sends body to path as the caller authz identifies: "jwt:<token>",
// "proxy" (svc-backup by client certificate) or "bearer:<raw>".
func tokenCall(t *testing.T, env testEnv, method, path, authz, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()

	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}

	req := httptest.NewRequestWithContext(t.Context(), method, path, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	switch {
	case authz == "proxy":
		req.Header.Set(proxyHeader, "CN=svc-backup,O=Example")
	case strings.HasPrefix(authz, "bearer:"):
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(authz, "bearer:"))
	}

	rec := httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)

	var out map[string]any

	_ = json.Unmarshal(rec.Body.Bytes(), &out)

	return rec, out
}

func TestMCPTokens_DisabledWithoutMCP(t *testing.T) {
	t.Parallel()
	env := newEnv(t)

	jwt := "bearer:" + env.provider.Token(t, env.provider.Claims())
	if rec, _ := tokenCall(t, env, http.MethodGet, "/api/v1/me/mcp-tokens", jwt, ""); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

func TestMCPTokens_EndToEnd(t *testing.T) {
	t.Parallel()
	env := newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) { d.MCPEnabled = true })
	jwt := "bearer:" + env.provider.Token(t, env.provider.Claims()) // jdoe, admin

	// svc-backup creates a token for itself.
	rec, created := tokenCall(t, env, http.MethodPost, "/api/v1/me/mcp-tokens", "proxy",
		`{"name":"Claude","scopes":["missions.history.search"],"expires_at":"2999-01-01T00:00:00Z"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}

	id, _ := created["id"].(string)

	secret, _ := created["token"].(string)
	if !strings.HasPrefix(secret, domain.MCPTokenPrefix) || created["username"] != userSvcBackup ||
		created["expires_at"] != "2999-01-01T00:00:00.000Z" || created["last_used_at"] != nil {
		t.Errorf("created %v", created)
	}

	if rec.Header().Get("Location") != "/api/v1/me/mcp-tokens/"+id || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("headers %v", rec.Header())
	}

	if _, jdoeTok := tokenCall(t, env, http.MethodPost, "/api/v1/me/mcp-tokens", jwt, `{"name":"Mine"}`); jdoeTok["id"] == nil {
		t.Fatalf("jdoe create: %v", jdoeTok)
	}

	// Validation.
	for body, want := range map[string]string{
		`{}`:                              "name is required",
		`{"name":" "}`:                    "name must not be blank",
		`{"name":"a","scopes":["admin"]}`: `unknown scope "admin"`,
		`{"name":"a","expires_at":"2000-01-01T00:00:00Z"}`: "expires_at must be in the future",
		`{"name":"a","token":"ugmcp_mine"}`:                "",
	} {
		rec, out := tokenCall(t, env, http.MethodPost, "/api/v1/me/mcp-tokens", "proxy", body)
		if want == "" {
			// A token sent back (e.g. from a response) is ignored.
			if rec.Code != http.StatusCreated || out["token"] == "ugmcp_mine" {
				t.Errorf("%s: %d %v", body, rec.Code, out)
			}

			continue
		}

		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", body, rec.Code)
		}

		wantDetail(t, out, want)
	}

	// Own tokens only; the secret is never listed.
	_, own := tokenCall(t, env, http.MethodGet, "/api/v1/me/mcp-tokens", "proxy", "")

	list, _ := own["mcp_tokens"].([]any)
	if len(list) != 2 {
		t.Fatalf("svc-backup lists %v", own)
	}

	for _, it := range list {
		if tok := testutil.As[map[string]any](t, it); tok["username"] != userSvcBackup || tok["token"] != nil {
			t.Errorf("listed %v", tok)
		}
	}

	if rec, _ := tokenCall(t, env, http.MethodGet, "/api/v1/me/mcp-tokens/"+id, jwt, ""); rec.Code != http.StatusNotFound {
		t.Errorf("jdoe reads svc-backup's token: %d", rec.Code)
	}

	if rec, _ := tokenCall(t, env, http.MethodDelete, "/api/v1/me/mcp-tokens/"+id, jwt, ""); rec.Code != http.StatusNotFound {
		t.Errorf("jdoe revokes svc-backup's token via /me: %d", rec.Code)
	}

	if rec, got := tokenCall(t, env, http.MethodGet, "/api/v1/me/mcp-tokens/"+id, "proxy", ""); rec.Code != http.StatusOK || got[fieldName] != "Claude" || rec.Header().Get("ETag") == "" {
		t.Errorf("owner reads token: %d %v", rec.Code, got)
	}

	if _, scopes := tokenCall(t, env, http.MethodGet, "/api/v1/me/mcp-tokens/scopes", "proxy", ""); len(testutil.As[[]any](t, scopes["scopes"])) != len(domain.GrantablePermissions) {
		t.Errorf("scopes %v", scopes)
	}

	// Admin routes.
	if rec, _ := tokenCall(t, env, http.MethodGet, "/api/v1/mcp-tokens", "proxy", ""); rec.Code != http.StatusForbidden {
		t.Errorf("non-admin lists all: %d", rec.Code)
	}

	if _, all := tokenCall(t, env, http.MethodGet, "/api/v1/mcp-tokens", jwt, ""); len(testutil.As[[]any](t, all["mcp_tokens"])) != 3 {
		t.Errorf("admin lists %v", all)
	}

	if _, some := tokenCall(t, env, http.MethodGet, "/api/v1/mcp-tokens?username=JDOE", jwt, ""); len(testutil.As[[]any](t, some["mcp_tokens"])) != 1 {
		t.Errorf("admin lists jdoe's %v", some)
	}

	if rec, _ := tokenCall(t, env, http.MethodGet, "/api/v1/mcp-tokens/"+id, jwt, ""); rec.Code != http.StatusOK {
		t.Errorf("admin reads: %d", rec.Code)
	}

	// The token works on the MCP endpoint, and only there.
	s := mcpSession(t, env.router, secret)
	if tools, err := s.ListTools(t.Context(), nil); err != nil || len(tools.Tools) == 0 {
		t.Fatalf("tools/list with an MCP token: %v", err)
	}

	if _, got := tokenCall(t, env, http.MethodGet, "/api/v1/me/mcp-tokens/"+id, "proxy", ""); got["last_used_at"] == nil {
		t.Error("last_used_at not recorded")
	}

	for _, path := range []string{pathWhoami, "/api/v1/me/mcp-tokens", "/auth/me"} {
		rec, out := tokenCall(t, env, http.MethodGet, path, "bearer:"+secret, "")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s with an MCP token: %d", path, rec.Code)
		}

		wantDetail(t, out, "only accepted on /api/v1/mcp")
	}

	if rec, _ := tokenCall(t, env, http.MethodPost, "/api/v1/me/mcp-tokens", "bearer:"+secret, `{"name":"x"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("creating a token with a token: %d", rec.Code)
	}

	// Revoked by the admin, it stops working at once.
	if rec, _ := tokenCall(t, env, http.MethodDelete, "/api/v1/mcp-tokens/"+id, jwt, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("admin revokes: %d", rec.Code)
	}

	mcpReq := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if rec, _ := tokenCall(t, env, http.MethodPost, "/api/v1/mcp", "bearer:"+secret, mcpReq); rec.Code != http.StatusUnauthorized {
		t.Errorf("revoked token on /api/v1/mcp: %d", rec.Code)
	}

	if rec, _ := tokenCall(t, env, http.MethodGet, "/api/v1/me/mcp-tokens/"+id, "proxy", ""); rec.Code != http.StatusNotFound {
		t.Errorf("revoked token readable: %d", rec.Code)
	}

	if rec, _ := tokenCall(t, env, http.MethodDelete, "/api/v1/me/mcp-tokens/"+id, "proxy", ""); rec.Code != http.StatusNotFound {
		t.Errorf("revoking twice: %d", rec.Code)
	}

	if rec, _ := tokenCall(t, env, http.MethodPost, "/api/v1/mcp", "bearer:ugmcp_unknown", mcpReq); rec.Code != http.StatusUnauthorized {
		t.Errorf("unknown token: %d", rec.Code)
	}
}
