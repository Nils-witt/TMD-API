package http_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/testutil"
)

func TestIfMatch(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	patch := func(path, ifMatch, body string) (int, string) {
		t.Helper()

		rec := e.do(false, http.MethodPatch, path, "application/json", strings.NewReader(body), "If-Match", ifMatch)

		return rec.Code, rec.Header().Get("ETag")
	}

	rec := e.do(false, http.MethodPost, "/api/v1/missions", "application/json", strings.NewReader(`{"occurred_event":"Fire"}`))
	created := expect(t, rec, http.StatusCreated)
	path := "/api/v1/missions/" + testutil.As[string](t, created["id"])

	v1 := rec.Header().Get("ETag")
	if v1 != `"`+testutil.As[string](t, created["updated_at"])+`"` {
		t.Fatalf("ETag %q does not name updated_at %v", v1, created["updated_at"])
	}

	if got := e.do(false, http.MethodGet, path, "", nil).Header().Get("ETag"); got != v1 {
		t.Fatalf("GET ETag = %q, want %q", got, v1)
	}

	// The current version is accepted and yields a new one.
	time.Sleep(2 * time.Millisecond) // versions have millisecond precision

	code, v2 := patch(path, v1, `{"occurred_event":"Fire, 2nd floor"}`)
	if code != http.StatusOK || v2 == "" || v2 == v1 {
		t.Fatalf("PATCH with current ETag: %d, ETag %q (was %q)", code, v2, v1)
	}

	// A stale version is rejected and changes nothing.
	if code, _ := patch(path, v1, `{"occurred_event":"lost update"}`); code != http.StatusPreconditionFailed {
		t.Fatalf("PATCH with stale ETag: %d, want 412", code)
	}

	if v := e.json(false, http.MethodGet, path, "", 200); v["occurred_event"] != "Fire, 2nd floor" {
		t.Fatalf("stale write changed the mission: %v", v)
	}

	// Any listed version may match; weak and malformed tags never do.
	if code, _ := patch(path, v1+`, `+v2, `{}`); code != http.StatusOK {
		t.Fatalf("PATCH with a list containing the current ETag: %d", code)
	}

	for _, tag := range []string{"W/" + v2, "garbage", `"2020-01-01"`} {
		if code, _ := patch(path, tag, `{}`); code != http.StatusPreconditionFailed {
			t.Errorf("If-Match %s: %d, want 412", tag, code)
		}
	}
	// "*" and no header are unconditional.
	if code, _ := patch(path, "*", `{}`); code != http.StatusOK {
		t.Errorf("If-Match *: %d", code)
	}

	// Deleting with a stale version fails; with the current one it works.
	rec = e.do(false, http.MethodDelete, path, "", nil, "If-Match", v1)
	expect(t, rec, http.StatusPreconditionFailed)
	rec = e.do(false, http.MethodDelete, path, "", nil, "If-Match", v2)
	expect(t, rec, http.StatusNoContent)
}

func TestIfMatch_Catalog(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	rec := e.do(true, http.MethodPost, "/api/v1/scopes", "application/json", strings.NewReader(`{"name":"North"}`))
	created := expect(t, rec, http.StatusCreated)
	path := "/api/v1/scopes/" + testutil.As[string](t, created["id"])
	stale := rec.Header().Get("ETag")

	time.Sleep(2 * time.Millisecond)
	e.json(true, http.MethodPatch, path, `{"name":"North-East"}`, 200)
	rec = e.do(true, http.MethodPut, path, "application/json", strings.NewReader(`{"name":"South"}`), "If-Match", stale)
	expect(t, rec, http.StatusPreconditionFailed)
}
