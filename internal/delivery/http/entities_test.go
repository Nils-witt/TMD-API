package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	httpdelivery "nilswitt.dev/tmd-api/internal/delivery/http"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/blobfs"
	"nilswitt.dev/tmd-api/internal/infrastructure/pdfform"
	"nilswitt.dev/tmd-api/internal/infrastructure/pongo2tpl"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres/pgtest"
	"nilswitt.dev/tmd-api/internal/infrastructure/webhook"
	"nilswitt.dev/tmd-api/internal/testutil"
	"nilswitt.dev/tmd-api/internal/usecase"
)

const (
	testMaxUpload = 32 << 10 // above the signed fixture PDFs
	missingID     = "0196f3a0-0000-7000-8000-0000000000ff"
)

var timestampRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

// entityEnv is a test router backed by PostgreSQL and a temporary blob
// directory. admin is a bearer token of an admin group member; requests
// without a token authenticate as the non-admin svc-backup via its client
// certificate.
type entityEnv struct {
	testEnv
	admin string
	pdf   *fakePDF
	audit *postgres.AuditLogRepository
	// worker runs the workflows of the inbox rows when its Drain is called.
	worker *usecase.InboxWorker
	// due records the due tasks when its Scan is called, unitStatus the FMS
	// status changes passed to its Record.
	due        *usecase.DueScanner
	unitStatus *usecase.UnitStatusInbox
	t          *testing.T
	// sessions are the sessions of the admin (true) and svc-backup (false)
	// requests: the admin works as All permissions, svc-backup as the
	// operator function, both in the Global scope.
	sessions map[bool]string
	// hooks receives the webhooks of action tasks.
	hooks *hookServer
	// changes feeds the event streams; nothing listens to the database.
	changes *usecase.ChangeFeed
}

// hookServer records the webhooks it receives. A path ending in /fail
// answers 500, any other 204.
type hookServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []hookRequest
}

type hookRequest struct {
	Method, Path string
	Header       http.Header
	Body         string
}

func newHookServer(t *testing.T) *hookServer {
	t.Helper()

	h := &hookServer{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)

		h.mu.Lock()
		h.requests = append(h.requests, hookRequest{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: string(body)})
		h.mu.Unlock()

		if strings.HasSuffix(r.URL.Path, "/fail") {
			http.Error(w, "upstream down", http.StatusInternalServerError)
			return
		}

		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(h.Close)

	return h
}

// received returns the requests received so far.
func (h *hookServer) received() []hookRequest {
	h.mu.Lock()
	defer h.mu.Unlock()

	return append([]hookRequest(nil), h.requests...)
}

// fakePDF is a PDF converter that records the pages it converts.
type fakePDF struct {
	mu    sync.Mutex
	pages []string
}

func (f *fakePDF) Convert(_ context.Context, html string, _ []usecase.Attachment) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.pages = append(f.pages, html)

	// A page with signature fields needs a PDF carrying their markers.
	if strings.Contains(html, domain.SignatureFieldURL("")) {
		return os.ReadFile("../../infrastructure/pdfform/testdata/report.pdf")
	}

	return []byte("%PDF-1.7 generated"), nil
}

// last returns the last page converted.
func (f *fakePDF) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()

	if len(f.pages) == 0 {
		return ""
	}

	return f.pages[len(f.pages)-1]
}

