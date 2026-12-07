package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/handler"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

var timestampRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

// fakeMissions is a handler.MissionService returning canned results and
// recording its input.
type fakeMissions struct {
	mission domain.Mission
	err     error

	gotFilter domain.MissionFilter
	gotSearch domain.MissionSearch
	gotID     string
	gotPatch  usecase.MissionPatch
	gotCreate domain.Mission
}

var _ handler.MissionService = (*fakeMissions)(nil)

func (f *fakeMissions) Create(_ context.Context, m domain.Mission) (domain.Mission, error) {
	f.gotCreate = m
	if f.err != nil {
		return domain.Mission{}, f.err
	}

	m.ID = f.mission.ID
	m.Meta = f.mission.Meta

	return m, nil
}

func (f *fakeMissions) Delete(_ context.Context, id string) error {
	f.gotID = id
	return f.err
}

func (f *fakeMissions) Get(_ context.Context, id string) (domain.Mission, error) {
	f.gotID = id
	return f.mission, f.err
}

func (f *fakeMissions) List(_ context.Context, filter domain.MissionFilter) ([]domain.Mission, string, error) {
	f.gotFilter = filter
	if f.err != nil {
		return nil, "", f.err
	}

	return []domain.Mission{f.mission}, "next-cursor", nil
}

func (f *fakeMissions) Search(_ context.Context, q domain.MissionSearch) (domain.MissionSearchPage, error) {
	f.gotSearch = q
	return domain.MissionSearchPage{Missions: []domain.Mission{f.mission}, Total: 1, Page: 1, PageSize: 20}, f.err
}

func (f *fakeMissions) Update(_ context.Context, id string, p usecase.MissionPatch) (domain.Mission, error) {
	f.gotID, f.gotPatch = id, p
	return f.mission, f.err
}

func newMissionsRouter(f *fakeMissions) *gin.Engine {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	h := handler.NewMissionsHandler(f)
	r.GET("/missions", h.List)
	r.GET("/missions/search", h.Search)
	r.POST("/missions", h.Create)
	r.GET("/missions/:id", h.Get)
	r.PUT("/missions/:id", h.Replace)
	r.PATCH("/missions/:id", h.Patch)
	r.DELETE("/missions/:id", h.Delete)

	return r
}

func send(r http.Handler, method, path, body string) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}

	req := httptest.NewRequestWithContext(context.Background(), method, path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	return rec
}

func sampleMission() domain.Mission {
	at := time.Date(2026, 1, 2, 3, 4, 5, 678_901_000, time.FixedZone("CET", 3600))

	return domain.Mission{
		ID: "0196f3a0-0000-7000-8000-000000000001", OccurredEvent: eventFire, Status: domain.MissionStatus("open"),
		Tags:      []string{"a"},
		CreatedAt: at, CreatedBy: "alice", UpdatedAt: at.Add(time.Second), UpdatedBy: "bob",
	}
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()

	var v map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decoding %s: %v", rec.Body, err)
	}

	return v
}

func wantProblem(t *testing.T, rec *httptest.ResponseRecorder, status int, detail string) {
	t.Helper()

	if rec.Code != status {
		t.Fatalf("status = %d, want %d (body %s)", rec.Code, status, rec.Body)
	}

	if ct := rec.Header().Get("Content-Type"); ct != problem.ContentType {
		t.Errorf("Content-Type = %q, want %q", ct, problem.ContentType)
	}

	if d, _ := decode(t, rec)["detail"].(string); !strings.Contains(d, detail) {
		t.Errorf("detail %q does not contain %q", d, detail)
	}
}

