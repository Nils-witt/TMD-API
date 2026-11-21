package usecase_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

type fakeChecker struct {
	mu  sync.Mutex
	err error
}

func (f *fakeChecker) Ping(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
}

func (f *fakeChecker) set(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
}

type fakeLive struct {
	connected bool
	since     time.Time
}

func (f fakeLive) ConnectionState() (bool, time.Time) { return f.connected, f.since }

// serviceProbe is a probed service besides the PDF converter.
const serviceProbe = "probe"

func pending(sub *usecase.ChangeSubscription) []string {
	select {
	case <-sub.Ready():
		types, _ := sub.Take()
		return types
	default:
		return nil
	}
}

func TestConnectionMonitor(t *testing.T) {
	t.Parallel()
	changes := usecase.NewChangeFeed()
	sub := changes.Subscribe()
	defer sub.Close()

	m := usecase.NewConnectionMonitor(changes, slog.New(slog.NewTextHandler(io.Discard, nil)))
	tiles, pdf := &fakeChecker{}, &fakeChecker{err: fmt.Errorf("dial: %w", errors.New("connection refused to 10.0.0.5"))}
	m.WatchUnits(fakeLive{connected: true, since: t0}, nil)
	m.Watch(serviceProbe, tiles)
	m.Watch(domain.ServicePDF, pdf)

	got := m.Connections()
	if len(got) != 3 || got[0].Service != domain.ServiceUnits || got[0].State != domain.ConnectionUp || !got[0].Since.Equal(t0) {
		t.Fatalf("before checks: %+v", got)
	}
	if got[1].State != domain.ConnectionPending || got[2].State != domain.ConnectionPending {
		t.Errorf("unchecked services: %+v", got[1:])
	}

	m.CheckAll(context.Background())
	got = m.Connections()
	if got[1].Service != serviceProbe || got[1].State != domain.ConnectionUp || got[1].Error != "" {
		t.Errorf("tiles = %+v", got[1])
	}
	// The reason names no host.
	if got[2].Service != domain.ServicePDF || got[2].State != domain.ConnectionDown || got[2].Error != "unreachable" {
		t.Errorf("pdf = %+v", got[2])
	}
	if types := pending(sub); len(types) != 1 || types[0] != usecase.ConnectionsChangeType {
		t.Errorf("announced %v", types)
	}

	// Unchanged states are not announced again, nor is Since moved.
	since := got[1].Since
	m.CheckAll(context.Background())
	if types := pending(sub); types != nil {
		t.Errorf("announced %v without a change", types)
	}
	if got = m.Connections(); !got[1].Since.Equal(since) {
		t.Errorf("since moved: %v → %v", since, got[1].Since)
	}

	tiles.set(&usecase.ServiceStatusError{Status: 503})
	pdf.set(context.DeadlineExceeded)
	m.CheckAll(context.Background())
	got = m.Connections()
	if got[1].State != domain.ConnectionDown || got[1].Error != "answered 503" {
		t.Errorf("tiles = %+v", got[1])
	}
	// A new reason is a change, too.
	if got[2].Error != "timed out" {
		t.Errorf("pdf = %+v", got[2])
	}
	if types := pending(sub); len(types) != 1 {
		t.Errorf("announced %v", types)
	}
}

// versionChecker is a checked service that tells its version.
type versionChecker struct {
	fakeChecker
	mu      sync.Mutex
	version string
	err     error
}

func (v *versionChecker) Version(context.Context) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.version, v.err
}

func (v *versionChecker) set(version string, err error) {
	v.mu.Lock()
	v.version, v.err = version, err
	v.mu.Unlock()
}

func TestConnectionMonitor_Versions(t *testing.T) {
	t.Parallel()
	changes := usecase.NewChangeFeed()
	sub := changes.Subscribe()
	defer sub.Close()

	m := usecase.NewConnectionMonitor(changes, slog.New(slog.NewTextHandler(io.Discard, nil)))
	units := &versionChecker{version: "v2.0.0"}
	tiles := &versionChecker{version: "v1.0.0"}
	m.WatchUnits(fakeLive{connected: true, since: t0}, units)
	m.Watch(serviceProbe, tiles)
	m.Watch(domain.ServicePDF, &fakeChecker{})

	m.CheckAll(context.Background())
	got := m.Connections()
	if got[0].Version != "v2.0.0" || got[1].Version != "v1.0.0" || got[2].Version != "" {
		t.Fatalf("versions = %+v", got)
	}
	_ = pending(sub)

	// An upgrade is announced.
	tiles.set("v1.1.0", nil)
	m.CheckAll(context.Background())
	if got = m.Connections(); got[1].Version != "v1.1.0" {
		t.Errorf("tiles = %+v", got[1])
	}
	if types := pending(sub); len(types) != 1 || types[0] != usecase.ConnectionsChangeType {
		t.Errorf("announced %v", types)
	}

	// A version that cannot be read keeps the last one, and is no outage.
	tiles.set("", errors.New("404"))
	units.set("", errors.New("404"))
	m.CheckAll(context.Background())
	got = m.Connections()
	if got[0].Version != "v2.0.0" || got[1].Version != "v1.1.0" || got[1].State != domain.ConnectionUp {
		t.Errorf("after failed reads = %+v", got)
	}
	if types := pending(sub); types != nil {
		t.Errorf("announced %v without a change", types)
	}
}

func TestReleaseVersion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ version, commit, want string }{
		{"v1.2.3", "abcdef0123", "v1.2.3"},
		{"dev", "abcdef0123", "abcdef0"},
		{" 8.21.1\n", "", "8.21.1"},
		{"", "", ""},
	} {
		if got := usecase.ReleaseVersion(tc.version, tc.commit); got != tc.want {
			t.Errorf("ReleaseVersion(%q, %q) = %q, want %q", tc.version, tc.commit, got, tc.want)
		}
	}
}

func TestConnectionMonitor_Empty(t *testing.T) {
	t.Parallel()
	m := usecase.NewConnectionMonitor(usecase.NewChangeFeed(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if got := m.Connections(); len(got) != 0 {
		t.Errorf("connections = %+v", got)
	}
	// Without checked services, Run returns at once.
	done := make(chan struct{})
	go func() { m.Run(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not return")
	}
}

func TestUnitFeed_ConnectionState(t *testing.T) {
	t.Parallel()
	src := newFakeUnitSource([]domain.Unit{unit("a", code(2), t0)})
	feed := usecase.NewUnitFeed(src, usecase.NewChangeFeed(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if connected, since := feed.ConnectionState(); connected || since.IsZero() {
		t.Errorf("before Run: %t %v", connected, since)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go feed.Run(ctx)
	waitFor(t, "connected", feed.Connected)
	if connected, since := feed.ConnectionState(); !connected || since.IsZero() {
		t.Errorf("connected: %t %v", connected, since)
	}
}
