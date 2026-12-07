package usecase_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/testutil"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// memInbox is an InboxStore in memory. Claims expire when expired says so.
type memInbox struct {
	mu      sync.Mutex
	rows    []*domain.InboxRow
	runs    map[string][]domain.InboxRun
	seq     int
	expired map[string]bool
	// lost makes Extend report the claim of these rows lost.
	lost map[string]bool
}

func newMemInbox() *memInbox {
	return &memInbox{runs: map[string][]domain.InboxRun{}, expired: map[string]bool{}, lost: map[string]bool{}}
}

func (m *memInbox) Insert(ctx context.Context, ev domain.InboxEvent) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	actor, _ := domain.ActorFrom(ctx)
	m.seq++
	id := fmt.Sprintf("r%03d", m.seq)
	m.rows = append(m.rows, &domain.InboxRow{
		ID: id, Kind: ev.Kind, Payload: []byte(`{}`), Actor: actor, Depth: domain.WorkflowDepthFrom(ctx),
		OrderKey: ev.OrderKey, Status: domain.InboxPending,
	})

	return id, true, nil
}

func (m *memInbox) find(id string) *domain.InboxRow {
	for _, r := range m.rows {
		if r.ID == id {
			return r
		}
	}

	return nil
}

func (m *memInbox) Claim(_ context.Context, id, worker string, _ time.Duration) (domain.InboxRow, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	r := m.find(id)
	if r == nil || (r.Status != domain.InboxPending && (r.Status != domain.InboxClaimed || !m.expired[id])) {
		return domain.InboxRow{}, false, nil
	}

	for _, o := range m.rows {
		if o.ID < r.ID && o.OrderKey != "" && o.OrderKey == r.OrderKey && o.Status != domain.InboxFailed {
			return domain.InboxRow{}, false, nil
		}
	}

	r.Status, r.ClaimedBy, r.Attempts = domain.InboxClaimed, worker, r.Attempts+1

	delete(m.expired, id)

	return *r, true, nil
}

func (m *memInbox) held(id, worker string) (*domain.InboxRow, error) {
	r := m.find(id)
	if r == nil || r.Status != domain.InboxClaimed || r.ClaimedBy != worker {
		return nil, usecase.ErrInboxClaimLost
	}

	return r, nil
}

func (m *memInbox) Extend(_ context.Context, id, worker string, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.lost[id] {
		if r := m.find(id); r != nil {
			r.ClaimedBy = "other"
		}

		return usecase.ErrInboxClaimLost
	}

	_, err := m.held(id, worker)

	return err
}

func (m *memInbox) Unclaim(_ context.Context, id, worker string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	r, err := m.held(id, worker)
	if err == nil {
		r.Status = domain.InboxPending
	}

	return err
}

func (m *memInbox) Runs(_ context.Context, id string) ([]domain.InboxRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return slices.Clone(m.runs[id]), nil
}

func (m *memInbox) PlanRuns(_ context.Context, id string, targets []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, t := range targets {
		m.runs[id] = append(m.runs[id], domain.InboxRun{Target: t, Status: domain.InboxRunPending})
	}

	return nil
}

func (m *memInbox) FinishRun(_ context.Context, id string, run domain.InboxRun) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for i, r := range m.runs[id] {
		if r.Target == run.Target {
			m.runs[id][i] = run
		}
	}

	return nil
}

func (m *memInbox) Complete(_ context.Context, id, worker string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := m.held(id, worker); err != nil {
		return err
	}

	m.rows = slices.DeleteFunc(m.rows, func(r *domain.InboxRow) bool { return r.ID == id })
	delete(m.runs, id)

	return nil
}

func (m *memInbox) Fail(_ context.Context, id, worker, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	r, err := m.held(id, worker)
	if err == nil {
		now := time.Now()
		r.Status, r.Error, r.FailedAt = domain.InboxFailed, reason, &now
	}

	return err
}

func (m *memInbox) Outstanding(_ context.Context, _ time.Duration, after string, limit int) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var ids []string
	for _, r := range m.rows {
		if r.ID > after && (r.Status == domain.InboxPending || (r.Status == domain.InboxClaimed && m.expired[r.ID])) && len(ids) < limit {
			ids = append(ids, r.ID)
		}
	}

	return ids, nil
}

func (m *memInbox) NextInOrder(_ context.Context, key string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, r := range m.rows {
		if r.OrderKey == key && r.Status != domain.InboxFailed {
			return r.ID, true, nil
		}
	}

	return "", false, nil
}

func (m *memInbox) PurgeFailed(context.Context, time.Duration) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	n := len(m.rows)
	m.rows = slices.DeleteFunc(m.rows, func(r *domain.InboxRow) bool { return r.Status == domain.InboxFailed })

	return int64(n - len(m.rows)), nil
}

// statuses returns the status of each row left, by id.
func (m *memInbox) statuses() map[string]domain.InboxStatus {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := map[string]domain.InboxStatus{}
	for _, r := range m.rows {
		out[r.ID] = r.Status
	}

	return out
}

// recordingHandler records the rows it handles; rows of kind "test.fail"
// fail, "test.block" wait until their context is done.
type recordingHandler struct {
	mu      sync.Mutex
	handled []string
}

func (h *recordingHandler) Handle(ctx context.Context, row domain.InboxRow) error {
	h.mu.Lock()
	h.handled = append(h.handled, row.ID)
	h.mu.Unlock()

	switch row.Kind {
	case "test.fail":
		return errors.New("boom")
	case "test.block":
		<-ctx.Done()
		return context.Cause(ctx)
	}

	return nil
}

