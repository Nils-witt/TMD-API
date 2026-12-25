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

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/testutil"
	"nilswitt.dev/tmd-api/internal/usecase"
)

var t0 = time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)

func unit(id string, code *int, at time.Time) domain.Unit {
	u := domain.Unit{ID: id, Name: "unit " + id, CallSign: "RK " + id, UpdatedAt: at}
	if code != nil {
		u.Status = &domain.UnitStatus{Code: *code, At: at}
	}

	return u
}

// fakeUnitSource serves lists[i] on the i-th connection, followed by the
// events sent on its channel until it is closed.
type fakeUnitSource struct {
	mu      sync.Mutex
	acked   []string
	alarms  []domain.UnitNotification
	lists   [][]domain.Unit
	streams []chan domain.UnitEvent
	conns   int
	opened  chan int
}

type fakeUnitStream struct{ events chan domain.UnitEvent }

func (s fakeUnitStream) Next(ctx context.Context) (domain.UnitEvent, error) {
	select {
	case ev, ok := <-s.events:
		if !ok {
			return domain.UnitEvent{}, io.EOF
		}

		return ev, nil
	case <-ctx.Done():
		return domain.UnitEvent{}, ctx.Err()
	}
}

func (fakeUnitStream) Close() error { return nil }

func (f *fakeUnitSource) Subscribe(context.Context) (usecase.UnitStream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.conns >= len(f.streams) {
		return nil, errors.New("refused")
	}

	return fakeUnitStream{events: f.streams[f.conns]}, nil
}

func (f *fakeUnitSource) List(context.Context) ([]domain.Unit, error) {
	f.mu.Lock()
	i := f.conns
	f.conns++
	f.mu.Unlock()

	f.opened <- i

	return f.lists[i], nil
}

func (f *fakeUnitSource) Acknowledge(_ context.Context, id string, code int) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.acked = append(f.acked, fmt.Sprintf("%s/%d", id, code))

	return nil
}

func (f *fakeUnitSource) SendNotification(_ context.Context, a domain.UnitNotification) (domain.UnitNotification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.alarms = append(f.alarms, a)
	a.ID = "alarm-1"

	return a, nil
}

func (f *fakeUnitSource) PositionsAt(_ context.Context, at time.Time) ([]domain.UnitPositionAt, error) {
	return []domain.UnitPositionAt{{UnitID: "a", Lat: 50.7, Lon: 7.1, At: &at}}, nil
}

func newFakeUnitSource(lists ...[]domain.Unit) *fakeUnitSource {
	f := &fakeUnitSource{lists: lists, opened: make(chan int, len(lists))}
	for range lists {
		f.streams = append(f.streams, make(chan domain.UnitEvent))
	}

	return f
}

// waitFor polls cond, as the feed applies events in its own goroutine.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	testutil.Eventually(t, 5*time.Second, what, cond)
}

func codes(changes []domain.UnitStatusChange) [][2]any {
	out := make([][2]any, len(changes))

	deref := func(p *int) any {
		if p == nil {
			return nil
		}

		return *p
	}
	for i, c := range changes {
		out[i] = [2]any{deref(c.From), deref(c.To)}
	}

	return out
}

