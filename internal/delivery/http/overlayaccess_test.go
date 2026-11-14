package http_test

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// memOverlayAccess is an in-memory usecase.OverlayAccessRepository.
type memOverlayAccess struct {
	mu    sync.Mutex
	rules map[string]domain.OverlayAccess
}

func newMemOverlayAccess() *memOverlayAccess {
	return &memOverlayAccess{rules: map[string]domain.OverlayAccess{}}
}

func (m *memOverlayAccess) List(context.Context) ([]domain.OverlayAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.OverlayAccess, 0, len(m.rules))
	for _, a := range m.rules {
		out = append(out, a)
	}
	return out, nil
}

func (m *memOverlayAccess) Get(_ context.Context, id string) (domain.OverlayAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.rules[id]
	if !ok {
		return domain.OverlayAccess{}, domain.ErrNotFound
	}
	return a, nil
}

func (m *memOverlayAccess) Put(ctx context.Context, a domain.OverlayAccess) (domain.OverlayAccess, error) {
	actor, _ := domain.ActorFrom(ctx)
	a.Meta = domain.Meta{CreatedAt: storedAt, CreatedBy: actor, UpdatedAt: storedAt, UpdatedBy: actor}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rules[a.OverlayID] = a
	return a, nil
}

func (m *memOverlayAccess) Delete(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rules, id)
	return nil
}

func strs(t *testing.T, v any) []string {
	t.Helper()
	raw, ok := v.([]any)
	if !ok {
		t.Fatalf("%v is not an array", v)
	}
	out := make([]string, len(raw))
	for i, x := range raw {
		out[i], _ = x.(string)
	}
	return out
}

func TestOverlayAccessEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	path := "/api/v1/overlay-access/" + overlayID

	if list := e.json(true, http.MethodGet, "/api/v1/overlay-access", "", 200)["overlay_access"].([]any); len(list) != 0 {
		t.Fatalf("initial list %v", list)
	}
	// svc-backup signs in, so it is a known user.
	e.json(false, http.MethodGet, "/api/v1/whoami", "", 200)

	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/overlay-access", "", 403), "missing required group")
	wantDetail(t, e.json(false, http.MethodPut, path, `{"everyone":false,"users":[],"groups":[]}`, 403), "missing required group")
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/overlay-access/x", `{"everyone":false,"users":[],"groups":[]}`, 400), "UUID")
	wantDetail(t, e.json(true, http.MethodPut, path, `{"everyone":false,"users":[]}`, 400), "groups is required")
	wantDetail(t, e.json(true, http.MethodPut, path, `{"users":[],"groups":[]}`, 400), "everyone is required")
	wantDetail(t, e.json(true, http.MethodPut, path, `{"everyone":false,"users":["`+missingID+`"],"groups":[]}`, 422), "does not exist")
	wantDetail(t, e.json(true, http.MethodPut, path, `{"everyone":false,"users":[],"groups":[" "]}`, 400), "group name")

	put := e.json(true, http.MethodPut, path, `{"everyone":false,"users":["`+svcID+`","`+svcID+`"],"groups":[" ops ","backup","ops"]}`, 200)
	if put["overlay_id"] != overlayID || !slices.Equal(strs(t, put["users"]), []string{svcID}) ||
		!slices.Equal(strs(t, put["groups"]), []string{"backup", "ops"}) || put["updated_by"] != "jdoe" || put["everyone"] != false {
		t.Errorf("put %v", put)
	}
	// Granted to everyone, then to nobody but the admin group.
	if put = e.json(true, http.MethodPut, path, `{"everyone":true,"users":[],"groups":[]}`, 200); put["everyone"] != true {
		t.Errorf("everyone %v", put)
	}
	put = e.json(true, http.MethodPut, path, `{"everyone":false,"users":[],"groups":[]}`, 200)
	if put["everyone"] != false || len(strs(t, put["users"])) != 0 || len(strs(t, put["groups"])) != 0 {
		t.Errorf("emptied %v", put)
	}
	list := e.json(true, http.MethodGet, "/api/v1/overlay-access", "", 200)["overlay_access"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["overlay_id"] != overlayID {
		t.Errorf("list %v", list)
	}

	// Revoking deletes the grant; revoking again changes nothing.
	e.do(true, http.MethodDelete, path, "", nil)
	if rec := e.do(true, http.MethodDelete, path, "", nil); rec.Code != 204 {
		t.Errorf("second delete = %d", rec.Code)
	}
	if list := e.json(true, http.MethodGet, "/api/v1/overlay-access", "", 200)["overlay_access"].([]any); len(list) != 0 {
		t.Errorf("list after delete %v", list)
	}
	// It can be granted again.
	e.json(true, http.MethodPut, path, `{"everyone":false,"users":[],"groups":["ops"]}`, 200)
}