func (h *recordingHandler) rows() []string {
	h.mu.Lock()
	defer h.mu.Unlock()

	return slices.Clone(h.handled)
}

var discard = slog.New(slog.DiscardHandler)

func insertRows(t *testing.T, store *memInbox, events ...domain.InboxEvent) []string {
	t.Helper()
	ctx := domain.WithActor(t.Context(), userAlice)

	ids := make([]string, len(events))
	for i, ev := range events {
		id, _, err := store.Insert(ctx, ev)
		if err != nil {
			t.Fatal(err)
		}

		ids[i] = id
	}

	return ids
}

func TestInboxWorkerDrain(t *testing.T) {
	t.Parallel()

	store := newMemInbox()
	h := &recordingHandler{}
	w := usecase.NewInboxWorker(store, nil, usecase.InboxWorkerConfig{ID: "w"}, discard)
	w.Handle("test.", h)

	ids := insertRows(t, store,
		domain.InboxEvent{Kind: kindTestOK, OrderKey: "a"},
		domain.InboxEvent{Kind: "test.fail", OrderKey: "a"},
		domain.InboxEvent{Kind: kindTestOK, OrderKey: "a"},
		domain.InboxEvent{Kind: "other.kind"},
	)
	// Blocked behind ids[0] until it is handled.
	store.mu.Lock()
	store.rows[0], store.rows[2] = store.rows[2], store.rows[0]
	store.mu.Unlock()

	if err := w.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}

	if got := h.rows(); !slices.Equal(got, []string{ids[0], ids[1], ids[2]}) {
		t.Errorf("handled %v, want %v in order", got, ids[:3])
	}
	// Handled rows are gone; the failed one and the one of no handler stay
	// failed.
	want := map[string]domain.InboxStatus{ids[1]: domain.InboxFailed, ids[3]: domain.InboxFailed}
	if got := store.statuses(); len(got) != 2 || got[ids[1]] != want[ids[1]] || got[ids[3]] != want[ids[3]] {
		t.Errorf("rows left %v, want %v", got, want)
	}
}

// chanReceiver hands the ids sent to it.
type chanReceiver struct {
	ids  chan []string
	left chan string
}

func (r *chanReceiver) Receive(ctx context.Context, _ string) ([]string, error) {
	select {
	case ids := <-r.ids:
		return ids, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (r *chanReceiver) Leave(_ context.Context, consumer string) error {
	r.left <- consumer
	return nil
}

func TestInboxWorkerRun(t *testing.T) {
	t.Parallel()

	store := newMemInbox()
	h := &recordingHandler{}
	recv := &chanReceiver{ids: make(chan []string), left: make(chan string, 1)}
	w := usecase.NewInboxWorker(store, recv, usecase.InboxWorkerConfig{
		ID: "w", Concurrency: 2, StaleInterval: time.Hour, ClaimTTL: 30 * time.Millisecond,
	}, discard)
	w.Handle("test.", h)
	// Left from before the start.
	before := insertRows(t, store, domain.InboxEvent{Kind: kindTestOK})
	// A row whose claim is lost while handled.
	lost := insertRows(t, store, domain.InboxEvent{Kind: "test.block"})
	store.mu.Lock()
	store.lost[lost[0]] = true
	store.mu.Unlock()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	go func() {
		w.Run(ctx)
		close(done)
	}()

	testutil.Eventually(t, 5*time.Second, "the rows left handled", func() bool { return len(h.rows()) == 2 })

	handed := insertRows(t, store, domain.InboxEvent{Kind: kindTestOK})
	recv.ids <- handed

	testutil.Eventually(t, 5*time.Second, "the row handed handled", func() bool { return len(h.rows()) == 3 })
	testutil.Eventually(t, 5*time.Second, "the rows completed", func() bool { return len(store.statuses()) == 1 })
	// The lost row is left to the worker that took it over.
	if got := store.statuses(); got[lost[0]] != domain.InboxClaimed {
		t.Errorf("rows left %v", got)
	}

	if got := h.rows(); !slices.Contains(got, before[0]) || !slices.Contains(got, handed[0]) {
		t.Errorf("handled %v", got)
	}

	cancel()
	<-done

	if c := <-recv.left; c != "w" {
		t.Errorf("left as %q", c)
	}
}

func TestInboxWorkerTakesOverExpiredClaims(t *testing.T) {
	t.Parallel()

	store := newMemInbox()
	h := &recordingHandler{}
	w := usecase.NewInboxWorker(store, nil, usecase.InboxWorkerConfig{ID: "w"}, discard)
	w.Handle("test.", h)

	ids := insertRows(t, store, domain.InboxEvent{Kind: kindTestOK})
	if _, ok, _ := store.Claim(t.Context(), ids[0], "crashed", time.Minute); !ok {
		t.Fatal("not claimed")
	}

	if err := w.Drain(t.Context()); err != nil || len(h.rows()) != 0 {
		t.Fatalf("drain while claimed: %v, %v", err, h.rows())
	}

	store.mu.Lock()
	store.expired[ids[0]] = true
	store.mu.Unlock()

	if err := w.Drain(t.Context()); err != nil || len(h.rows()) != 1 || len(store.statuses()) != 0 {
		t.Fatalf("drain after the claim expired: %v, %v, %v", err, h.rows(), store.statuses())
	}
}
