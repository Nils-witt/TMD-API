package usecase_test

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// discoveredSource is not found until ready is set; Changed tells the feed.
type discoveredSource struct {
	*fakeUnitSource
	ready    atomic.Bool
	attempts atomic.Int32
	changed  chan struct{}
}

func (s *discoveredSource) Subscribe(ctx context.Context) (usecase.UnitStream, error) {
	s.attempts.Add(1)
	if !s.ready.Load() {
		return nil, usecase.ErrUnitsNotFound
	}
	return s.fakeUnitSource.Subscribe(ctx)
}

func (s *discoveredSource) Changed() <-chan struct{} { return s.changed }

func TestUnitFeed_WakesOnSourceChange(t *testing.T) {
	t.Parallel()
	src := &discoveredSource{
		fakeUnitSource: newFakeUnitSource([]domain.Unit{{ID: "u1", Name: "RTW 1"}}),
		changed:        make(chan struct{}, 1),
	}
	feed := usecase.NewUnitFeed(src, usecase.NewChangeFeed(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go feed.Run(ctx)

	waitFor(t, "a first attempt", func() bool { return src.attempts.Load() >= 1 })
	// Let the feed get into its backoff, then tell it the source is there.
	time.Sleep(20 * time.Millisecond)
	src.ready.Store(true)
	src.changed <- struct{}{}

	select {
	case <-src.opened:
	case <-time.After(700 * time.Millisecond):
		t.Fatal("feed waited out its backoff instead of reconnecting on the change")
	}
	waitFor(t, "the units", func() bool { return len(feed.Units()) == 1 })
}