func TestUnitFeed(t *testing.T) {
	t.Parallel()

	src := newFakeUnitSource(
		[]domain.Unit{unit("a", new(2), t0), unit("b", nil, t0)},
		// While disconnected: a went to 3, c was created with 6.
		[]domain.Unit{unit("a", new(3), t0.Add(3*time.Minute)), unit("b", new(4), t0.Add(time.Minute)), unit("c", new(6), t0.Add(4*time.Minute))},
	)
	changes := usecase.NewChangeFeed()

	sub := changes.Subscribe()
	defer sub.Close()

	feed := usecase.NewUnitFeed(src, changes, slog.New(slog.DiscardHandler))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	go feed.Run(ctx)

	<-src.opened
	waitFor(t, "connected", feed.Connected)
	// The first list seeds the history with the statuses units have.
	if got := codes(feed.StatusChanges(10)); len(got) != 1 || got[0] != [2]any{nil, 2} {
		t.Fatalf("seed = %v, want [nil 2]", got)
	}

	// The feed is connected a moment before it announces the units.
	select {
	case <-sub.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("the units were not announced")
	}

	if types, _ := sub.Take(); len(types) != 1 || types[0] != usecase.UnitsChangeType {
		t.Errorf("announced %v, want units", types)
	}

	events := src.streams[0]
	events <- domain.UnitEvent{Type: domain.UnitUpdated, ID: "b", Unit: new(unit("b", new(1), t0.Add(time.Minute)))}
	// Same status, another field: no change.
	renamed := unit("b", new(1), t0.Add(2*time.Minute))

	renamed.Name = "renamed"
	events <- domain.UnitEvent{Type: domain.UnitUpdated, ID: "b", Unit: &renamed}
	// Older than what is held (sent before the list was read): skipped.
	events <- domain.UnitEvent{Type: domain.UnitUpdated, ID: "a", Unit: new(unit("a", new(9), t0.Add(-time.Minute)))}

	events <- domain.UnitEvent{Type: domain.UnitDeleted, ID: "a"}

	waitFor(t, "delete", func() bool { return len(feed.Units()) == 1 })

	if got := codes(feed.StatusChanges(10)); len(got) != 2 || got[0] != [2]any{nil, 1} {
		t.Fatalf("after events = %v, want [[nil 1] [nil 2]]", got)
	}

	if u := feed.Units()[0]; u.Name != "renamed" {
		t.Errorf("unit = %+v, want renamed", u)
	}

	// The stream drops: the reconnect diffs the new list against the held one.
	close(events)
	<-src.opened
	waitFor(t, "reconnect", func() bool { return len(feed.Units()) == 3 })

	got := codes(feed.StatusChanges(10))
	// Newest reported first: c (t0+4m) created with 6, a (t0+3m) back at 3,
	// b went from 1 to 4.
	want := [][2]any{{nil, 6}, {nil, 3}, {1, 4}, {nil, 1}, {nil, 2}}
	if len(got) != len(want) {
		t.Fatalf("after reconnect = %v, want %v", got, want)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("after reconnect = %v, want %v", got, want)
		}
	}

	if n := len(feed.StatusChanges(2)); n != 2 {
		t.Errorf("limit 2 returned %d", n)
	}

	if units := feed.Units(); units[0].ID != "a" || units[2].ID != "c" {
		t.Errorf("units not ordered by call sign: %+v", units)
	}

	// No more connections: disconnected until one succeeds.
	close(src.streams[1])
	waitFor(t, "disconnected", func() bool { return !feed.Connected() })
}

func TestUnitFeed_HistoryCap(t *testing.T) {
	t.Parallel()

	src := newFakeUnitSource([]domain.Unit{unit("a", new(1), t0)})
	feed := usecase.NewUnitFeed(src, usecase.NewChangeFeed(), slog.New(slog.DiscardHandler))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	go feed.Run(ctx)

	<-src.opened

	n := usecase.MaxUnitStatusChanges + 10
	for i := 1; i <= n; i++ {
		src.streams[0] <- domain.UnitEvent{Type: domain.UnitUpdated, ID: "a", Unit: new(unit("a", new(i%2+1), t0.Add(time.Duration(i)*time.Second)))}
	}

	last := t0.Add(time.Duration(n) * time.Second)

	waitFor(t, "last event", func() bool {
		c := feed.StatusChanges(1)
		return len(c) == 1 && c[0].At.Equal(last)
	})

	if got := len(feed.StatusChanges(usecase.MaxUnitStatusChanges + 100)); got != usecase.MaxUnitStatusChanges {
		t.Errorf("kept %d changes, want %d", got, usecase.MaxUnitStatusChanges)
	}
}

