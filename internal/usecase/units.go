package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
)

// UnitsChangeType is announced on the ChangeFeed when the units or their
// status changes do, or the connection to the units server comes or goes.
// It is not a table: the units live in memory only.
const UnitsChangeType = "units"

// ErrUnitsUnavailable means the API is not connected to the units server.
var ErrUnitsUnavailable = errors.New("not connected to the units server")

// ErrUnitsNotFound is what a UnitSource answers while it doesn't know the
// units server yet (service discovery hasn't found it).
var ErrUnitsNotFound = errors.New("units server not found yet")

// MaxUnitStatusChanges is how many status changes a UnitFeed keeps.
const MaxUnitStatusChanges = 500

const (
	unitsMinBackoff = time.Second
	unitsMaxBackoff = time.Minute
)

// UnitStream is the event stream of a units server.
type UnitStream interface {
	// Next blocks until the next event, or fails once the stream is gone.
	Next(ctx context.Context) (domain.UnitEvent, error)
	Close() error
}

// UnitSource is the port of a go-unit-mangement server.
type UnitSource interface {
	// List returns every unit.
	List(ctx context.Context) ([]domain.Unit, error)
	// Subscribe opens the event stream.
	Subscribe(ctx context.Context) (UnitStream, error)
	// Acknowledge acknowledges the unit's pending request of code;
	// domain.ErrNotFound if it has none.
	Acknowledge(ctx context.Context, id string, code int) error
	// SendNotification sends the notification n to the unit n.UnitID and
	// returns it as stored; domain.ErrNotFound if there is no such unit.
	SendNotification(ctx context.Context, n domain.UnitNotification) (domain.UnitNotification, error)
	// PositionsAt returns where each unit was at the time at; units without
	// a position by then are left out.
	PositionsAt(ctx context.Context, at time.Time) ([]domain.UnitPositionAt, error)
}

// SourceChanges is implemented by a UnitSource whose endpoint can change,
// e.g. when service discovery finds the units server: Changed receives then,
// so the feed reconnects at once instead of after its backoff.
type SourceChanges interface {
	Changed() <-chan struct{}
}

// UnitFeed follows a units server: it keeps its units and the latest FMS
// status changes in memory. Every API instance runs its own, so each one
// serves what it saw itself; nothing is stored. It is safe for concurrent
// use.
type UnitFeed struct {
	src     UnitSource
	changes *ChangeFeed
	log     *slog.Logger
	now     func() time.Time

	mu        sync.RWMutex
	units     map[string]domain.Unit
	connected bool
	// connectedSince is when connected last changed, or the feed was made.
	connectedSince time.Time
	// history is sorted by At, oldest first.
	history []domain.UnitStatusChange
	// seeded is set once the first list was loaded: the statuses it seeds
	// the history with are no changes to announce.
	seeded bool

	subsMu sync.Mutex
	subs   map[*UnitStatusSubscription]struct{}
}

// unitStatusBuffer is how many status changes a subscription holds that its
// reader has not taken yet; more are dropped.
const unitStatusBuffer = 256

// UnitStatusSubscription receives the FMS status changes a UnitFeed records
// after it subscribed, the statuses of its first list excepted.
type UnitStatusSubscription struct {
	feed *UnitFeed
	ch   chan domain.UnitStatusChange
}

// C delivers the changes, in the order they were received.
func (s *UnitStatusSubscription) C() <-chan domain.UnitStatusChange { return s.ch }

// Close ends the subscription.
func (s *UnitStatusSubscription) Close() {
	s.feed.subsMu.Lock()
	delete(s.feed.subs, s)
	s.feed.subsMu.Unlock()
}

// SubscribeStatusChanges returns a subscription to the status changes
// recorded from now on.
func (f *UnitFeed) SubscribeStatusChanges() *UnitStatusSubscription {
	s := &UnitStatusSubscription{feed: f, ch: make(chan domain.UnitStatusChange, unitStatusBuffer)}
	f.subsMu.Lock()
	if f.subs == nil {
		f.subs = map[*UnitStatusSubscription]struct{}{}
	}

	f.subs[s] = struct{}{}
	f.subsMu.Unlock()

	return s
}

// announce hands c to every subscription without blocking the feed.
func (f *UnitFeed) announce(c domain.UnitStatusChange) {
	f.subsMu.Lock()
	defer f.subsMu.Unlock()

	for s := range f.subs {
		select {
		case s.ch <- c:
		default:
			f.log.Warn("units: dropped a status change for a slow subscriber", "unit", c.UnitID)
		}
	}
}

// NewUnitFeed returns a feed of src that announces its changes on changes.
func NewUnitFeed(src UnitSource, changes *ChangeFeed, log *slog.Logger) *UnitFeed {
	return &UnitFeed{src: src, changes: changes, log: log, now: time.Now, units: map[string]domain.Unit{}, connectedSince: time.Now()}
}

