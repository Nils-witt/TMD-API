package logoutbus_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/logoutbus"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

func TestEncodeDecode(t *testing.T) {
	t.Parallel()
	l := domain.ProviderLogout{
		ID: "id", Issuer: "https://idp/", Subject: "alice", SID: "s1",
		IssuedAt: time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC), Origin: "api",
	}
	body, err := logoutbus.Encode(l)
	if err != nil {
		t.Fatal(err)
	}
	got, err := logoutbus.Decode(body)
	if err != nil || got != l {
		t.Fatalf("Decode = %+v, %v; want %+v", got, err, l)
	}

	tests := []struct {
		name string
		body string
	}{
		{"not JSON", `nope`},
		{"unknown version", `{"schema_version":2,"id":"x"}`},
		{"no version", `{"id":"x"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := logoutbus.Decode([]byte(tt.body)); err == nil {
				t.Error("decoded")
			}
		})
	}
}

func TestPublishWithoutConnection(t *testing.T) {
	t.Parallel()
	b := logoutbus.New(logoutbus.Options{Exchange: "x", Queue: "q"})
	if err := b.Publish(t.Context(), domain.ProviderLogout{ID: "x"}); !errors.Is(err, usecase.ErrBrokerUnavailable) {
		t.Errorf("err = %v, want usecase.ErrBrokerUnavailable", err)
	}
	if b.Connected() {
		t.Error("connected without Run")
	}
}

// newBroker starts a throwaway RabbitMQ container and returns its URL. The
// test is skipped with -short and when no Docker daemon is available.
func newBroker(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping RabbitMQ container test in -short mode")
	}
	ctx := t.Context()
	var ctr testcontainers.Container
	var runErr error
	func() {
		defer func() {
			// testcontainers panics when no Docker provider can be found.
			if r := recover(); r != nil {
				t.Skipf("docker not available: %v", r)
			}
		}()
		ctr, runErr = testcontainers.Run(ctx, "rabbitmq:4-alpine",
			testcontainers.WithExposedPorts("5672/tcp"),
			testcontainers.WithWaitStrategy(wait.ForListeningPort("5672/tcp").WithStartupTimeout(2*time.Minute)),
		)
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
	endpoint, err := ctr.PortEndpoint(ctx, "5672/tcp", "")
	if err != nil {
		t.Fatal(err)
	}
	return "amqp://guest:guest@" + endpoint + "/"
}

// TestBusFansOutToEveryServiceQueue runs two services' buses on one
// exchange: a logout one publishes reaches both, and a malformed message is
// dropped instead of blocking the queue.
func TestBusFansOutToEveryServiceQueue(t *testing.T) {
	t.Parallel()
	url := newBroker(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	received := map[string]chan domain.ProviderLogout{"api": make(chan domain.ProviderLogout, 4), "tiles": make(chan domain.ProviderLogout, 4)}
	buses := map[string]*logoutbus.Bus{}
	for service, ch := range received {
		b := logoutbus.New(logoutbus.Options{URL: url, Exchange: "oidc.logout", Queue: "oidc.logout." + service, Name: service, Log: log})
		buses[service] = b
		go b.Run(ctx, func(_ context.Context, l domain.ProviderLogout) error {
			if l.ID == "bad" {
				return fmt.Errorf("%w: bad", domain.ErrInvalid)
			}
			ch <- l
			return nil
		})
	}
	waitConnected(t, buses["api"], buses["tiles"])

	bad := domain.ProviderLogout{ID: "bad", Subject: "x", IssuedAt: time.Now(), Origin: "api"}
	if err := buses["api"].Publish(ctx, bad); err != nil {
		t.Fatal(err)
	}
	l := domain.ProviderLogout{ID: "l1", Issuer: "https://idp/", Subject: "alice", IssuedAt: time.Now().UTC().Truncate(time.Second), Origin: "api"}
	if err := buses["api"].Publish(ctx, l); err != nil {
		t.Fatal(err)
	}
	for service, ch := range received {
		select {
		case got := <-ch:
			if got != l {
				t.Errorf("%s received %+v, want %+v", service, got, l)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s received nothing", service)
		}
	}
}

func waitConnected(t *testing.T, buses ...*logoutbus.Bus) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for _, b := range buses {
		for !b.Connected() {
			if time.Now().After(deadline) {
				t.Fatal("bus did not connect")
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}
