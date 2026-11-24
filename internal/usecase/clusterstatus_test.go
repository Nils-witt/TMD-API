package usecase_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// fakeRegistry records heartbeats and answers Instances with instances.
type fakeRegistry struct {
	mu         sync.Mutex
	beats      []usecase.InstanceInfo
	instances  []usecase.InstanceInfo
	err        error
	heartbeats chan struct{}
}

func (f *fakeRegistry) Heartbeat(_ context.Context, info usecase.InstanceInfo) error {
	f.mu.Lock()
	f.beats = append(f.beats, info)
	f.mu.Unlock()
	if f.heartbeats != nil {
		f.heartbeats <- struct{}{}
	}
	return f.err
}

func (f *fakeRegistry) Instances(context.Context) ([]usecase.InstanceInfo, error) {
	return f.instances, f.err
}

// holderLeases is a LeaseManager reporting fixed holders.
type holderLeases struct {
	fakeLeases
	holders map[string]string
	err     error
}

func (h *holderLeases) LeaseHolders(context.Context) (map[string]string, error) {
	return h.holders, h.err
}

func TestClusterStatus(t *testing.T) {
	t.Parallel()
	reg := &fakeRegistry{instances: []usecase.InstanceInfo{{ID: "b"}, {ID: "a"}}}
	leases := &holderLeases{holders: map[string]string{usecase.LeaseWorkflowEngine: "a"}}
	st, err := usecase.NewClusterService("a", reg, leases).Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.Self != "a" || len(st.Instances) != 2 || st.Instances[0].ID != "a" || st.Instances[1].ID != "b" {
		t.Errorf("status %+v", st)
	}
	if st.Leases[usecase.LeaseWorkflowEngine] != "a" {
		t.Errorf("leases %v", st.Leases)
	}
}

func TestClusterStatus_EmptyAndErrors(t *testing.T) {
	t.Parallel()
	st, err := usecase.NewClusterService("a", &fakeRegistry{}, &holderLeases{}).Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Empty, not null, in JSON.
	if st.Instances == nil || st.Leases == nil {
		t.Errorf("status %+v", st)
	}
	boom := errors.New("redis down")
	if _, err := usecase.NewClusterService("a", &fakeRegistry{err: boom}, &holderLeases{}).Status(t.Context()); !errors.Is(err, boom) {
		t.Errorf("registry error: %v", err)
	}
	if _, err := usecase.NewClusterService("a", &fakeRegistry{}, &holderLeases{err: boom}).Status(t.Context()); !errors.Is(err, boom) {
		t.Errorf("lease error: %v", err)
	}
}

func TestRunHeartbeat(t *testing.T) {
	t.Parallel()
	reg := &fakeRegistry{heartbeats: make(chan struct{}), err: errors.New("redis down")}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.FixedZone("CET", 3600))
	go func() {
		defer close(done)
		usecase.RunHeartbeat(ctx, usecase.Heartbeat{
			Registry: reg, Info: usecase.InstanceInfo{ID: "a"}, Interval: time.Millisecond,
			Now: func() time.Time { return at }, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
	}()
	// Failing heartbeats are retried on the next tick.
	for range 3 {
		select {
		case <-reg.heartbeats:
		case <-time.After(5 * time.Second):
			t.Fatal("no heartbeat")
		}
	}
	cancel()
	go func() {
		for range reg.heartbeats { //nolint:revive // drain a last heartbeat racing the cancel
		}
	}()
	<-done
	close(reg.heartbeats)
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if b := reg.beats[0]; b.ID != "a" || !b.LastSeen.Equal(at) || b.LastSeen.Location() != time.UTC {
		t.Errorf("heartbeat %+v", b)
	}
}