func newEntityEnv(t *testing.T) entityEnv {
	t.Helper()
	pool := pgtest.NewPool(t)

	blobs, err := blobfs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = blobs.Close() })

	catalogs := postgres.NewCatalogRepository(pool)
	users := newMemRepo()
	users.upserted = func(u domain.User) { storeUser(t, pool, u) }
	pdf := &fakePDF{}
	audit := postgres.NewAuditLogRepository(pool)

	renderer, err := pongo2tpl.New()
	if err != nil {
		t.Fatal(err)
	}

	var (
		worker     *usecase.InboxWorker
		due        *usecase.DueScanner
		unitStatus *usecase.UnitStatusInbox
	)

	hooks := newHookServer(t)
	changes := usecase.NewChangeFeed()
	functions := newMemFunctions(memGroups{users: users})
	functions.created = func(fn domain.UserFunction) { storeFunction(t, pool, fn) }
	storeFunction(t, pool, functions.byID[operatorFunctionID])

	env := newEnvWithUsers(t, adminGroup, users, func(d *httpdelivery.Deps) {
		accessDepsWith(adminGroup, users, catalogs, functions)(d)

		missions := postgres.NewMissionRepository(pool)
		templates := postgres.NewExportTemplateRepository(pool)
		export := usecase.NewMissionExportService(usecase.MissionExportDeps{
			Sources: usecase.ExportSources{
				Missions: missions, Logbook: postgres.NewLogbookRepository(pool), Tasks: postgres.NewTaskRepository(pool),
				Blobs: blobs, Catalogs: catalogs, MissionTypes: postgres.NewMissionTypeRepository(pool), Users: users,
			},
			Templates: templates, Renderer: renderer, PDF: pdf, Forms: pdfform.New(), Audit: audit, Location: time.UTC,
		})
		d.ExportTemplates = usecase.NewExportTemplateService(templates, renderer)
		d.MissionExport = export
		d.Reports = usecase.NewReportService(postgres.NewReportRepository(pool), blobs, export, users, missions)
		missionSettings := postgres.NewMissionSettingsRepository(pool)
		missionsSvc := usecase.NewMissionService(missions, catalogs, missionSettings)
		logbookSvc := usecase.NewLogbookService(postgres.NewLogbookRepository(pool), missions, blobs)
		tasksSvc := usecase.NewTaskService(postgres.NewTaskRepository(pool), missions)
		tasksSvc.SetActions(usecase.TaskActions{
			Executors: map[string]usecase.TaskActionExecutor{
				domain.TaskActionKindWebhook: webhook.New(webhook.Options{Timeout: 5 * time.Second, AllowPrivate: true, UserAgent: "test"}),
			},
			Logbook: logbookSvc,
		})

		missionUnits := postgres.NewMissionUnitRepository(pool)
		missionUnitsSvc := usecase.NewMissionUnitService(missionUnits, missions, fakeUnits{})
		d.Missions, d.Logbook, d.Tasks, d.MissionUnits = missionsSvc, logbookSvc, tasksSvc, missionUnitsSvc
		patientsSvc := usecase.NewPatientService(postgres.NewPatientRepository(pool))
		d.Patients = patientsSvc
		d.Transports = usecase.NewTransportService(postgres.NewTransportRepository(pool), patientsSvc)
		d.UHS = usecase.NewUHSService(postgres.NewUHSRepository(pool), postgres.NewSessionRepository(pool))
		unitScopes := usecase.NewUnitScopeService(postgres.NewUnitScopeRepository(pool), fakeUnits{})
		d.UnitScopes = unitScopes
		d.MissionTypes = usecase.NewMissionTypeService(postgres.NewMissionTypeRepository(pool))
		unitTypes, aaoRules := postgres.NewUnitTypeRepository(pool), postgres.NewAaoRuleRepository(pool)
		aaoSubs, aaoSettings := postgres.NewAaoSubstitutionRepository(pool), postgres.NewAaoSettingsRepository(pool)
		d.UnitTypes = usecase.NewUnitTypeService(unitTypes, fakeUnits{}, unitScopes)
		d.AaoRules = usecase.NewAaoRuleService(aaoRules)
		d.AaoSubstitutions = usecase.NewAaoSubstitutionService(aaoSubs)
		d.AaoSettings = usecase.NewAaoSettingsService(aaoSettings)
		d.Aao = usecase.NewAaoService(usecase.AaoServiceDeps{
			Missions: missions, MissionTypes: postgres.NewMissionTypeRepository(pool), MissionUnits: missionUnits,
			UnitTypes: unitTypes, Rules: aaoRules, Substitutions: aaoSubs, Settings: aaoSettings,
			Assigner: missionUnitsSvc, UnitScopes: postgres.NewUnitScopeRepository(pool), Units: alarmingUnits{},
		})
		d.MedicalCategories = usecase.NewMedicalCategoryService(postgres.NewMedicalCategoryRepository(pool))
		d.TextBlocks = usecase.NewTextBlockService(postgres.NewTextBlockRepository(pool))
		d.Sketches = usecase.NewSketchService(postgres.NewSketchRepository(pool))
		d.MissionTypeGroups = usecase.NewCatalogService(catalogs, domain.CatalogMissionTypeGroups)
		d.LogbookTypes = usecase.NewCatalogService(catalogs, domain.CatalogLogbookTypes)
		d.FileTypes = usecase.NewCatalogService(catalogs, domain.CatalogFileTypes)
		d.Scopes = usecase.NewCatalogService(catalogs, domain.CatalogScopes)
		d.TransmissionWays = usecase.NewCatalogService(catalogs, domain.CatalogTransmissionWays)
		d.MapStyles = usecase.NewMapStyleService(postgres.NewMapStyleRepository(pool))
		d.WMTSLayers = usecase.NewWMTSLayerService(postgres.NewWMTSLayerRepository(pool))
		d.MapSettings = usecase.NewMapSettingsService(postgres.NewMapSettingsRepository(pool))
		d.ScopeMapSettings = usecase.NewScopeMapSettingsService(postgres.NewScopeMapSettingsRepository(pool), postgres.NewMapSettingsRepository(pool))
		d.ServiceURLs = usecase.NewServiceURLsService(postgres.NewServiceURLsRepository(pool))
		d.Instances = usecase.NewInstanceService(postgres.NewInstanceRepository(pool))
		messageTags, messageSettings := postgres.NewMessageTagRepository(pool), postgres.NewMessageSettingsRepository(pool)
		d.Messages = usecase.NewMessageService(usecase.MessageDeps{
			Messages: postgres.NewMessageRepository(pool), Tags: messageTags, Settings: messageSettings,
			Scopes: catalogs, Functions: functions, Blobs: blobs,
		})
		d.MessageTags = usecase.NewMessageTagService(messageTags)
		d.MissionSettings = usecase.NewMissionSettingsService(missionSettings)
		d.MessageSettings = usecase.NewMessageSettingsService(messageSettings)
		d.Layouts = usecase.NewLayoutService(postgres.NewLayoutRepository(pool))
		backups := postgres.NewBackupInstanceRepository(pool)
		d.BackupInstances = usecase.NewBackupInstanceService(backups)
		d.BackupStatus = usecase.NewBackupStatusService(backups, fakeBackupClient)
		workflows := postgres.NewWorkflowRepository(pool)
		d.Workflows = usecase.NewWorkflowService(workflows)
		d.WorkerInbox = usecase.NewWorkerInboxService(postgres.NewInboxRepository(pool))
		inbox := postgres.NewInboxRepository(pool)
		worker = usecase.NewInboxWorker(inbox, nil, usecase.InboxWorkerConfig{ID: "test"}, slog.New(slog.DiscardHandler))
		worker.Handle(domain.InboxKindWorkflowPrefix, usecase.NewWorkflowInboxHandler(usecase.WorkflowInboxDeps{
			Workflows: workflows, Store: inbox, Missions: missions, Tasks: postgres.NewTaskRepository(pool), Units: missionUnits,
			Patients: postgres.NewPatientRepository(pool),
			Services: usecase.WorkflowServices{Missions: missionsSvc, Logbook: logbookSvc, Tasks: tasksSvc, MissionUnits: missionUnitsSvc, Patients: patientsSvc},
			Log:      slog.New(slog.DiscardHandler),
		}))
		due = usecase.NewDueScanner(workflows, inbox, usecase.NewMemoryDueState(), usecase.NewChangeFeed(),
			slog.New(slog.DiscardHandler))
		unitStatus = usecase.NewUnitStatusInbox(nil, inbox, slog.New(slog.DiscardHandler))
		d.MaxUploadBytes = testMaxUpload
		d.MCPEnabled = true
		d.Changes = changes
		withScreens(t, d, postgres.NewScreenRepository(pool, true), missionsSvc)
	})
	e := entityEnv{
		testEnv: env, admin: env.provider.Token(t, env.provider.Claims()), pdf: pdf, audit: audit, worker: worker, due: due, unitStatus: unitStatus, t: t,
		sessions: map[bool]string{}, hooks: hooks, changes: changes,
	}
	e.sessions[true] = e.startSession(true, domain.AllPermissionsFunctionID, "")
	e.sessions[false] = e.startSession(false, operatorFunctionID, "")

	return e
}

