package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-kit/oidcauth"
	"nilswitt.dev/tmd-kit/oidcauth/oidctest"
	"nilswitt.dev/tmd-kit/replica"
	"nilswitt.dev/tmd-kit/serverkey"

	"nilswitt.dev/tmd-api/internal/config"
	httpdelivery "nilswitt.dev/tmd-api/internal/delivery/http"
	"nilswitt.dev/tmd-api/internal/delivery/http/problem"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/blobfs"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres/pgtest"
	"nilswitt.dev/tmd-api/internal/testutil"
	"nilswitt.dev/tmd-api/internal/usecase"
)

const (
	clientID   = "spa"
	adminGroup = "admins"
	username   = "alice"
)

// cloudInstance is a running cloud, as far as a cache sees it.
type cloudInstance struct {
	w      *wiring
	d      instanceDeps
	self   identity
	source *replica.Source
	url    string
}

func startCloud(t *testing.T) cloudInstance {
	t.Helper()

	w, d := newInstance(t, pgtest.NewEmptyPool(t), config.RoleCloud)

	self, err := w.loadIdentity()
	if err != nil {
		t.Fatal(err)
	}

	source, err := replica.NewSource(w.replica, replica.SourceOptions{Key: self.key})
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.Handle(httpdelivery.ReplicaPath+"/", http.StripPrefix(httpdelivery.ReplicaPath, d.replica))

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	return cloudInstance{w: w, d: d, self: self, source: source, url: srv.URL}
}

