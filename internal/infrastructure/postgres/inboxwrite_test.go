package postgres_test

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
)

// recordingPublisher records the inbox rows handed to it.
type recordingPublisher struct {
	mu  sync.Mutex
	ids []string
}

func (p *recordingPublisher) Publish(_ context.Context, ids ...string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.ids = append(p.ids, ids...)

	return nil
}

func (p *recordingPublisher) take() []string {
	p.mu.Lock()
	defer p.mu.Unlock()

	ids := p.ids
	p.ids = nil

	return ids
}

type inboxRow struct {
	Seq                       int64
	ID, Kind, Actor, OrderKey string
	Depth                     int
	Payload                   domain.WorkflowPayload
}

// takeInbox returns the inbox rows and deletes them.
func takeInbox(t *testing.T, pool *pgxpool.Pool) []inboxRow {
	t.Helper()

	rows, err := pool.Query(t.Context(), `
DELETE FROM worker_inbox RETURNING seq, id::text, kind, actor, coalesce(order_key, ''), depth, payload`)
	if err != nil {
		t.Fatal(err)
	}

	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (inboxRow, error) {
		var (
			r       inboxRow
			payload []byte
		)
		if err := row.Scan(&r.Seq, &r.ID, &r.Kind, &r.Actor, &r.OrderKey, &r.Depth, &payload); err != nil {
			return r, err
		}

		return r, json.Unmarshal(payload, &r.Payload)
	})
	if err != nil {
		t.Fatal(err)
	}

	slices.SortFunc(out, func(a, b inboxRow) int { return cmp.Compare(a.Seq, b.Seq) })

	return out
}

func kinds(rows []inboxRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Kind
	}

	return out
}

func TestWriteTxWritesInbox(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	pub := &recordingPublisher{}
	postgres.SetInboxPublisher(pool, pub)
	t.Cleanup(func() { postgres.SetInboxPublisher(pool, nil) })
	ctx := asActor(t, userAlice)
	missions := postgres.NewMissionRepository(pool)
	units := postgres.NewMissionUnitRepository(pool)
	tasks := postgres.NewTaskRepository(pool)
	open := func(_ domain.Mission) error { return nil }

	m := must[domain.Mission](t)(missions.Create(ctx, domain.Mission{OccurredEvent: eventFire, Status: domain.MissionDraft, Tags: []string{}}))

	got := takeInbox(t, pool)
	if len(got) != 1 || got[0].Kind != "workflow.mission_created" || got[0].Payload.MissionID != m.ID ||
		got[0].Actor != userAlice || got[0].Depth != 0 || got[0].OrderKey != "mission:"+m.ID {
		t.Fatalf("after creating: %+v", got)
	}

	if ids := pub.take(); !slices.Equal(ids, []string{got[0].ID}) {
		t.Errorf("published %v, want %s", ids, got[0].ID)
	}

	// A workflow's change carries its cascade depth.
	byWorkflow := domain.WithWorkflowDepth(domain.WithActor(ctx, "workflow:w"), 3)
	must[domain.Mission](t)(missions.Update(byWorkflow, m.ID, func(m *domain.Mission) error {
		m.Status = domain.MissionOpen
		return nil
	}))

	got = takeInbox(t, pool)
	if len(got) != 1 || got[0].Kind != "workflow.mission_status_changed" || got[0].Payload.From != domain.MissionDraft ||
		got[0].Payload.To != domain.MissionOpen || got[0].Actor != "workflow:w" || got[0].Depth != 3 {
		t.Fatalf("after opening: %+v", got)
	}

	// A change starting no workflow writes nothing.
	must[domain.Mission](t)(missions.Update(ctx, m.ID, func(m *domain.Mission) error {
		m.Callee = nameBob
		return nil
	}))

	if got := takeInbox(t, pool); len(got) != 0 {
		t.Fatalf("after changing the callee: %+v", got)
	}

	task := must[domain.Task](t)(tasks.Create(ctx, domain.Task{MissionID: m.ID, Name: "Call"}, open))
	if got := takeInbox(t, pool); len(got) != 1 || got[0].Kind != "workflow.task_created" ||
		got[0].Payload.TaskID != task.ID || got[0].Payload.MissionID != m.ID {
		t.Fatalf("after creating a task: %+v", got)
	}

	// Two units assigned, then the mission closed: the database releases
	// both in the same transaction, one event.
	for _, unit := range []string{"u1", "u2"} {
		must[domain.MissionUnit](t)(units.Create(ctx, domain.MissionUnit{MissionID: m.ID, UnitID: unit}, open))
	}

	if got := takeInbox(t, pool); !slices.Equal(kinds(got), []string{"workflow.unit_assigned", "workflow.unit_assigned"}) {
		t.Fatalf("after assigning: %+v", got)
	}

	must[domain.Mission](t)(missions.Update(ctx, m.ID, func(m *domain.Mission) error {
		m.Status = domain.MissionClosed
		return nil
	}))

	got = takeInbox(t, pool)
	if !slices.Equal(kinds(got), []string{"workflow.mission_status_changed", "workflow.last_unit_released"}) ||
		got[1].Payload.MissionID != m.ID || got[1].Payload.AssignmentID == "" {
		t.Fatalf("after closing: %+v", got)
	}
}

func TestWriteTxInboxLastRelease(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	ctx := asActor(t, userAlice)
	missions := postgres.NewMissionRepository(pool)
	units := postgres.NewMissionUnitRepository(pool)
	open := func(_ domain.Mission) error { return nil }

	m := must[domain.Mission](t)(missions.Create(ctx, domain.Mission{OccurredEvent: eventFire, Status: domain.MissionDraft, Tags: []string{}}))
	a1 := must[domain.MissionUnit](t)(units.Create(ctx, domain.MissionUnit{MissionID: m.ID, UnitID: "u1"}, open))
	a2 := must[domain.MissionUnit](t)(units.Create(ctx, domain.MissionUnit{MissionID: m.ID, UnitID: "u2"}, open))
	takeInbox(t, pool)

	// Releasing one of two is not the last.
	must[domain.MissionUnit](t)(units.Release(ctx, a1.ID, userAlice, open))

	if got := takeInbox(t, pool); len(got) != 0 {
		t.Fatalf("after releasing one of two: %+v", got)
	}

	must[domain.MissionUnit](t)(units.Release(ctx, a2.ID, userAlice, open))

	if got := takeInbox(t, pool); len(got) != 1 || got[0].Kind != "workflow.last_unit_released" || got[0].Payload.AssignmentID != a2.ID {
		t.Fatalf("after releasing the last: %+v", got)
	}
}