// storeFunction writes fn, kept by memFunctions, to pool too: what the
// sessions of fn write refers to it there.
func storeFunction(t *testing.T, pool *pgxpool.Pool, fn domain.UserFunction) {
	t.Helper()
	store(t, pool, `INSERT INTO user_functions (id, name) VALUES ($1, $2)`, fn.ID, fn.Name)
}

// storeUser writes u, kept by memRepo, to pool too: layouts, sessions and
// report shares refer to it there.
func storeUser(t *testing.T, pool *pgxpool.Pool, u domain.User) {
	t.Helper()
	store(t, pool, `INSERT INTO users (id, directory_id, username, email, name, disabled) VALUES ($1, $2, $3, $4, $5, false)
ON CONFLICT (id) DO NOTHING`, u.ID, u.DirectoryID, u.Username, u.Email, u.Name)
}

// store runs a write of a test fixture as the system. It reports with Errorf:
// the repositories of the test server call it from request goroutines.
func store(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()

	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), `SELECT set_config('app.actor', $1, true)`, domain.SystemActor)
		if err == nil {
			_, err = tx.Exec(t.Context(), sql, args...)
		}

		return err
	}); err != nil {
		t.Errorf("storing a fixture: %v", err)
	}
}

// in returns e reporting to t, for the subtests of a scenario sharing one
// environment.
func (e entityEnv) in(t *testing.T) entityEnv {
	t.Helper()

	e.t = t

	return e
}

// startSession starts a session (as the admin or svc-backup) and returns its
// ID; scope "" is Global.
func (e entityEnv) startSession(asAdmin bool, function, scope string) string {
	e.t.Helper()

	body := `{"function":"` + function + `"}`
	if scope != "" {
		body = `{"function":"` + function + `","scope":"` + scope + `"}`
	}

	rec := e.do(asAdmin, http.MethodPost, "/api/v1/sessions", "application/json", strings.NewReader(body), sessionHeader, "")
	v := expect(e.t, rec, 201)
	s, _ := v["session"].(map[string]any)
	id, _ := s["id"].(string)

	return id
}

// sessionHeader names the session of a request; do sends the caller's
// session unless the headers name one (empty for none).
const sessionHeader = "X-Session-ID"

// do sends a request as the admin (asAdmin) or as svc-backup.
func (e entityEnv) do(asAdmin bool, method, path, contentType string, body io.Reader, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(e.t.Context(), method, path, body)
	if asAdmin {
		req.Header.Set("Authorization", "Bearer "+e.admin)
	} else {
		req.Header.Set(proxyHeader, userSvcBackup)
	}

	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	if id := e.sessions[asAdmin]; id != "" {
		req.Header.Set(sessionHeader, id)
	}

	for i := 0; i+1 < len(headers); i += 2 {
		if headers[i+1] == "" {
			req.Header.Del(headers[i])
			continue
		}

		req.Header.Set(headers[i], headers[i+1])
	}

	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)

	return rec
}

// json sends body as JSON (as svc-backup unless asAdmin) and checks the
// status. It returns the decoded response object.
func (e entityEnv) json(asAdmin bool, method, path, body string, status int, headers ...string) map[string]any {
	e.t.Helper()

	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}

	rec := e.do(asAdmin, method, path, "application/json", r, headers...)

	return expect(e.t, rec, status)
}

func expect(t *testing.T, rec *httptest.ResponseRecorder, status int) map[string]any {
	t.Helper()

	if rec.Code != status {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, status, rec.Body)
	}

	var v map[string]any
	if rec.Body.Len() > 0 && strings.Contains(rec.Header().Get("Content-Type"), "json") {
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatalf("decoding %s: %v", rec.Body, err)
		}
	}

	return v
}

func wantDetail(t *testing.T, v map[string]any, substr string) {
	t.Helper()

	if d, _ := v["detail"].(string); !strings.Contains(d, substr) {
		t.Errorf("detail %q does not contain %q", d, substr)
	}
}

func TestCatalogEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	// Changes need the admin group, reads do not.
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/mission-type-groups", `{"name":"Fire"}`, 403), "needs permission")
	rec := e.do(true, http.MethodPost, "/api/v1/mission-type-groups", "application/json", strings.NewReader(`{"name":"Fire"}`))
	group := expect(t, rec, 201)

	id, _ := group["id"].(string)
	if rec.Header().Get("Location") != "/api/v1/mission-type-groups/"+id || group[fieldName] != "Fire" ||
		group["created_by"] != userJDoe || !timestampRE.MatchString(testutil.As[string](t, group["created_at"])) {
		t.Fatalf("created %v (Location %q)", group, rec.Header().Get("Location"))
	}

	list := e.json(false, http.MethodGet, "/api/v1/mission-type-groups", "", 200)
	if items, _ := list["mission_type_groups"].([]any); len(items) != 1 || list["next_before"] != nil {
		t.Errorf("list %v", list)
	}

	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/mission-type-groups", `{"name":"FIRE"}`, 409), "already exists")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/mission-type-groups", `{}`, 400), "name is required")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/mission-type-groups", `{"name":1}`, 400), "name must be of type string")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/mission-type-groups", `{"name":"x","color":"red"}`, 400), `unknown field "color"`)
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/mission-type-groups", `[]`, 400), "JSON object")
	e.json(false, http.MethodPatch, "/api/v1/mission-type-groups/"+id, `{"name":"x"}`, 403)
	e.json(false, http.MethodDelete, "/api/v1/mission-type-groups/"+id, "", 403)

	// PATCH leaves absent fields alone; PUT needs them.
	if v := e.json(true, http.MethodPatch, "/api/v1/mission-type-groups/"+id, `{}`, 200); v[fieldName] != "Fire" {
		t.Errorf("empty patch %v", v)
	}

	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/mission-type-groups/"+id, `{}`, 400), "name is required")

	if v := e.json(true, http.MethodPut, "/api/v1/mission-type-groups/"+id, `{"id":"ignored","name":"Fire Brigade"}`, 200); v[fieldName] != "Fire Brigade" {
		t.Errorf("put %v", v)
	}

	// Mission types reference an active group.
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/mission-types", `{"name":"Building","group_id":"`+missingID+`"}`, 422), "group_id")

	mt := e.json(true, http.MethodPost, "/api/v1/mission-types", `{"name":"Building","group_id":"`+id+`"}`, 201)
	if mt["group_id"] != id || mt["description"] != "" {
		t.Errorf("mission type %v", mt)
	}

	mtPath := "/api/v1/mission-types/" + testutil.As[string](t, mt["id"])
	if v := e.json(true, http.MethodPatch, mtPath, `{"description":"Fire in a building"}`, 200); v["description"] != "Fire in a building" || v[fieldName] != "Building" {
		t.Errorf("patched mission type %v", v)
	}

	if v := e.json(false, http.MethodGet, mtPath, "", 200); v["description"] != "Fire in a building" {
		t.Errorf("mission type %v", v)
	}

	wantDetail(t, e.json(true, http.MethodPut, mtPath, `{"name":"Building","group_id":"`+id+`"}`, 400), "description is required")

	for _, path := range []string{"/api/v1/logbook-types", "/api/v1/file-types", "/api/v1/scopes"} {
		e.json(false, http.MethodPost, path, `{"name":"Radio"}`, 403)
		v := e.json(true, http.MethodPost, path, `{"name":"Radio"}`, 201)
		e.json(true, http.MethodDelete, path+"/"+testutil.As[string](t, v["id"]), "", 204)
		e.json(false, http.MethodGet, path+"/"+testutil.As[string](t, v["id"]), "", 404)
	}

	// A scope has a type, production unless given; the other catalogs have none.
	scope := e.json(true, http.MethodPost, "/api/v1/scopes", `{"name":"Drill"}`, 201)
	if scope["type"] != scopeProd {
		t.Errorf("default scope type %v", scope)
	}

	// The type is fixed on create: updates may only repeat it.
	scopePath := "/api/v1/scopes/" + testutil.As[string](t, scope["id"])
	wantDetail(t, e.json(true, http.MethodPatch, scopePath, `{"type":"training"}`, 400), "cannot change")
	wantDetail(t, e.json(true, http.MethodPut, scopePath, `{"name":"Drill 2","type":"testing"}`, 400), "cannot change")

	if v := e.json(true, http.MethodPut, scopePath, `{"name":"Drill 2","type":"production"}`, 200); v["type"] != scopeProd || v["name"] != "Drill 2" {
		t.Errorf("PUT repeating the type %v", v)
	}

	if v := e.json(true, http.MethodPut, scopePath, `{"name":"Drill 3"}`, 200); v["type"] != scopeProd {
		t.Errorf("PUT without type changed it %v", v)
	}

	if v := e.json(true, http.MethodPatch, scopePath, `{"type":"production"}`, 200); v["type"] != scopeProd {
		t.Errorf("PATCH repeating the type %v", v)
	}

	if v := e.json(true, http.MethodPost, "/api/v1/scopes", `{"name":"Sandbox","type":"testing"}`, 201); v["type"] != "testing" {
		t.Errorf("created scope type %v", v)
	}

	e.json(true, http.MethodPost, "/api/v1/scopes", `{"name":"Bad","type":"staging"}`, 400)
	e.json(true, http.MethodPatch, scopePath, `{"type":""}`, 400)
	e.json(true, http.MethodPost, "/api/v1/file-types", `{"name":"y","type":"testing"}`, 400)

	if v := e.json(true, http.MethodPost, "/api/v1/file-types", `{"name":"z"}`, 201); v["type"] != nil {
		t.Errorf("file type has a type %v", v)
	}

	e.json(true, http.MethodDelete, "/api/v1/mission-type-groups/"+id, "", 204)
	e.json(false, http.MethodGet, "/api/v1/mission-type-groups/"+id, "", 404)
	e.json(false, http.MethodGet, "/api/v1/mission-type-groups/not-a-uuid", "", 404)
	e.json(false, http.MethodGet, "/api/v1/mission-type-groups?limit=x", "", 400)
}

func TestMissionEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	group := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/mission-type-groups", `{"name":"Fire"}`, 201)["id"])
	mtype := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/mission-types", `{"name":"Building","group_id":"`+group+`"}`, 201)["id"])

	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"x","status":"open"}`, 400), `unknown field "status"`)
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":" "}`, 400), "occurred_event must not be blank")
	e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"x","mission_type":"`+missingID+`"}`, 422)
	e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"x","scope":"`+missingID+`"}`, 422)
	scope := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/scopes", `{"name":"Festival"}`, 201)["id"])
	// Missions are created in the session's scope.
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"x","scope":"`+scope+`"}`, 422), "session's scope")

	festival := e.startSession(false, operatorFunctionID, scope)
	if v := e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"x","scope":"`+scope+`"}`, 201, sessionHeader, festival); v["scope"] != scope {
		t.Errorf("scoped mission %v", v)
	}

	m := e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire on 3rd floor","tags":["b","a"],
		"mission_type":"`+mtype+`","address_city":"Bonn","address_coordinates":{"lat":50.7,"lon":7.1}}`, 201)

	id := testutil.As[string](t, m["id"])
	if m["status"] != "draft" || m["mission_type_group"] != group || m["created_by"] != userSvcBackup ||
		m["address_city"] != "Bonn" || m["callee"] != "" || m["scope"] != nil {
		t.Fatalf("created %v", m)
	}

	if c := testutil.As[map[string]any](t, m["address_coordinates"]); c["lat"] != 50.7 || c["lon"] != 7.1 {
		t.Errorf("coordinates %v", c)
	}

	wantDetail(t, e.json(false, http.MethodPatch, "/api/v1/missions/"+id, `{"tags":["x"]}`, 400), "tags_add")

	m = e.json(false, http.MethodPatch, "/api/v1/missions/"+id, `{"tags_add":["c"],"tags_remove":["a"],"mission_type":null,"address_coordinates":null}`, 200)
	if tags := testutil.As[[]any](t, m["tags"]); len(tags) != 2 || tags[0] != "b" || tags[1] != "c" || m["mission_type"] != nil ||
		m["mission_type_group"] != nil || m["address_coordinates"] != nil {
		t.Errorf("patched %v", m)
	}

	// A mission moves only between scopes of the same type: Global and
	// Festival are production, Drill is training.
	drill := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/scopes", `{"name":"Drill","type":"training"}`, 201)["id"])
	wantDetail(t, e.json(false, http.MethodPatch, "/api/v1/missions/"+id, `{"scope":"`+drill+`"}`, 409), "not to a training one")
	e.json(false, http.MethodPatch, "/api/v1/missions/"+id, `{"scope":"`+missingID+`"}`, 422)

	if v := e.json(false, http.MethodPatch, "/api/v1/missions/"+id, `{"scope":"`+scope+`"}`, 200); v["scope"] != scope {
		t.Errorf("moved to Festival %v", v)
	}

	// Only the Festival session sees it there.

	if v := e.json(false, http.MethodPatch, "/api/v1/missions/"+id, `{"scope":null}`, 200, sessionHeader, festival); v["scope"] != nil {
		t.Errorf("moved back to Global %v", v)
	}

	// PUT accepts the GET representation (read-only fields are ignored).
	wantDetail(t, e.json(false, http.MethodPut, "/api/v1/missions/"+id, `{"occurred_event":"x"}`, 400), "is required")

	m["status"], m["callee"] = "open", "Jane"

	body, _ := json.Marshal(m)
	if v := e.json(false, http.MethodPut, "/api/v1/missions/"+id, string(body), 200); v["status"] != "open" || v["callee"] != "Jane" {
		t.Errorf("put %v", v)
	}

	wantDetail(t, e.json(false, http.MethodPatch, "/api/v1/missions/"+id, `{"status":"draft"}`, 409), "cannot return to draft")
	wantDetail(t, e.json(false, http.MethodDelete, "/api/v1/missions/"+id, "", 409), "only draft missions")

	list := e.json(false, http.MethodGet, "/api/v1/missions?status=open&tag=b&tag=c", "", 200)
	if items := testutil.As[[]any](t, list[entityMissions]); len(items) != 1 {
		t.Errorf("filtered list %v", list)
	}

	e.json(false, http.MethodGet, "/api/v1/missions?status=bogus", "", 400)
	// historic needs missions.history.search, which the admin group holds.
	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/missions?historic=true", "", 403), "missions.history.search")
	e.json(true, http.MethodGet, "/api/v1/missions?historic=true", "", 200)
	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/missions?historic=bogus", "", 400), "historic must be a boolean")

	draft := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Flood"}`, 201)["id"])
	e.json(false, http.MethodDelete, "/api/v1/missions/"+draft, "", 204)
	e.json(false, http.MethodGet, "/api/v1/missions/"+draft, "", 404)

	// Closing freezes the mission.
	e.json(false, http.MethodPatch, "/api/v1/missions/"+id, `{"status":"closed"}`, 200)
	wantDetail(t, e.json(false, http.MethodPatch, "/api/v1/missions/"+id, `{"callee":"x"}`, 409), "mission is closed")
	e.json(false, http.MethodPost, "/api/v1/tasks", `{"mission":"`+id+`","name":"late"}`, 409)
	// Search finds closed missions and validates its parameters.
	res := e.json(false, http.MethodGet, "/api/v1/missions/search?q=3RD+floor&status=closed"+
		"&created_from=2000-01-01T00:00:00Z&sort=city&order=asc&page=1&page_size=10", "", 200)

	found := testutil.As[[]any](t, res[entityMissions])
	if len(found) != 1 || testutil.As[map[string]any](t, found[0])["id"] != id || res["total"] != 1.0 || res["page"] != 1.0 || res["page_size"] != 10.0 {
		t.Errorf("search %v", res)
	}

	res = e.json(false, http.MethodGet, "/api/v1/missions/search?city=bonn&page=2", "", 200)
	if found := testutil.As[[]any](t, res[entityMissions]); len(found) != 0 || res["total"] != 1.0 || res["page_size"] != 50.0 {
		t.Errorf("search past the last page %v", res)
	}

	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/missions/search?created_to=yesterday", "", 400), "created_to must be an RFC 3339 timestamp")
	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/missions/search?page=0", "", 400), "page must be a positive integer")
	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/missions/search?page_size=x", "", 400), "page_size must be a positive integer")
	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/missions/search?sort=bogus", "", 400), "unknown sort")
	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/missions/search?order=up", "", 400), "order must be asc or desc")
	e.json(false, http.MethodGet, "/api/v1/missions/search?status=bogus", "", 400)
	e.json(false, http.MethodGet, "/api/v1/missions/search?type=x", "", 400)
	// A mission closed just now is still listed by default.
	if items := testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/missions?status=closed", "", 200)[entityMissions]); len(items) != 1 {
		t.Errorf("recently closed missions %v", items)
	}
}

