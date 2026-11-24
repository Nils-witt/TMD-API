package rediscluster_test

import (
	"context"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"github.com/nils-witt/universal-go-api/internal/infrastructure/rediscluster"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// newClient starts a throwaway Redis container. The test is skipped with
// -short and when no Docker daemon is available.
func newClient(t *testing.T) *redis.Client {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping Redis container test in -short mode")
	}
	ctx := t.Context()
	var ctr *tcredis.RedisContainer
	var runErr error
	func() {
		defer func() {
			// testcontainers panics when no Docker provider can be found.
			if r := recover(); r != nil {
				t.Skipf("docker not available: %v", r)
			}
		}()
		ctr, runErr = tcredis.Run(ctx, "redis:7-alpine")
	}()
	if runErr != nil {
		if ctr == nil {
			t.Skipf("docker not available: %v", runErr)
		}
		t.Fatal(runErr)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = testcontainers.TerminateContainer(ctr, testcontainers.StopContext(ctx))
	})
	url, err := ctr.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	client, err := rediscluster.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestLeaseExclusiveAndRelease(t *testing.T) {
	t.Parallel()
	client := newClient(t)
	ctx := t.Context()
	a := rediscluster.NewLeaseManager(client, "t1:", "a", 3*time.Second)
	b := rediscluster.NewLeaseManager(client, "t1:", "b", 3*time.Second)

	la, ok, err := a.TryAcquire(ctx, "job")
	if err != nil || !ok {
		t.Fatalf("a acquire = %v, %v", ok, err)
	}
	if _, ok, err := b.TryAcquire(ctx, "job"); err != nil || ok {
		t.Fatalf("b acquired a held lease: %v, %v", ok, err)
	}
	// Renewal keeps the lease past its TTL.
	time.Sleep(4 * time.Second)
	if _, ok, _ := b.TryAcquire(ctx, "job"); ok {
		t.Fatal("lease expired although renewed")
	}
	holders, err := b.LeaseHolders(ctx)
	if err != nil || holders["job"] != "a" {
		t.Fatalf("holders = %v, %v", holders, err)
	}
	if err := la.Release(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-la.Lost():
		t.Fatal("released lease reported lost")
	default:
	}
	lb, ok, err := b.TryAcquire(ctx, "job")
	if err != nil || !ok {
		t.Fatalf("b acquire after release = %v, %v", ok, err)
	}
	// Releasing a again must not drop b's lease.
	if err := la.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if holders, _ := a.LeaseHolders(ctx); holders["job"] != "b" {
		t.Fatalf("holders after stale release = %v", holders)
	}
	_ = lb.Release(ctx)
}

func TestLeaseLostWhenTakenOver(t *testing.T) {
	t.Parallel()
	client := newClient(t)
	ctx := t.Context()
	a := rediscluster.NewLeaseManager(client, "t2:", "a", 3*time.Second)
	la, ok, err := a.TryAcquire(ctx, "job")
	if err != nil || !ok {
		t.Fatalf("acquire = %v, %v", ok, err)
	}
	// Another instance holds the key now (as after a's lease expired).
	if err := client.Set(ctx, "t2:lease:job", "b/x", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-la.Lost():
	case <-time.After(5 * time.Second):
		t.Fatal("lease not reported lost")
	}
	_ = la.Release(ctx)
	if v, _ := client.Get(ctx, "t2:lease:job").Result(); v != "b/x" {
		t.Fatalf("release deleted the other holder's lease: %q", v)
	}
}

func TestRunExclusiveTakeover(t *testing.T) {
	t.Parallel()
	client := newClient(t)
	ctx := t.Context()
	log := discardLogger()
	running := make(chan string, 4)
	start := func(ctx context.Context, id string) {
		m := rediscluster.NewLeaseManager(client, "t3:", id, 2*time.Second)
		go usecase.RunExclusive(ctx, usecase.ExclusiveJob{Leases: m, Name: "job", Retry: 100 * time.Millisecond, Log: log}, func(ctx context.Context) {
			running <- id
			<-ctx.Done()
		})
	}
	ctxA, stopA := context.WithCancel(ctx)
	start(ctxA, "a")
	if got := <-running; got != "a" {
		t.Fatalf("first runner = %s", got)
	}
	start(ctx, "b")
	select {
	case got := <-running:
		t.Fatalf("%s ran while a held the lease", got)
	case <-time.After(time.Second):
	}
	stopA() // a releases its lease: b takes over.
	select {
	case got := <-running:
		if got != "b" {
			t.Fatalf("takeover by %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("b did not take over")
	}
}

func TestRegistry(t *testing.T) {
	t.Parallel()
	client := newClient(t)
	ctx := t.Context()
	r := rediscluster.NewRegistry(client, "t4:", time.Second)
	now := time.Now().UTC().Truncate(time.Millisecond)
	for _, id := range []string{"a", "b"} {
		if err := r.Heartbeat(ctx, usecase.InstanceInfo{ID: id, Version: "v1", StartedAt: now, LastSeen: now}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := r.Instances(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("instances = %+v, %v", got, err)
	}
	time.Sleep(1500 * time.Millisecond)
	if got, err := r.Instances(ctx); err != nil || len(got) != 0 {
		t.Fatalf("instances after ttl = %+v, %v", got, err)
	}
}

func TestWorkflowState(t *testing.T) {
	t.Parallel()
	client := newClient(t)
	ctx := t.Context()
	s := rediscluster.NewWorkflowState(client, "t5:")
	if _, ok, err := s.Cause(ctx, "missions/x"); err != nil || ok {
		t.Fatalf("cause before set = %v, %v", ok, err)
	}
	if err := s.SetCause(ctx, "missions/x", 3, time.Minute); err != nil {
		t.Fatal(err)
	}
	if d, ok, err := s.Cause(ctx, "missions/x"); err != nil || !ok || d != 3 {
		t.Fatalf("cause = %d, %v, %v", d, ok, err)
	}
	if _, ok, err := s.DueChecked(ctx); err != nil || ok {
		t.Fatalf("due checked before set = %v, %v", ok, err)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 6000, time.UTC)
	if err := s.SetDueChecked(ctx, at); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := s.DueChecked(ctx); err != nil || !ok || !got.Equal(at) {
		t.Fatalf("due checked = %v, %v, %v", got, ok, err)
	}
}