func TestMissionsGet_ResponseShape(t *testing.T) {
	t.Parallel()

	f := &fakeMissions{mission: sampleMission()}

	rec := send(newMissionsRouter(f), http.MethodGet, "/missions/abc", "")
	if rec.Code != http.StatusOK || f.gotID != "abc" {
		t.Fatalf("status %d, id %q", rec.Code, f.gotID)
	}

	v := decode(t, rec)
	for _, k := range []string{"created_at", "updated_at"} {
		if s, _ := v[k].(string); !timestampRE.MatchString(s) {
			t.Errorf("%s = %q, want RFC 3339 UTC with milliseconds", k, v[k])
		}
	}

	if v["created_at"] != "2026-01-02T02:04:05.678Z" || v["updated_by"] != "bob" {
		t.Errorf("meta %v", v)
	}

	if got, want := rec.Header().Get("ETag"), `"2026-01-02T02:04:06.678Z"`; got != want {
		t.Errorf("ETag = %q, want %q", got, want)
	}
	// Absent optional references render as null, not "".
	if v["mission_type"] != nil || v["scope"] != nil || v["address_coordinates"] != nil {
		t.Errorf("optional fields %v", v)
	}
}

func TestMissionsErrorMapping(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		err    error
		status int
		detail string
	}{
		{fmt.Errorf("loading: %w: mission %q", domain.ErrNotFound, "x"), http.StatusNotFound, `not found: mission "x"`},
		{fmt.Errorf("%w: occurred_event must not be blank", domain.ErrInvalid), http.StatusBadRequest, "must not be blank"},
		{usecase.ErrInvalidFilter, http.StatusBadRequest, ""},
		{domain.ErrInvalidReference, http.StatusUnprocessableEntity, ""},
		{domain.ErrDuplicate, http.StatusConflict, ""},
		{domain.ErrMissionClosed, http.StatusConflict, "closed"},
		{domain.ErrConflict, http.StatusConflict, ""},
		{domain.ErrPreconditionFailed, http.StatusPreconditionFailed, "changed"},
		{domain.ErrForbidden, http.StatusForbidden, ""},
		{domain.ErrNoActor, http.StatusForbidden, ""},
		{usecase.ErrPDFUnavailable, http.StatusServiceUnavailable, ""},
		{errors.New("db exploded: secret"), http.StatusInternalServerError, ""},
	} {
		t.Run(http.StatusText(tc.status)+"/"+tc.err.Error(), func(t *testing.T) {
			t.Parallel()

			rec := send(newMissionsRouter(&fakeMissions{err: tc.err}), http.MethodGet, "/missions/x", "")
			wantProblem(t, rec, tc.status, tc.detail)

			if tc.status == http.StatusInternalServerError && strings.Contains(rec.Body.String(), "secret") {
				t.Error("internal error details leak to the client")
			}
		})
	}
}

func TestMissionsList_Parsing(t *testing.T) {
	t.Parallel()

	f := &fakeMissions{mission: sampleMission()}
	r := newMissionsRouter(f)

	rec := send(r, http.MethodGet, "/missions?limit=5&before=b&status=open&tag=a&tag=b&historic=true", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}

	got := f.gotFilter
	if got.Limit != 5 || got.Before != "b" || got.Status != "open" || len(got.Tags) != 2 || !got.IncludeClosed {
		t.Errorf("filter %+v", got)
	}

	v := decode(t, rec)
	if items, _ := v["missions"].([]any); len(items) != 1 || v["next_before"] != "next-cursor" {
		t.Errorf("list %v", v)
	}

	wantProblem(t, send(r, http.MethodGet, "/missions?limit=x", ""), http.StatusBadRequest, "limit must be an integer")
	wantProblem(t, send(r, http.MethodGet, "/missions?historic=maybe", ""), http.StatusBadRequest, "historic must be a boolean")
	wantProblem(t, send(r, http.MethodGet, "/missions/search?page=0", ""), http.StatusBadRequest, "page must be a positive integer")
	wantProblem(t, send(r, http.MethodGet, "/missions/search?created_from=yesterday", ""), http.StatusBadRequest, "RFC 3339")
}