// Run follows the units server until ctx is done, reconnecting with backoff.
// It is meant to run in its own goroutine.
func (f *UnitFeed) Run(ctx context.Context) {
	var changed <-chan struct{}
	if sc, ok := f.src.(SourceChanges); ok {
		changed = sc.Changed()
	}

	backoff := unitsMinBackoff

	for {
		connected, err := f.follow(ctx)
		if ctx.Err() != nil {
			return
		}

		if connected {
			backoff = unitsMinBackoff
		}

		if errors.Is(err, ErrUnitsNotFound) {
			f.log.Debug("units server not found yet, waiting", "retry_in", backoff)
		} else {
			f.log.Warn("units server connection failed, retrying", "error", err, "retry_in", backoff)
		}

		select {
		case <-ctx.Done():
			return
		case <-changed:
			backoff = unitsMinBackoff
			continue
		case <-time.After(backoff):
		}

		if !connected {
			backoff = min(2*backoff, unitsMaxBackoff)
		}
	}
}

// follow opens the stream, loads the units and applies events until the
// stream fails. The stream is opened before the list is read, so nothing
// changed in between is missed; events older than the list are skipped (see
// apply). connected reports whether the list was loaded.
func (f *UnitFeed) follow(ctx context.Context) (connected bool, err error) {
	stream, err := f.src.Subscribe(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = stream.Close() }()

	units, err := f.src.List(ctx)
	if err != nil {
		return false, err
	}

	f.load(units)

	f.log.Info("units server connected", "units", len(units))
	defer f.disconnected()

	for {
		ev, err := stream.Next(ctx)
		if err != nil {
			return true, err
		}

		f.apply(ev)
	}
}

// load replaces the units with a fresh list. The first list seeds the
// history with each unit's current status; later ones (after a reconnect)
// record the statuses that changed while disconnected.
func (f *UnitFeed) load(units []domain.Unit) {
	f.mu.Lock()
	received := f.now().UTC()

	next := make(map[string]domain.Unit, len(units))
	for _, u := range units {
		next[u.ID] = u
		// Before the first list, nothing is known of earlier statuses: the
		// seed shows what each unit last reported. A unit created while
		// disconnected has no earlier status either.
		var before *domain.UnitStatus
		if prev, ok := f.units[u.ID]; ok {
			before = prev.Status
		}

		if !sameStatusCode(before, u.Status) {
			f.record(u, before, received)
		}

		f.recordRequests(f.units[u.ID], u, received)
	}

	if !f.connected {
		f.connectedSince = received
	}

	f.units, f.connected, f.seeded = next, true, true
	f.mu.Unlock()
	f.changes.Publish(UnitsChangeType)
}

// apply applies one event. An event about a unit older than the one held is
// skipped: it was sent before the list was read.
func (f *UnitFeed) apply(ev domain.UnitEvent) {
	f.mu.Lock()

	prev, had := f.units[ev.ID]
	switch ev.Type {
	case domain.UnitDeleted:
		if !had {
			f.mu.Unlock()
			return
		}

		delete(f.units, ev.ID)
	case domain.UnitCreated, domain.UnitUpdated:
		u := *ev.Unit
		if had && u.UpdatedAt.Before(prev.UpdatedAt) {
			f.mu.Unlock()
			return
		}

		f.units[u.ID] = u

		var before *domain.UnitStatus
		if had {
			before = prev.Status
		}

		if !sameStatusCode(before, u.Status) {
			f.record(u, before, f.now().UTC())
		}

		f.recordRequests(prev, u, f.now().UTC())
	default:
		f.mu.Unlock()
		return
	}
	f.mu.Unlock()
	f.changes.Publish(UnitsChangeType)
}

func (f *UnitFeed) disconnected() {
	f.mu.Lock()
	f.connected, f.connectedSince = false, f.now()
	f.mu.Unlock()
	f.changes.Publish(UnitsChangeType)
}

// record adds the change of u's status from before (see insert). f.mu must
// be held.
func (f *UnitFeed) record(u domain.Unit, before *domain.UnitStatus, received time.Time) {
	c := domain.UnitStatusChange{
		UnitID: u.ID, Name: u.Name, CallSign: u.CallSign,
		From: statusCode(before), To: statusCode(u.Status), At: received, ReceivedAt: received,
	}
	if u.Status != nil {
		c.At = u.Status.At.UTC()
	}

	f.insert(c)
}

// recordRequests adds a change for every pending request of u that prev (the
// unit as held before; zero if new) did not have with the same time: from
// u's status, which it keeps, to the request's code. f.mu must be held.
func (f *UnitFeed) recordRequests(prev, u domain.Unit, received time.Time) {
	for _, r := range u.Requests {
		if !r.Pending() || slices.ContainsFunc(prev.Requests, func(p domain.UnitStatusRequest) bool {
			return p.Code == r.Code && p.At.Equal(r.At)
		}) {
			continue
		}

		code := r.Code
		f.insert(domain.UnitStatusChange{
			UnitID: u.ID, Name: u.Name, CallSign: u.CallSign,
			From: statusCode(u.Status), To: &code, At: r.At.UTC(), ReceivedAt: received, Request: true,
		})
	}
}