// multipartEntry builds a log entry request with one files part per file
// (name -> content).
func multipartEntry(t *testing.T, entry string, files ...[2]string) (string, *bytes.Buffer) {
	t.Helper()

	var buf bytes.Buffer

	w := multipart.NewWriter(&buf)
	if err := w.WriteField("entry", entry); err != nil {
		t.Fatal(err)
	}

	for _, f := range files {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", `form-data; name="files"; filename="`+f[0]+`"`)
		h.Set("Content-Type", "text/plain")

		part, err := w.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}

		_, _ = part.Write([]byte(f[1]))
	}

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	return w.FormDataContentType(), &buf
}

func TestLogbookAndTaskEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	radio := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/logbook-types", `{"name":"Radio"}`, 201)["id"])
	transcript := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/file-types", `{"name":"Transcript"}`, 201)["id"])
	mission := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire"}`, 201)["id"])

	// Entry with files (multipart).
	ct, body := multipartEntry(t, `{"mission":"`+mission+`","type_id":"`+radio+`","text":"Arrived",
		"files":[{"type":"`+transcript+`","content_text":"hello"}]}`, [2]string{"dir/call.txt", "hello"})
	created := expect(t, e.do(false, http.MethodPost, "/api/v1/log-entries", ct, body), 201)
	entry := testutil.As[map[string]any](t, created["entry"])

	files := testutil.As[[]any](t, created["files"])
	if entry["type_id"] != radio || entry["created_by"] != userSvcBackup || entry["revoked_at"] != nil || len(files) != 1 {
		t.Fatalf("created %v", created)
	}

	file := testutil.As[map[string]any](t, files[0])
	if file[fieldName] != "call.txt" || file["media_type"] != "text/plain" || file["size"] != 5.0 || file["entry"] != entry["id"] ||
		file["digest"] != "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" {
		t.Fatalf("file %v", file)
	}

	fileID := testutil.As[string](t, file["id"])

	rec := e.do(false, http.MethodGet, "/api/v1/log-files/"+fileID+"/content", "", nil)
	if rec.Code != 200 || rec.Body.String() != "hello" || rec.Header().Get("Content-Type") != "text/plain" ||
		rec.Header().Get("Content-Disposition") != `attachment; filename=call.txt` || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("content: %d %q %v", rec.Code, rec.Body, rec.Header())
	}

	if rec := e.do(false, http.MethodGet, "/api/v1/log-files/"+fileID+"/content", "", nil, "Range", "bytes=1-2"); rec.Code != 206 || rec.Body.String() != "el" {
		t.Errorf("range: %d %q", rec.Code, rec.Body)
	}

	// Malformed multipart requests.
	ct, body = multipartEntry(t, `{"mission":"`+mission+`","text":"x"}`, [2]string{"a.txt", "a"})
	wantDetail(t, expect(t, e.do(false, http.MethodPost, "/api/v1/log-entries", ct, body), 400), "describes 0 files but 1")
	ct, body = multipartEntry(t, `{"mission":"`+mission+`","text":"x","files":[{"type":"`+transcript+`"}]}`,
		[2]string{"big.txt", strings.Repeat("x", testMaxUpload)})
	expect(t, e.do(false, http.MethodPost, "/api/v1/log-entries", ct, body), 413)
	expect(t, e.do(false, http.MethodPost, "/api/v1/log-entries", "text/plain", strings.NewReader("x")), 415)

	// Free-text entry as JSON.
	free := testutil.As[map[string]any](t, e.json(false, http.MethodPost, "/api/v1/log-entries", `{"mission":"`+mission+`","text":"Note"}`, 201)["entry"])
	if free["type_id"] != nil {
		t.Errorf("free-text entry %v", free)
	}

	e.json(false, http.MethodPost, "/api/v1/log-entries", `{"mission":"`+missingID+`","text":"x"}`, 422)

	// Immutable: no update or delete routes.
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		e.json(true, method, "/api/v1/log-entries/"+testutil.As[string](t, free["id"]), `{}`, 405)
		e.json(true, method, "/api/v1/log-files/"+fileID, `{}`, 405)
	}

	// Pinning is the only change of a file besides its revocation.
	if file["pinned_at"] != nil || file["pinned_by"] != nil {
		t.Errorf("new file pinned %v", file)
	}

	pinned := e.json(false, http.MethodPut, "/api/v1/log-files/"+fileID+"/pin", "", 200)
	if pinned["pinned_by"] != userSvcBackup || !timestampRE.MatchString(testutil.As[string](t, pinned["pinned_at"])) || pinned["digest"] != file["digest"] {
		t.Errorf("pinned %v", pinned)
	}

	if again := e.json(false, http.MethodPut, "/api/v1/log-files/"+fileID+"/pin", "", 200); again["pinned_at"] != pinned["pinned_at"] {
		t.Errorf("pinned again %v, want the first pin kept", again)
	}

	if v := e.json(false, http.MethodGet, "/api/v1/log-files?mission="+mission, "", 200); testutil.As[map[string]any](t, testutil.As[[]any](t, v["log_files"])[0])["pinned_by"] != userSvcBackup {
		t.Errorf("listed %v", v)
	}

	if v := e.json(false, http.MethodDelete, "/api/v1/log-files/"+fileID+"/pin", "", 200); v["pinned_at"] != nil || v["pinned_by"] != nil {
		t.Errorf("unpinned %v", v)
	}

	e.json(false, http.MethodDelete, "/api/v1/log-files/"+fileID+"/pin", "", 200)
	e.json(false, http.MethodPut, "/api/v1/log-files/"+missingID+"/pin", "", 404)
	e.json(false, http.MethodPut, "/api/v1/log-files/"+fileID+"/pin", "", 200)

	// Revoking the entry revokes its file.
	e.json(false, http.MethodPost, "/api/v1/log-entries/"+testutil.As[string](t, entry["id"])+"/revoke", `{}`, 400)

	revoked := e.json(false, http.MethodPost, "/api/v1/log-entries/"+testutil.As[string](t, entry["id"])+"/revoke", `{"reason":"wrong mission"}`, 200)
	if revoked["revoke_reason"] != "wrong mission" || revoked["revoked_by"] != userSvcBackup || !timestampRE.MatchString(testutil.As[string](t, revoked["revoked_at"])) {
		t.Errorf("revoked %v", revoked)
	}

	e.json(false, http.MethodGet, "/api/v1/log-entries/"+testutil.As[string](t, entry["id"]), "", 404)
	e.json(false, http.MethodGet, "/api/v1/log-files/"+fileID, "", 404)
	e.json(false, http.MethodGet, "/api/v1/log-files/"+fileID+"/content", "", 404)

	if v := e.json(false, http.MethodGet, "/api/v1/log-entries?mission="+mission, "", 200); len(testutil.As[[]any](t, v["log_entries"])) != 1 {
		t.Errorf("active entries %v", v)
	}

	if v := e.json(false, http.MethodGet, "/api/v1/log-files?mission="+mission+"&entry="+testutil.As[string](t, entry["id"])+"&include_revoked=true", "", 200); len(testutil.As[[]any](t, v["log_files"])) != 1 {
		t.Errorf("revoked files %v", v)
	}

	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/log-entries", "", 400), "mission is required")

	// Tasks.
	task := e.json(false, http.MethodPost, "/api/v1/tasks", `{"mission":"`+mission+`","name":"Pump","scheduled_at":"2026-11-09T09:00:00+01:00"}`, 201)

	taskID := testutil.As[string](t, task["id"])
	if task["scheduled_at"] != "2026-11-09T08:00:00.000Z" || task["done_at"] != nil || task["done_by"] != "" {
		t.Fatalf("task %v", task)
	}

	e.json(false, http.MethodPost, "/api/v1/tasks", `{"mission":"`+mission+`","name":"x","scheduled_at":"tomorrow"}`, 400)

	if v := e.json(false, http.MethodPost, "/api/v1/tasks/"+taskID+"/done", "", 200); v["done_by"] != userSvcBackup || v["done_at"] == nil {
		t.Errorf("done %v", v)
	}

	if v := e.json(false, http.MethodDelete, "/api/v1/tasks/"+taskID+"/done", "", 200); v["done_at"] != nil || v["done_by"] != "" {
		t.Errorf("undone %v", v)
	}

	if v := e.json(false, http.MethodPost, "/api/v1/tasks/"+taskID+"/archive", "", 200); v["archived_by"] != userSvcBackup {
		t.Errorf("archived %v", v)
	}

	if v := e.json(false, http.MethodPatch, "/api/v1/tasks/"+taskID, `{"scheduled_at":null,"done_by":"ignored"}`, 200); v["scheduled_at"] != nil || v[fieldName] != "Pump" {
		t.Errorf("patched %v", v)
	}

	if v := e.json(false, http.MethodGet, "/api/v1/tasks?mission="+mission, "", 200); len(testutil.As[[]any](t, v["tasks"])) != 1 {
		t.Errorf("tasks %v", v)
	}

	e.json(false, http.MethodDelete, "/api/v1/tasks/"+taskID, "", 405)
	e.json(false, http.MethodPost, "/api/v1/tasks", `{"mission":"`+missingID+`","name":"x"}`, 422)

	// A closed mission freezes its logbook and tasks.
	e.json(false, http.MethodPatch, "/api/v1/missions/"+mission, `{"status":"closed"}`, 200)
	e.json(false, http.MethodPost, "/api/v1/tasks/"+taskID+"/done", "", 409)
	e.json(false, http.MethodPost, "/api/v1/log-entries/"+testutil.As[string](t, free["id"])+"/revoke", `{"reason":"x"}`, 409)
	e.json(false, http.MethodPost, "/api/v1/log-entries", `{"mission":"`+mission+`","text":"late"}`, 409)
}

func TestMissionUnitEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	a := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire"}`, 201)["id"])
	b := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Flood"}`, 201)["id"])

	mu := e.json(false, http.MethodPost, "/api/v1/mission-units", `{"mission":"`+a+`","unit_id":"u1"}`, 201)
	if mu["unit_name"] != unitRTW1 || mu["unit_call_sign"] != unitRK1 || mu["unit_function"] != "83" || mu["released_at"] != nil || mu["released_by"] != "" || mu["mission"] != a {
		t.Fatalf("assigned %v", mu)
	}

	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/mission-units", `{"mission":"`+b+`","unit_id":"u1"}`, 409), `assigned to mission "Fire"`)
	e.json(false, http.MethodPost, "/api/v1/mission-units", `{"mission":"`+b+`","unit_id":"nope"}`, 422)
	e.json(false, http.MethodPost, "/api/v1/mission-units", `{"mission":"`+b+`"}`, 400)
	e.json(false, http.MethodGet, "/api/v1/mission-units", "", 400)
	e.json(false, http.MethodGet, "/api/v1/mission-units?active=maybe", "", 400)

	if v := e.json(false, http.MethodGet, "/api/v1/mission-units?active=true", "", 200); len(testutil.As[[]any](t, v["mission_units"])) != 1 {
		t.Errorf("active %v", v)
	}

	id := testutil.As[string](t, mu["id"])
	if v := e.json(false, http.MethodPost, "/api/v1/mission-units/"+id+"/release", "", 200); v["released_by"] != userSvcBackup || v["released_at"] == nil {
		t.Errorf("released %v", v)
	}

	e.json(false, http.MethodPost, "/api/v1/mission-units/"+id+"/release", "", 409)
	e.json(false, http.MethodPost, "/api/v1/mission-units", `{"mission":"`+b+`","unit_id":"u1"}`, 201)

	if v := e.json(false, http.MethodGet, "/api/v1/mission-units?mission="+a, "", 200); len(testutil.As[[]any](t, v["mission_units"])) != 1 {
		t.Errorf("history %v", v)
	}

	e.json(false, http.MethodGet, "/api/v1/mission-units/"+id, "", 200)
	e.json(false, http.MethodGet, "/api/v1/mission-units/"+missingID, "", 404)

	e.json(false, http.MethodPatch, "/api/v1/missions/"+b, `{"status":"closed"}`, 200)

	if v := e.json(false, http.MethodGet, "/api/v1/mission-units?active=true", "", 200); len(testutil.As[[]any](t, v["mission_units"])) != 0 {
		t.Errorf("closing did not release: %v", v)
	}
}

func TestUnitScopeEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	scope := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/scopes", `{"name":"Festival"}`, 201)["id"])

	e.json(false, http.MethodPut, "/api/v1/unit-scopes/u1", `{"scope":"`+missingID+`"}`, 422)

	v := e.json(false, http.MethodPut, "/api/v1/unit-scopes/u1", `{"scope":"`+scope+`"}`, 200)
	if v["unit_id"] != "u1" || v["scope"] != scope || v["created_by"] != userSvcBackup {
		t.Fatalf("set %v", v)
	}

	e.json(false, http.MethodPut, "/api/v1/unit-scopes/nope", `{"scope":"`+scope+`"}`, 404)
	e.json(false, http.MethodPut, "/api/v1/unit-scopes/u1", `{}`, 400)

	if v := e.json(false, http.MethodGet, "/api/v1/unit-scopes", "", 200); len(testutil.As[[]any](t, v["unit_scopes"])) != 0 {
		t.Errorf("global list %v", v)
	}

	// units.manage sees and moves u1, though it left the Global scope of svc-backup's session.
	if v := e.json(false, http.MethodGet, "/api/v1/unit-scopes?all=true", "", 200); len(testutil.As[[]any](t, v["unit_scopes"])) != 1 {
		t.Errorf("all list %v", v)
	}

	e.json(false, http.MethodGet, "/api/v1/unit-scopes?all=maybe", "", 400)
	e.json(false, http.MethodPut, "/api/v1/unit-scopes/u1", `{"scope":null}`, 204)
	e.json(false, http.MethodPut, "/api/v1/unit-scopes/u1", `{"scope":"`+scope+`"}`, 200)

	festival := e.startSession(false, operatorFunctionID, scope)
	if v := e.json(false, http.MethodGet, "/api/v1/unit-scopes", "", 200, sessionHeader, festival); len(testutil.As[[]any](t, v["unit_scopes"])) != 1 {
		t.Errorf("list %v", v)
	}

	e.json(false, http.MethodPut, "/api/v1/unit-scopes/u1", `{"scope":null}`, 204, sessionHeader, festival)

	if v := e.json(false, http.MethodGet, "/api/v1/unit-scopes", "", 200, sessionHeader, festival); len(testutil.As[[]any](t, v["unit_scopes"])) != 0 {
		t.Errorf("after clearing %v", v)
	}
}
