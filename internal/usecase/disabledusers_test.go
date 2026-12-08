package usecase_test

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/testutil"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// fakeOutbox holds events in memory, matching them by user and time as the
// table does.
type fakeOutbox struct {
	mu      sync.Mutex
	events  []domain.DisabledUserEvent
	err     error
	revoked int
}

func (o *fakeOutbox) Pending(context.Context) ([]domain.DisabledUserEvent, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	return slices.Clone(o.events), o.err
}

func (o *fakeOutbox) MarkRevoked(_ context.Context, e domain.DisabledUserEvent) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	o.revoked++

	for i, p := range o.events {
		if p.DirectoryID == e.DirectoryID && p.At.Equal(e.At) {
			o.events[i].Revoked = true
		}
	}

	return nil
}

func (o *fakeOutbox) Delete(_ context.Context, e domain.DisabledUserEvent) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	o.events = slices.DeleteFunc(o.events, func(p domain.DisabledUserEvent) bool {
		return p.DirectoryID == e.DirectoryID && p.At.Equal(e.At)
	})

	return nil
}

func (o *fakeOutbox) pending() []domain.DisabledUserEvent {
	o.mu.Lock()
	defer o.mu.Unlock()

	return slices.Clone(o.events)
}

// fakeRevoker records the owners whose tokens it revoked, failing for those
// in fail.
type fakeRevoker struct {
	mu   sync.Mutex
	got  []string
	fail map[string]bool
}

func (r *fakeRevoker) RevokeOwner(_ context.Context, owner string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.fail[owner] {
		return 0, errDown
	}

	r.got = append(r.got, owner)

	return 1, nil
}

func (r *fakeRevoker) owners() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.got)
}

// fakeBus records the subjects it published, while up.
type fakeBus struct {
	mu   sync.Mutex
	down bool
	err  error
	got  []string
}

func (b *fakeBus) Connected() bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	return !b.down
}

func (b *fakeBus) PublishUserDisabled(_ context.Context, sub string, _ time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.err != nil {
		return b.err
	}

	b.got = append(b.got, sub)

	return nil
}

func (b *fakeBus) subs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return slices.Clone(b.got)
}

var disabledAt = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func disabledEvents(subs ...string) []domain.DisabledUserEvent {
	out := make([]domain.DisabledUserEvent, 0, len(subs))
	for i, s := range subs {
		out = append(out, domain.DisabledUserEvent{DirectoryID: s, At: disabledAt.Add(time.Duration(i) * time.Second)})
	}

	return out
}

func TestDisabledUserRelay_DeliverOnce(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		bus         *fakeBus
		noBus       bool
		fail        map[string]bool
		wantRevoked []string
		wantSent    []string
		wantPending []string
	}{
		{
			name: "revokes, publishes and forgets", bus: &fakeBus{},
			wantRevoked: []string{"a", "b"}, wantSent: []string{"a", "b"},
		},
		{
			name: "without a broker only revokes", noBus: true,
			wantRevoked: []string{"a", "b"},
		},
		{
			name: "broker down keeps the events", bus: &fakeBus{down: true},
			wantRevoked: []string{"a"}, wantPending: []string{"a", "b"},
		},
		{
			name: "publishing fails", bus: &fakeBus{err: errDown},
			wantRevoked: []string{"a"}, wantPending: []string{"a", "b"},
		},
		{
			name: "revoking fails stops in order", bus: &fakeBus{}, fail: map[string]bool{"b": true},
			wantRevoked: []string{"a"}, wantSent: []string{"a"}, wantPending: []string{"b", "c"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			outbox := &fakeOutbox{events: disabledEvents("a", "b")}
			if tc.fail != nil {
				outbox.events = disabledEvents("a", "b", "c")
			}

			revoker := &fakeRevoker{fail: tc.fail}

			var bus usecase.UserEventPublisher = tc.bus
			if tc.noBus {
				bus = nil
			}

			usecase.NewDisabledUserRelay(outbox, revoker, bus, slog.New(slog.DiscardHandler)).DeliverOnce(t.Context())

			if got := revoker.owners(); !slices.Equal(got, tc.wantRevoked) {
				t.Errorf("revoked %v, want %v", got, tc.wantRevoked)
			}

			if tc.bus != nil && !slices.Equal(tc.bus.subs(), tc.wantSent) {
				t.Errorf("published %v, want %v", tc.bus.subs(), tc.wantSent)
			}

			var pending []string
			for _, e := range outbox.pending() {
				pending = append(pending, e.DirectoryID)
			}

			if !slices.Equal(pending, tc.wantPending) {
				t.Errorf("pending %v, want %v", pending, tc.wantPending)
			}
		})
	}
}

