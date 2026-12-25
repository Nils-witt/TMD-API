package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-kit/replica"
	"nilswitt.dev/tmd-kit/serverkey"

	"nilswitt.dev/tmd-api/internal/config"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/blobfs"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres/pgtest"
)

const (
	cacheServerID = "0196f3a0-0000-7000-8000-00000000c0de"
	testUnitsURL  = "https://units.elw1.example"
)

// newInstance wires what an instance with role adds, without its other
// services. Its background jobs are not started.
func newInstance(t *testing.T, pool *pgxpool.Pool, role config.Role) (*wiring, instanceDeps) {
	t.Helper()

	store, err := prepareDatabase(t.Context(), pool, role)
	if err != nil {
		t.Fatal(err)
	}

	blobs, err := blobfs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = blobs.Close() })

	w := &wiring{
		cfg:     config.Config{Instance: config.Instance{Role: role, KeysDir: filepath.Join(t.TempDir(), "keys"), OfflinePassTTL: time.Hour}},
		log:     slog.New(slog.DiscardHandler),
		pool:    pool,
		replica: store,
		blobs:   blobs,
		start:   func(func(context.Context)) {},
		repos:   newRepositories(pool),
	}

	self, err := w.loadIdentity()
	if err != nil {
		t.Fatal(err)
	}

	var d instanceDeps
	if err := w.addInstance(self, &d); err != nil {
		t.Fatal(err)
	}

	return w, d
}

// TestCloudInstance lets a registered cache in, and nobody else.
func TestCloudInstance(t *testing.T) {
	t.Parallel()

	w, d := newInstance(t, pgtest.NewEmptyPool(t), config.RoleCloud)

	st, err := d.status(t.Context())
	if err != nil || st.Kind != domain.InstanceCloud || st.ServerID == "" || st.Epoch == "" || d.offlinePass == nil {
		t.Fatalf("status %+v (%v)", st, err)
	}

	srv := httptest.NewServer(d.replica)
	t.Cleanup(srv.Close)

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	client, err := replica.NewClient(replica.ClientOptions{
		BaseURL: srv.URL, RemoteID: st.ServerID, ID: cacheServerID, Key: key, AllowHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := client.Status(t.Context()); err == nil {
		t.Error("an unknown instance got the status")
	}

	public, err := serverkey.PublicKeyPEM(key)
	if err != nil {
		t.Fatal(err)
	}

	ctx := domain.WithActor(t.Context(), domain.SystemActor)

	in, err := w.repos.instances.Create(ctx, domain.Instance{
		Name: "ELW 1", Kind: domain.InstanceCache, ServerID: cacheServerID, PublicKey: public,
		APIURL: "https://elw1.example", UnitsURL: testUnitsURL, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	if got, err := client.Status(t.Context()); err != nil || got.Epoch != st.Epoch {
		t.Errorf("a registered instance got %+v, %v", got, err)
	}

	checkDirectory(t, w, srv.URL, st.ServerID)

	digest, _, err := w.blobs.Put(t.Context(), bytes.NewReader([]byte("photo")))
	if err != nil {
		t.Fatal(err)
	}

	f, err := os.Create(filepath.Join(t.TempDir(), "photo"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = f.Close() })

	if err := client.Download(t.Context(), digest, f); err != nil {
		t.Errorf("downloading a file: %v", err)
	}

	if _, err := w.repos.instances.Update(ctx, in.ID, func(in *domain.Instance) error {
		in.Enabled = false
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := client.Status(t.Context()); err == nil {
		t.Error("a disabled instance got the status")
	}
}

// checkDirectory asks for the caches as the units server of the same stack
// does, which shares the API's keys.
func checkDirectory(t *testing.T, w *wiring, url, id string) {
	t.Helper()

	key, err := serverkey.LoadPrivateKey(w.cfg.Instance.KeysDir)
	if err != nil {
		t.Fatal(err)
	}

	own, err := replica.NewClient(replica.ClientOptions{BaseURL: url, RemoteID: id, ID: id, Key: key, AllowHTTP: true})
	if err != nil {
		t.Fatal(err)
	}

	list, err := own.Instances(t.Context())
	if err != nil || len(list) != 1 || list[0].ServerID != cacheServerID || list[0].UnitsURL != testUnitsURL {
		t.Errorf("the caches are %+v, %v", list, err)
	}
}

func TestInstanceWithoutRole(t *testing.T) {
	t.Parallel()

	w, d := newInstance(t, pgtest.NewEmptyPool(t), config.RoleNone)
	if d.status != nil || d.replica != nil || d.offlinePass != nil {
		t.Errorf("an instance without a role serves %+v", d)
	}

	// The key signs the overlay tokens of screens; the server UUID is for the
	// instances of a cloud only.
	if _, err := serverkey.LoadPrivateKey(w.cfg.Instance.KeysDir); err != nil {
		t.Errorf("it has no key: %v", err)
	}
}
