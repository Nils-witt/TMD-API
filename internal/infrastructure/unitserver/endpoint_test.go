package unitserver_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"nilswitt.dev/tmd-api/internal/infrastructure/unitserver"
)

func TestClient_Unconfigured(t *testing.T) {
	t.Parallel()

	c := unitserver.NewUnconfigured()
	if c.Configured() || c.Endpoint() != "" {
		t.Fatal("new client is configured")
	}

	if _, err := c.List(t.Context()); !errors.Is(err, unitserver.ErrNotConfigured) {
		t.Errorf("list: %v, want ErrNotConfigured", err)
	}

	if _, err := c.Subscribe(t.Context()); !errors.Is(err, unitserver.ErrNotConfigured) {
		t.Errorf("subscribe: %v, want ErrNotConfigured", err)
	}

	if err := c.Acknowledge(t.Context(), "01900000-0000-7000-8000-000000000001", 5); !errors.Is(err, unitserver.ErrNotConfigured) {
		t.Errorf("acknowledge: %v, want ErrNotConfigured", err)
	}

	if _, err := c.Version(t.Context()); !errors.Is(err, unitserver.ErrNotConfigured) {
		t.Errorf("version: %v, want ErrNotConfigured", err)
	}

	if err := c.SetEndpoint("ftp://units", token); err == nil {
		t.Error("ftp URL accepted")
	}
}

func TestClient_SetEndpoint(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	c := unitserver.NewUnconfigured()

	var (
		mu       sync.Mutex
		rejected []string
	)

	c.OnUnauthorized(func(tok string) {
		mu.Lock()
		defer mu.Unlock()

		rejected = append(rejected, tok)
	})

	if err := c.SetEndpoint(srv.URL+"/", "old"); err != nil {
		t.Fatal(err)
	}

	select {
	case <-c.Changed():
	default:
		t.Error("no change signalled")
	}

	if c.Endpoint() != srv.URL {
		t.Errorf("endpoint = %q, want %q", c.Endpoint(), srv.URL)
	}

	if _, err := c.List(t.Context()); err == nil {
		t.Fatal("list with the wrong token succeeded")
	}

	mu.Lock()
	if len(rejected) != 1 || rejected[0] != "old" {
		t.Errorf("rejected = %q, want [old]", rejected)
	}
	mu.Unlock()

	if err := c.SetEndpoint(srv.URL, token); err != nil {
		t.Fatal(err)
	}

	if _, err := c.List(t.Context()); err != nil {
		t.Fatalf("list after the new token: %v", err)
	}
	// Setting the same endpoint again changes nothing.
	<-c.Changed()

	if err := c.SetEndpoint(srv.URL, token); err != nil {
		t.Fatal(err)
	}

	select {
	case <-c.Changed():
		t.Error("change signalled for the same endpoint")
	default:
	}
}

func TestClient_SetEndpointClosesStreams(t *testing.T) {
	t.Parallel()
	srv := newHoldingServer(t)

	c, err := unitserver.New(srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}

	stream, err := c.Subscribe(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = stream.Close() }()

	done := make(chan error, 1)

	go func() {
		_, err := stream.Next(t.Context())
		done <- err
	}()

	if err := c.SetEndpoint(srv.URL, "renewed"); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-done:
		if err == nil {
			t.Error("stream read succeeded after the endpoint changed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stream not closed when the endpoint changed")
	}
}