func TestMissionsSearch_TrimsQuery(t *testing.T) {
	t.Parallel()

	f := &fakeMissions{mission: sampleMission()}

	rec := send(newMissionsRouter(f), http.MethodGet, "/missions/search?q=%20fire%20&page=2&page_size=10&sort=created&order=desc", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}

	if s := f.gotSearch; s.Text != "fire" || s.Page != 2 || s.PageSize != 10 || s.Sort != "created" || s.Order != "desc" {
		t.Errorf("search %+v", s)
	}

	if v := decode(t, rec); v["total"] != float64(1) {
		t.Errorf("response %v", v)
	}
}

func TestMissionsCreate(t *testing.T) {
	t.Parallel()

	f := &fakeMissions{mission: sampleMission()}
	r := newMissionsRouter(f)

	rec := send(r, http.MethodPost, "/missions",
		`{"occurred_event":"Fire","tags":["x"],"address_coordinates":{"lat":50.7,"lon":7.1},"mission_type":null,"id":"ignored",`+
			`"destination_object_name":"Hospital","destination_coordinates":{"lat":50.6,"lon":7.2}}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}

	if loc := rec.Header().Get("Location"); loc != "/api/v1/missions/"+f.mission.ID {
		t.Errorf("Location = %q", loc)
	}

	if rec.Header().Get("ETag") == "" {
		t.Error("created entity has no ETag")
	}

	m := f.gotCreate
	if m.OccurredEvent != eventFire || len(m.Tags) != 1 || m.Address.Coordinates == nil || m.Address.Coordinates.Lat != 50.7 ||
		m.Destination.ObjectName != "Hospital" || m.Destination.Coordinates == nil || m.Destination.Coordinates.Lon != 7.2 {
		t.Errorf("created %+v", m)
	}

	for body, detail := range map[string]string{
		`{}`:                                     "occurred_event is required",
		`{"occurred_event":1}`:                   "occurred_event must be of type string",
		`{"occurred_event":"x","status":"open"}`: `unknown field "status"`,
		`[]`:                                     "JSON object",
		`not json`:                               "JSON object",
		`{"occurred_event":"x","tags":"notarray"}`: "tags must be of type array",
	} {
		wantProblem(t, send(r, http.MethodPost, "/missions", body), http.StatusBadRequest, detail)
	}
}

func TestMissionsCreate_BodyTooLarge(t *testing.T) {
	t.Parallel()

	body := `{"occurred_event":"` + strings.Repeat("x", 2<<20) + `"}`
	wantProblem(t, send(newMissionsRouter(&fakeMissions{}), http.MethodPost, "/missions", body),
		http.StatusRequestEntityTooLarge, "too large")
}

func TestMissionsPutAndPatch(t *testing.T) {
	t.Parallel()

	f := &fakeMissions{mission: sampleMission()}
	r := newMissionsRouter(f)

	// PUT needs every writable field.
	wantProblem(t, send(r, http.MethodPut, "/missions/m1", `{"occurred_event":"x"}`), http.StatusBadRequest, "is required")

	// PATCH changes only the given fields, tags via tags_add / tags_remove.
	rec := send(r, http.MethodPatch, "/missions/m1", `{"status":"open","tags_add":["n"],"scope":null}`)
	if rec.Code != http.StatusOK || f.gotID != "m1" {
		t.Fatalf("status %d, id %q: %s", rec.Code, f.gotID, rec.Body)
	}

	p := f.gotPatch
	if !p.Status.Set || p.Status.Value != "open" || p.OccurredEvent.Set || len(p.TagsAdd) != 1 ||
		!p.ScopeID.Set || p.ScopeID.Value != "" {
		t.Errorf("patch %+v", p)
	}

	wantProblem(t, send(r, http.MethodPatch, "/missions/m1", `{"tags":["x"]}`), http.StatusBadRequest, "tags_add")
}

func TestMissionsDelete(t *testing.T) {
	t.Parallel()

	f := &fakeMissions{}

	rec := send(newMissionsRouter(f), http.MethodDelete, "/missions/m1", "")
	if rec.Code != http.StatusNoContent || f.gotID != "m1" {
		t.Fatalf("status %d, id %q", rec.Code, f.gotID)
	}
}
