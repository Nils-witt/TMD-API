package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/testutil"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

type fakeBackupSource struct {
	jobs    []domain.BackupJob
	err     error
	version string
}

func (f fakeBackupSource) Status(context.Context) ([]domain.BackupJob, error) { return f.jobs, f.err }

func (f fakeBackupSource) Version(context.Context) (string, error) {
	if f.version == "" {
		return "", errors.New("no version")
	}

	return f.version, nil
}

// fakeBackupServers are the go-backup-tool instances fakeBackupClient
// reaches; any other URL is unreachable.
var fakeBackupServers = map[string]fakeBackupSource{
	"https://nas.example.org": {version: "v0.9.2", jobs: []domain.BackupJob{
		{Name: "files", State: "ok", Targets: []domain.BackupTarget{{Server: "nas", Bucket: "f", Kind: "local", State: "ok"}}},
		{Name: "other", State: stateFailed},
		{Name: "db", State: stateFailed, Targets: []domain.BackupTarget{{Server: "nas", Bucket: "d", Kind: "local", State: stateFailed, Error: "disk full"}}},
	}},
}

func fakeBackupClient(url, token string) (usecase.BackupStatusSource, error) {
	if token != "secret-token" {
		return fakeBackupSource{err: errors.New("go-backup-tool answered 401")}, nil
	}

	if src, ok := fakeBackupServers[url]; ok {
		return src, nil
	}

	return fakeBackupSource{err: errors.New("dial tcp: refused")}, nil
}

func TestBackupStatus_Disabled(t *testing.T) {
	t.Parallel()

	env := newEnv(t)
	if rec := getAs(env, "/api/v1/backup-status"); rec.Code != 200 ||
		rec.Body.String() != `{"enabled":false,"checked_at":null,"instances":[]}` {
		t.Errorf("status = %d %s", rec.Code, rec.Body)
	}

	e := newEntityEnv(t)
	if v := e.json(false, http.MethodGet, "/api/v1/backup-status", "", 200); v["enabled"] != false {
		t.Errorf("no instance: %v", v)
	}
}

func TestBackupInstances(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	const nas = `{"name":"NAS","url":"https://nas.example.org/","token":"secret-token","jobs":["db"," files ","db","","missing"]}`
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/backup-instances", nas, 403), "needs permission")
	e.json(false, http.MethodGet, "/api/v1/backup-instances", "", 403)
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/backup-instances", `{"name":"x","url":"http://nas.example.org","token":"t"}`, 400), "https")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/backup-instances", `{"name":"x","url":"https://u:p@nas.example.org","token":"t"}`, 400), "https")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/backup-instances", `{"name":"x","url":"https://nas.example.org"}`, 400), "token is required")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/backup-instances", `{"name":"x","url":"https://nas.example.org","token":" "}`, 400), "token is required")

	created := e.json(true, http.MethodPost, "/api/v1/backup-instances", nas, 201)

	id, _ := created["id"].(string)
	if created["url"] != "https://nas.example.org" || created["has_token"] != true || created["token"] != nil {
		t.Fatalf("created %v", created)
	}

	if jobs, _ := json.Marshal(created["jobs"]); string(jobs) != `["db","files","missing"]` {
		t.Errorf("jobs = %s", jobs)
	}

	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/backup-instances", `{"name":"nas","url":"https://a.example","token":"t"}`, 409), "already exists")
	local := e.json(true, http.MethodPost, "/api/v1/backup-instances", `{"name":"Local","url":"http://localhost:8090","token":"wrong"}`, 201)
	localID, _ := local["id"].(string)

	// Every instance is read; one that fails does not hide the others.
	rec := e.do(false, http.MethodGet, "/api/v1/backup-status", "", nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "401") || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("status = %d %s", rec.Code, rec.Body)
	}

	var got struct {
		Enabled   bool    `json:"enabled"`
		CheckedAt *string `json:"checked_at"`
		Instances []struct {
			ID      string  `json:"id"`
			Name    string  `json:"name"`
			Error   string  `json:"error"`
			Version *string `json:"version"`
			Jobs    []struct {
				Name    string  `json:"name"`
				LastEnd *string `json:"last_end"`
				Targets []struct {
					Error string `json:"error"`
				} `json:"targets"`
			} `json:"jobs"`
		} `json:"instances"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}

	if !got.Enabled || got.CheckedAt == nil || len(got.Instances) != 2 {
		t.Fatalf("status = %s", rec.Body)
	}

	l, n := got.Instances[0], got.Instances[1]
	if l.ID != localID || l.Error != usecase.ErrBackupUnavailable.Error() || len(l.Jobs) != 0 || l.Version != nil {
		t.Errorf("local = %+v", l)
	}

	if n.ID != id || n.Error != "" || n.Version == nil || *n.Version != "v0.9.2" || len(n.Jobs) != 2 || n.Jobs[0].Name != "db" || n.Jobs[1].Name != "files" ||
		n.Jobs[0].LastEnd != nil || n.Jobs[0].Targets[0].Error != "disk full" {
		t.Errorf("nas = %+v", n)
	}

	// A patch without a token keeps it; with one it replaces it.
	if v := e.json(true, http.MethodPatch, "/api/v1/backup-instances/"+localID, `{"jobs":[]}`, 200); v["has_token"] != true {
		t.Errorf("patched %v", v)
	}

	e.json(true, http.MethodPatch, "/api/v1/backup-instances/"+localID, `{"url":"https://nas.example.org","token":"secret-token"}`, 200)

	if v := e.json(false, http.MethodGet, "/api/v1/backup-status", "", 200); strings.Contains(mustJSON(t, v), "unavailable") {
		t.Errorf("after token change %v", v)
	}

	wantDetail(t, e.json(true, http.MethodPatch, "/api/v1/backup-instances/"+localID, `{"token":""}`, 400), "token is required")

	// The tokens never reach the audit log.
	for _, iid := range []string{id, localID} {
		entries, err := e.audit.List(t.Context(), domain.AuditFilter{EntityType: "backup_instances", EntityID: iid, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}

		if len(entries) == 0 || strings.Contains(mustJSON(t, entries), "token") {
			t.Errorf("audit of %s: %v", iid, entries)
		}
	}

	e.json(false, http.MethodDelete, "/api/v1/backup-instances/"+localID, "", 403)
	e.json(true, http.MethodDelete, "/api/v1/backup-instances/"+localID, "", 204)
	e.json(true, http.MethodGet, "/api/v1/backup-instances/"+localID, "", 404)

	if list := testutil.As[[]any](t, e.json(true, http.MethodGet, "/api/v1/backup-instances", "", 200)["backup_instances"]); len(list) != 1 {
		t.Errorf("list %v", list)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()

	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

// getAs sends a GET as the svc-backup client certificate in its session,
// with the header name/value pairs headers.
func getAs(env testEnv, target string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
	req.Header.Set(proxyHeader, "CN=svc-backup,O=Example")
	req.Header.Set(sessionHeader, svcSession(env))

	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}

	rec := httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)

	return rec
}
