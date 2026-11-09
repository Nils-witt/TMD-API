package postgres_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
)

type changeSink struct {
	published chan string
	resync    chan struct{}
}

func (s changeSink) Publish(entityType string) { s.published <- entityType }
func (s changeSink) Resync()                   { s.resync <- struct{}{} }

func TestListenChanges(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	sink := changeSink{published: make(chan string, 8), resync: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		postgres.ListenChanges(ctx, pool, sink, slog.New(slog.NewTextHandler(io.Discard, nil)))
		close(done)
	}()
	t.Cleanup(func() { cancel(); <-done })

	// Until the LISTEN ran, writes are not announced: retry until one is.
	styles := postgres.NewMapStyleRepository(pool)
	deadline := time.After(10 * time.Second)
	for i := 0; ; i++ {
		if _, err := styles.Create(asActor(t, "alice"), domain.MapStyle{Name: "s" + string(rune('a'+i)), URL: "https://example.com/style.json"}); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-sink.published:
			if got != "map_styles" {
				t.Fatalf("published %q, want map_styles", got)
			}
			return
		case <-time.After(200 * time.Millisecond):
		case <-deadline:
			t.Fatal("no change announced")
		}
	}
}
