package usecase_test

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// fakeLeases hands out one lease per name; lose makes the holder lose it.
type fakeLeases struct {
	mu       sync.Mutex
	held     map[string]*fakeLease
	released int
}

type fakeLease struct {
	owner *fakeLeases
	name  string
	lost  chan struct{}
}

func (l *fakeLease) Lost() <-chan struct{} { return l.lost }

func (l *fakeLease) Release(context.Context) error {
	l.owner.mu.Lock()
	defer l.owner.mu.Unlock()
	if l.owner.held[l.name] == l {
		delete(l.owner.held, l.name)
	}
	l.owner.released++
	return nil
}

func (f *fakeLeases) TryAcquire(_ context.Context, name string) (usecase.Lease, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.held[name] != nil {
		return nil, false, nil
	}
	l := &fakeLease{owner: f, name: name, lost: make(chan struct{})}
	f.held[name] = l
	return l, true, nil
}

func (f *fakeLeases) LeaseHolders(context.Context) (map[string]string, error) { return nil, nil }

// lose drops the lease name as if it expired and signals its holder.
func (f *fakeLeases) lose(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if l := f.held[name]; l != nil {
		delete(f.held, name)
		close(l.lost)
	}
}

func TestRunExclusive(t *testing.T) {
	t.Parallel()
	leases := &fakeLeases{held: map[string]*fakeLease{}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(t.Context())
	runs := make(chan struct{}, 4)
	stopped := make(chan struct{}, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		usecase.RunExclusive(ctx, usecase.ExclusiveJob{Leases: leases, Name: "job", Retry: 10 * time.Millisecond, Log: log}, func(ctx context.Context) {
			runs <- struct{}{}
			<-ctx.Done()
			stopped <- struct{}{}
		})
	}()

	<-runs
	// Losing the lease stops the job; it runs again once the lease is
	// taken anew.
	leases.lose("job")
	<-stopped
	select {
	case <-runs:
	case <-time.After(time.Second):
		t.Fatal("job not restarted after taking the lease anew")
	}
	cancel()
	<-stopped
	<-done
	leases.mu.Lock()
	defer leases.mu.Unlock()
	if leases.held["job"] != nil || leases.released != 2 {
		t.Fatalf("held %v, released %d", leases.held, leases.released)
	}
}

func TestRunExclusiveWaitsForHolder(t *testing.T) {
	t.Parallel()
	leases := &fakeLeases{held: map[string]*fakeLease{}}
	if _, ok, _ := leases.TryAcquire(t.Context(), "job"); !ok {
		t.Fatal("setup")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	ran := false
	job := usecase.ExclusiveJob{Leases: leases, Name: "job", Retry: 10 * time.Millisecond, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	usecase.RunExclusive(ctx, job, func(context.Context) { ran = true })
	if ran {
		t.Fatal("job ran while another instance held the lease")
	}
}