// publish puts what was written so far into the log.
func (c cloudInstance) publish(t *testing.T) {
	t.Helper()

	if err := c.source.Sequence(t.Context()); err != nil {
		t.Fatal(err)
	}

	if err := c.source.Maintain(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (c cloudInstance) exec(t *testing.T, sql string, args ...any) {
	t.Helper()

	err := pgx.BeginFunc(t.Context(), c.w.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), `SELECT set_config('app.actor', 'system', true)`)
		if err == nil {
			_, err = tx.Exec(t.Context(), sql, args...)
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (c cloudInstance) pass(t *testing.T) string {
	t.Helper()

	raw, _, err := c.d.offlinePass.Issue(&oidcauth.Principal{
		Issuer: "https://idp.example", Subject: "sub-alice", Username: username, Groups: []string{adminGroup},
	})
	if err != nil {
		t.Fatal(err)
	}

	return raw
}

// startCache runs a cache of cloud as main does, registered there, and
// returns its router.
func startCache(t *testing.T, cloud cloudInstance, pool *pgxpool.Pool) http.Handler {
	t.Helper()

	dir := t.TempDir()

	public, err := serverkey.PublicKeyPEM(cloud.self.key)
	if err != nil {
		t.Fatal(err)
	}

	keyFile := filepath.Join(dir, "cloud.pub")
	if err := os.WriteFile(keyFile, []byte(public), 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := prepareDatabase(t.Context(), pool, config.RoleCache)
	if err != nil {
		t.Fatal(err)
	}

	blobs, err := blobfs.New(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}

	provider := oidctest.New(t, clientID)

	verifier, err := oidcauth.New(t.Context(), oidcauth.Options{Issuer: provider.Issuer(), Audience: clientID})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))

	var jobs sync.WaitGroup

	t.Cleanup(func() {
		cancel()
		jobs.Wait()

		_ = blobs.Close()
	})

	cfg := config.Config{
		Authz:   config.Authz{AdminGroup: adminGroup},
		Reports: config.Reports{Location: time.UTC},
		Logout:  config.Logout{Retention: time.Hour},
		Instance: config.Instance{
			Role: config.RoleCache, KeysDir: filepath.Join(dir, "keys"), AllowHTTP: true,
			Cloud: config.Cloud{URL: cloud.url, ServerID: cloud.self.id, PublicKeyFile: keyFile},
		},
	}

	w := &wiring{cfg: cfg, log: slog.New(slog.DiscardHandler), pool: pool}

	self, err := w.loadIdentity()
	if err != nil {
		t.Fatal(err)
	}

	register(t, cloud, self)

	a, err := buildCache(infra{
		cfg: cfg, log: w.log, verifier: verifier, pool: pool, replica: store, blobs: blobs,
		start: func(job func(context.Context)) { jobs.Go(func() { job(ctx) }) },
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(a.endStreams)

	return a.router
}

func register(t *testing.T, cloud cloudInstance, self identity) {
	t.Helper()

	public, err := serverkey.PublicKeyPEM(self.key)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := cloud.w.repos.instances.Create(domain.WithActor(t.Context(), domain.SystemActor), domain.Instance{
		Name: "ELW 1", Kind: domain.InstanceCache, ServerID: self.id, PublicKey: public,
		APIURL: "https://elw1.example", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
}

// TestCache runs a cache next to a cloud: it gets the data and files, lets
// the holder of an offline pass work with them, and changes nothing.
func TestCache(t *testing.T) {
	t.Parallel()

	cloud := startCloud(t)
	cloud.exec(t, `INSERT INTO users (directory_id, username, email, name, disabled) VALUES ('sub-alice', $1, '', 'Alice', false)`, username)

	digest, size, err := cloud.w.blobs.Put(t.Context(), bytes.NewReader([]byte("photo")))
	if err != nil {
		t.Fatal(err)
	}

	router := startCache(t, cloud, pgtest.NewEmptyPool(t))
	pass := cloud.pass(t)
	session := ""

	do := func(method, path, body string) (int, map[string]any) {
		t.Helper()

		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+pass)
		req.Header.Set("Content-Type", "application/json")

		if session != "" {
			req.Header.Set("X-Session-ID", session)
		}

		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		var v map[string]any

		_ = json.Unmarshal(rec.Body.Bytes(), &v)

		return rec.Code, v
	}

	if code, _ := do(http.MethodGet, "/api/v1/whoami", ""); code != http.StatusUnauthorized {
		t.Errorf("before the first sync: got %d, want the unknown user refused", code)
	}

	const fileID = "0196f3a0-0000-7000-8000-00000000f11e"

	cloud.exec(t, `WITH m AS (INSERT INTO missions (occurred_event, status, tags) VALUES ('Fire', 'open', '{}') RETURNING id),
  e AS (INSERT INTO log_entries (mission, text) SELECT id, 'photo' FROM m RETURNING id, mission),
  f AS (INSERT INTO file_types (name) VALUES ('Photo') RETURNING id)
INSERT INTO log_files (id, mission, entry, name, type, media_type, size, digest)
SELECT $1::uuid, e.mission, e.id, 'photo.jpg', f.id, 'image/jpeg', $2, $3 FROM e, f`, fileID, size, digest)
	cloud.publish(t)
	eventually(t, "the user arrives", func() bool {
		code, _ := do(http.MethodGet, "/api/v1/whoami", "")
		return code == http.StatusOK
	})

	code, v := do(http.MethodPost, "/api/v1/sessions", `{"function":"`+domain.AllPermissionsFunctionID+`"}`)
	if code != http.StatusCreated {
		t.Fatalf("starting a session: got %d %v", code, v)
	}

	session = testutil.As[string](t, testutil.As[map[string]any](t, v["session"])["id"])

	code, v = do(http.MethodGet, "/api/v1/missions", "")
	if missions, _ := v["missions"].([]any); code != http.StatusOK || len(missions) != 1 {
		t.Errorf("missions: got %d %v", code, v)
	}

	for _, tt := range []struct {
		method, path string
		code         int
		typ          string
	}{
		{http.MethodPost, "/api/v1/missions", http.StatusForbidden, problem.TypeReadOnlyInstance},
		{http.MethodPost, "/api/v1/mcp", http.StatusForbidden, problem.TypeReadOnlyInstance},
		{http.MethodPost, "/api/tokens", http.StatusForbidden, problem.TypeReadOnlyInstance},
		{http.MethodPost, "/auth/offline-pass", http.StatusForbidden, problem.TypeReadOnlyInstance},
		{http.MethodPost, "/auth/backchannel-logout", http.StatusForbidden, problem.TypeReadOnlyInstance},
		{http.MethodGet, "/api/v1/patients", http.StatusNotFound, problem.TypeNotReplicated},
		{http.MethodGet, "/api/v1/workflows", http.StatusNotFound, problem.TypeNotReplicated},
	} {
		if code, v := do(tt.method, tt.path, "{}"); code != tt.code || v["type"] != tt.typ {
			t.Errorf("%s %s: got %d %v", tt.method, tt.path, code, v)
		}
	}

	if code, v := do(http.MethodGet, "/api/instance", ""); code != http.StatusOK || v["kind"] != "cache" || v["synced_at"] == nil {
		t.Errorf("status: got %d %v", code, v)
	}

	// The next check for missing files is an hour away: the announced change
	// must start it.
	eventually(t, "the file arrives", func() bool {
		code, _ := do(http.MethodGet, "/api/v1/log-files/"+fileID+"/content", "")
		return code == http.StatusOK
	})

	testCacheScreen(t, do, router)

	// A disabled user is locked out as soon as the cache knows.
	cloud.exec(t, `UPDATE users SET disabled = true WHERE username = $1`, username)
	cloud.publish(t)
	eventually(t, "the disabled user is refused", func() bool {
		code, _ := do(http.MethodGet, "/api/v1/missions", "")
		return code == http.StatusUnauthorized
	})
}

// testCacheScreen links a screen at the cache: screens are its own, their
// patients are not there.
func testCacheScreen(t *testing.T, do func(method, path, body string) (int, map[string]any), router http.Handler) {
	t.Helper()

	code, screen := do(http.MethodPost, "/api/v1/screens/register", "")
	if code != http.StatusCreated {
		t.Fatalf("registering a screen: got %d %v", code, screen)
	}

	link := "/api/v1/screens/" + testutil.As[string](t, screen["id"]) + "/link"
	until := `{"expires_at":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"`

	if code, v := do(http.MethodPost, link, until+`,"patients":true}`); code != http.StatusBadRequest {
		t.Errorf("a screen with patients at a cache: got %d %v", code, v)
	}

	if code, v := do(http.MethodPost, link, until+`}`); code != http.StatusOK {
		t.Fatalf("linking a screen: got %d %v", code, v)
	}

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/missions", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+testutil.As[string](t, screen["credential"]))

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Fire") {
		t.Errorf("the screen's missions: got %d %s", rec.Code, rec.Body)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()

	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}

	t.Fatalf("timed out: %s", what)
}

// TestRemotes asks the configured cloud first, then the other caches that
// may be asked.
func TestRemotes(t *testing.T) {
	t.Parallel()

	cloud := startCloud(t)

	public, err := serverkey.PublicKeyPEM(cloud.self.key)
	if err != nil {
		t.Fatal(err)
	}

	const ownID = "0196f3a0-0000-7000-8000-000000000001"

	for i, in := range []domain.Instance{
		{Name: "self", Kind: domain.InstanceCache, ServerID: ownID, APIURL: "https://self.example", Enabled: true},
		{Name: "peer", Kind: domain.InstanceCache, ServerID: "0196f3a0-0000-7000-8000-000000000002", APIURL: "https://peer.example", Enabled: true},
		{Name: "disabled", Kind: domain.InstanceCache, ServerID: "0196f3a0-0000-7000-8000-000000000003", APIURL: "https://off.example"},
		{Name: "plain http", Kind: domain.InstanceCache, ServerID: "0196f3a0-0000-7000-8000-000000000004", APIURL: "http://plain.example", Enabled: true},
		{Name: "another cloud", Kind: domain.InstanceCloud, ServerID: "0196f3a0-0000-7000-8000-000000000005", APIURL: "https://cloud.example", Enabled: true},
	} {
		in.PublicKey = public
		if _, err := cloud.w.repos.instances.Create(domain.WithActor(t.Context(), domain.SystemActor), in); err != nil {
			t.Fatalf("instance %d: %v", i, err)
		}
	}

	r := remotes{
		self:      identity{id: ownID, key: cloud.self.key},
		cfg:       config.Instance{Cloud: config.Cloud{URL: "https://api.example", ServerID: cloud.self.id}},
		instances: usecase.NewInstanceService(cloud.w.repos.instances),
	}

	list, err := r.list(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, 0, len(list))
	for _, remote := range list {
		names = append(names, remote.name)
	}

	if want := []string{"cloud", "peer"}; !slices.Equal(names, want) {
		t.Errorf("asks %v, want %v", names, want)
	}
}