// insert adds c, keeping the history sorted by when it was reported and at
// most MaxUnitStatusChanges long, and announces it once seeded. f.mu must be
// held.
func (f *UnitFeed) insert(c domain.UnitStatusChange) {
	// Changes almost always arrive in order, so this is usually an append.
	i, _ := slices.BinarySearchFunc(f.history, c.At, func(h domain.UnitStatusChange, at time.Time) int {
		if h.At.After(at) {
			return 1
		}

		return -1
	})

	f.history = slices.Insert(f.history, i, c)
	if f.seeded {
		f.announce(c)
	}

	if over := len(f.history) - MaxUnitStatusChanges; over > 0 {
		f.history = slices.Delete(f.history, 0, over)
	}
}

func statusCode(s *domain.UnitStatus) *int {
	if s == nil {
		return nil
	}

	code := s.Code

	return &code
}

// sameStatusCode compares codes only: the units server ignores repeated
// reports of the same status anyway.
func sameStatusCode(a, b *domain.UnitStatus) bool {
	if a == nil || b == nil {
		return a == b
	}

	return a.Code == b.Code
}

// Units returns the units, ordered by call sign (else name).
func (f *UnitFeed) Units() []domain.Unit {
	f.mu.RLock()

	out := make([]domain.Unit, 0, len(f.units))
	for _, u := range f.units {
		out = append(out, u)
	}

	f.mu.RUnlock()

	label := func(u domain.Unit) string {
		if u.CallSign != "" {
			return strings.ToLower(u.CallSign)
		}

		return strings.ToLower(u.Name)
	}

	slices.SortFunc(out, func(a, b domain.Unit) int {
		if c := strings.Compare(label(a), label(b)); c != 0 {
			return c
		}

		return strings.Compare(a.ID, b.ID)
	})

	return out
}

// Unit returns the unit with the id, if the feed knows it.
func (f *UnitFeed) Unit(id string) (domain.Unit, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()

	u, ok := f.units[id]

	return u, ok
}

// StatusChanges returns up to limit status changes, newest first.
func (f *UnitFeed) StatusChanges(limit int) []domain.UnitStatusChange {
	f.mu.RLock()
	defer f.mu.RUnlock()

	n := min(max(limit, 0), len(f.history))

	out := make([]domain.UnitStatusChange, n)
	for i := range n {
		out[i] = f.history[len(f.history)-1-i]
	}

	return out
}

// Acknowledge acknowledges the unit's pending request of code at the units
// server; its update event then brings the change here. domain.ErrNotFound
// if the feed does not know the unit or the unit has no such request,
// ErrUnitsUnavailable while disconnected. Only known units are forwarded, so
// a request can never address anything but a unit's acknowledge endpoint.
func (f *UnitFeed) Acknowledge(ctx context.Context, id string, code int) error {
	if !domain.IsUnitRequestCode(code) {
		return fmt.Errorf("%w: FMS status %d is no request", domain.ErrNotFound, code)
	}

	if !f.Connected() {
		return ErrUnitsUnavailable
	}

	if _, ok := f.Unit(id); !ok {
		return fmt.Errorf("%w: no unit %q", domain.ErrNotFound, id)
	}

	return f.src.Acknowledge(ctx, id, code)
}

// SendNotification sends the notification n to the unit n.UnitID at the
// units server.
// domain.ErrNotFound if the feed does not know the unit,
// ErrUnitsUnavailable while disconnected. As with Acknowledge, only known
// units are forwarded.
func (f *UnitFeed) SendNotification(ctx context.Context, n domain.UnitNotification) (domain.UnitNotification, error) {
	if !f.Connected() {
		return domain.UnitNotification{}, ErrUnitsUnavailable
	}

	if _, ok := f.Unit(n.UnitID); !ok {
		return domain.UnitNotification{}, fmt.Errorf("%w: no unit %q", domain.ErrNotFound, n.UnitID)
	}

	return f.src.SendNotification(ctx, n)
}

// PositionsAt returns where each unit was at the time at, asked of the units
// server, which keeps the position history; ErrUnitsUnavailable while
// disconnected.
func (f *UnitFeed) PositionsAt(ctx context.Context, at time.Time) ([]domain.UnitPositionAt, error) {
	if !f.Connected() {
		return nil, ErrUnitsUnavailable
	}

	return f.src.PositionsAt(ctx, at)
}

// Connected reports whether the event stream is up.
func (f *UnitFeed) Connected() bool {
	f.mu.RLock()
	defer f.mu.RUnlock()

	return f.connected
}

// ConnectionState implements LiveConnection: whether the event stream is up,
// and since when.
func (f *UnitFeed) ConnectionState() (connected bool, since time.Time) {
	f.mu.RLock()
	defer f.mu.RUnlock()

	return f.connected, f.connectedSince
}