// While the broker is down, an event's tokens are revoked once, and the
// event is published once the broker is back.
func TestDisabledUserRelay_BrokerComesBack(t *testing.T) {
	t.Parallel()

	outbox := &fakeOutbox{events: disabledEvents("a")}
	revoker := &fakeRevoker{}
	bus := &fakeBus{down: true}
	relay := usecase.NewDisabledUserRelay(outbox, revoker, bus, slog.New(slog.DiscardHandler))

	relay.DeliverOnce(t.Context())
	relay.DeliverOnce(t.Context())

	if got := revoker.owners(); len(got) != 1 || outbox.revoked != 1 {
		t.Fatalf("revoked %v, marked %d times", got, outbox.revoked)
	}

	bus.mu.Lock()
	bus.down = false
	bus.mu.Unlock()

	relay.DeliverOnce(t.Context())

	if len(revoker.owners()) != 1 || !slices.Equal(bus.subs(), []string{"a"}) || len(outbox.pending()) != 0 {
		t.Errorf("revoked %v, published %v, pending %v", revoker.owners(), bus.subs(), outbox.pending())
	}
}

func TestDisabledUserRelay_OutboxDown(t *testing.T) {
	t.Parallel()

	revoker := &fakeRevoker{}
	relay := usecase.NewDisabledUserRelay(&fakeOutbox{err: errDown}, revoker, nil, slog.New(slog.DiscardHandler))
	relay.DeliverOnce(t.Context())

	if len(revoker.owners()) != 0 {
		t.Errorf("revoked %v", revoker.owners())
	}
}

// The user sync wakes the relay when it disabled users, and Run delivers at
// once.
func TestDisabledUserRelay_WokenBySync(t *testing.T) {
	t.Parallel()

	gone := domain.User{ID: "uuid-b", DirectoryID: "b", Username: userBob}
	outbox := &fakeOutbox{}
	revoker := &fakeRevoker{}
	relay := usecase.NewDisabledUserRelay(outbox, revoker, nil, slog.New(slog.DiscardHandler))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)

		relay.Run(ctx)
	}()

	// UserRepository.Disable adds the event; the fake repo does not.
	repo := newFakeRepo(gone)
	userSync := usecase.NewUserSync(repo, &fakeDir{}, time.Hour, slog.New(slog.DiscardHandler))
	userSync.OnDisabled(func() {
		outbox.mu.Lock()
		outbox.events = disabledEvents("b")
		outbox.mu.Unlock()
		relay.Wake()
	})

	if err := userSync.SyncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	testutil.Eventually(t, 5*time.Second, "the woken relay", func() bool { return slices.Equal(revoker.owners(), []string{"b"}) })

	cancel()
	<-done
}

func TestUserSync_OnDisabledOnlyWhenDisabling(t *testing.T) {
	t.Parallel()

	called := false
	userSync := usecase.NewUserSync(newFakeRepo(alice), &fakeDir{users: []domain.User{alice}}, time.Hour, slog.New(slog.DiscardHandler))
	userSync.OnDisabled(func() { called = true })

	if err := userSync.SyncOnce(t.Context()); err != nil || called {
		t.Errorf("SyncOnce = %v, OnDisabled called %v", err, called)
	}
}