func TestUnitFeed_Requests(t *testing.T) {
	t.Parallel()

	pending := func(u domain.Unit, c int, at time.Time) domain.Unit {
		u.Requests = append(u.Requests, domain.UnitStatusRequest{Code: c, At: at})
		return u
	}
	acked := t0.Add(time.Hour)
	seeded := unit("a", new(3), t0)
	seeded = pending(seeded, 5, t0)
	seeded.Requests = append(seeded.Requests, domain.UnitStatusRequest{Code: 9, At: t0, AcknowledgedAt: &acked})
	src := newFakeUnitSource([]domain.Unit{seeded})
	feed := usecase.NewUnitFeed(src, usecase.NewChangeFeed(), slog.New(slog.DiscardHandler))

	statusSub := feed.SubscribeStatusChanges()
	defer statusSub.Close()

	// Not connected yet.
	if err := feed.Acknowledge(t.Context(), "a", 5); !errors.Is(err, usecase.ErrUnitsUnavailable) {
		t.Errorf("acknowledge before connecting: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	go feed.Run(ctx)

	<-src.opened
	waitFor(t, "connected", feed.Connected)

	// The seed records the pending 5 (from 3), not the acknowledged 9.
	got := feed.StatusChanges(10)
	if len(got) != 2 || !got[0].Request || *got[0].From != 3 || *got[0].To != 5 || got[1].Request {
		t.Fatalf("seed = %+v, want 3 -> 5 (request) and nil -> 3", got)
	}

	// The 5 again with the same time is no new report; a new 0 is.
	u := pending(seeded, 0, t0.Add(time.Minute))

	u.UpdatedAt = t0.Add(time.Minute)
	src.streams[0] <- domain.UnitEvent{Type: domain.UnitUpdated, ID: "a", Unit: &u}

	c := <-statusSub.C()
	if !c.Request || *c.From != 3 || *c.To != 0 || !c.At.Equal(t0.Add(time.Minute)) {
		t.Errorf("announced %+v, want 3 -> 0 (request)", c)
	}

	if u := feed.Units()[0]; u.Status.Code != 3 || len(u.Requests) != 3 {
		t.Errorf("unit = %+v, want status 3 and 3 requests", u)
	}

	if n := len(feed.StatusChanges(10)); n != 3 {
		t.Errorf("%d changes, want 3", n)
	}

	if err := feed.Acknowledge(t.Context(), "a", 0); err != nil {
		t.Fatal(err)
	}

	if err := feed.Acknowledge(t.Context(), "a", 3); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("acknowledge 3: %v, want ErrNotFound", err)
	}
	// Unknown units are not forwarded to the units server.
	for _, id := range []string{"b", "../../admin"} {
		if err := feed.Acknowledge(t.Context(), id, 5); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("acknowledge unknown %q: %v, want ErrNotFound", id, err)
		}
	}

	src.mu.Lock()
	defer src.mu.Unlock()

	if len(src.acked) != 1 || src.acked[0] != "a/0" {
		t.Errorf("acknowledged %v, want [a/0]", src.acked)
	}
}

func TestUnitFeed_SendNotification(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	src := newFakeUnitSource([]domain.Unit{unit("a", new(3), t0)})
	feed := usecase.NewUnitFeed(src, usecase.NewChangeFeed(), slog.New(slog.DiscardHandler))
	alarm := domain.UnitNotification{
		Kind: domain.UnitNotificationAlarm, UnitID: "a", Coordinates: &domain.Coordinates{Lat: 50.7, Lon: 7.1}, Title: "Fire", At: t0,
	}

	if _, err := feed.SendNotification(t.Context(), alarm); !errors.Is(err, usecase.ErrUnitsUnavailable) {
		t.Errorf("alarm before connecting: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	go feed.Run(ctx)

	<-src.opened
	waitFor(t, "connected", feed.Connected)

	got, err := feed.SendNotification(t.Context(), alarm)
	if err != nil || got.ID != "alarm-1" || got.Title != "Fire" {
		t.Fatalf("alarm = %+v, %v", got, err)
	}
	// Unknown units are not forwarded to the units server.
	for _, id := range []string{"b", "../../admin"} {
		unknown := alarm

		unknown.UnitID = id
		if _, err := feed.SendNotification(t.Context(), unknown); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("alarm unknown %q: %v, want ErrNotFound", id, err)
		}
	}

	src.mu.Lock()
	defer src.mu.Unlock()

	if len(src.alarms) != 1 || src.alarms[0].UnitID != "a" {
		t.Errorf("alarms sent %+v, want one to a", src.alarms)
	}
}

func TestUnitFeed_PositionsAt(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	src := newFakeUnitSource([]domain.Unit{unit("a", new(3), t0)})
	feed := usecase.NewUnitFeed(src, usecase.NewChangeFeed(), slog.New(slog.DiscardHandler))

	if _, err := feed.PositionsAt(t.Context(), t0); !errors.Is(err, usecase.ErrUnitsUnavailable) {
		t.Errorf("positions before connecting: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	go feed.Run(ctx)

	<-src.opened
	waitFor(t, "connected", feed.Connected)

	got, err := feed.PositionsAt(t.Context(), t0)
	if err != nil || len(got) != 1 || got[0].UnitID != "a" || !got[0].At.Equal(t0) {
		t.Errorf("positions = %+v, %v", got, err)
	}
}
