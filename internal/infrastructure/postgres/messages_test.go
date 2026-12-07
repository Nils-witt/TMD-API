package postgres_test

import (
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
)

func TestMessageRepository(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	repo := postgres.NewMessageRepository(s.pool)
	tags := postgres.NewMessageTagRepository(s.pool)
	settings := postgres.NewMessageSettingsRepository(s.pool)
	ctx := asActor(t, userAlice)

	const (
		lead  = "0196f3a0-0000-7000-8000-00000000a001"
		medic = "0196f3a0-0000-7000-8000-00000000a002"
		log   = "0196f3a0-0000-7000-8000-00000000a003"
	)

	// The migration creates the default settings.
	set := must[domain.MessageSettings](t)(settings.Get(ctx))
	if len(set.PriorityLabels) != 4 || set.PriorityLabels[0] != "I" || set.GlobalChatEnabled || set.CreatedBy != "migration" {
		t.Fatalf("default settings %+v", set)
	}

	set = must[domain.MessageSettings](t)(settings.Update(ctx, func(m *domain.MessageSettings) error {
		m.PriorityLabels = []string{"Flash", "Urgent", "Normal", "Low"}
		m.GlobalChatEnabled = true

		return nil
	}))
	if set.PriorityLabels[0] != "Flash" || !set.GlobalChatEnabled || set.UpdatedBy != userAlice {
		t.Fatalf("settings %+v", set)
	}

	north := must[domain.CatalogEntry](t)(s.scopes.Create(ctx, "North"))
	global := must[domain.MessageTag](t)(tags.Create(ctx, domain.MessageTag{Name: "Weather", Color: "#00ff00", Global: true}))

	scoped := must[domain.MessageTag](t)(tags.Create(ctx, domain.MessageTag{Name: "Supply", Color: "#ff0000", ScopeID: north.ID}))
	if _, err := tags.Create(ctx, domain.MessageTag{Name: "supply", Color: "#ff0000", ScopeID: north.ID}); err == nil {
		t.Fatal("duplicate tag name in a scope accepted")
	}
	// A name may repeat in another scope, and Global's tags are no global ones.
	must[domain.MessageTag](t)(tags.Create(ctx, domain.MessageTag{Name: "Supply", Color: "#ff0000"}))

	if list := must[[]domain.MessageTag](t)(tags.List(ctx, north.ID, false)); len(list) != 2 || list[0].ID != global.ID {
		t.Fatalf("north tags %+v", list)
	}

	m := must[domain.Message](t)(repo.Create(ctx, domain.Message{
		ScopeID: north.ID, SenderFunctionID: domain.AllPermissionsFunctionID, SenderFunctionName: "All permissions",
		Priority: 2, Text: "Need water", TagIDs: []string{scoped.ID},
		Receivers: []domain.MessageReceiver{
			{FunctionID: lead, FunctionName: "Lead", Kind: domain.MessageTo},
			{FunctionID: medic, FunctionName: "Medic", Kind: domain.MessageTo},
			{FunctionID: log, FunctionName: "Log", Kind: domain.MessageCC},
		},
	}))
	if len(m.Receivers) != 3 || m.Receivers[0].FunctionID != lead || m.Receivers[2].Kind != domain.MessageCC ||
		m.CreatedBy != userAlice || m.Acknowledged() {
		t.Fatalf("created %+v", m)
	}

	// Lists by box, tag and acknowledgement.
	for _, tc := range []struct {
		f    domain.MessageFilter
		want int
	}{
		{domain.MessageFilter{Scope: north.ID, Box: domain.MessageAll}, 1},
		{domain.MessageFilter{Scope: domain.MissionScopeGlobal, Box: domain.MessageAll}, 0},
		{domain.MessageFilter{Scope: north.ID, Box: domain.MessageInbox, FunctionID: log}, 1},
		{domain.MessageFilter{Scope: north.ID, Box: domain.MessageInbox, FunctionID: domain.AllPermissionsFunctionID}, 0},
		{domain.MessageFilter{Scope: north.ID, Box: domain.MessageSent, FunctionID: domain.AllPermissionsFunctionID}, 1},
		{domain.MessageFilter{Scope: north.ID, Box: domain.MessageAll, TagID: global.ID}, 0},
		{domain.MessageFilter{Scope: north.ID, Box: domain.MessageInbox, FunctionID: lead, Unacknowledged: true}, 1},
		{domain.MessageFilter{Scope: north.ID, Box: domain.MessageInbox, FunctionID: log, Unacknowledged: true}, 0},
	} {
		tc.f.Limit = 10
		if got := must[[]domain.Message](t)(repo.List(ctx, tc.f)); len(got) != tc.want {
			t.Errorf("List(%+v) = %d messages, want %d", tc.f, len(got), tc.want)
		}
	}

	// Each To receiver acknowledges once.
	m = must[domain.Message](t)(repo.Acknowledge(asActor(t, userBob), m.ID, lead, userBob))
	if rc, _ := m.Receiver(lead); rc.AcknowledgedAt == nil || rc.AcknowledgedBy != userBob {
		t.Fatalf("acknowledged %+v", rc)
	}

	if a, n := m.Acknowledgements(); a != 1 || n != 2 {
		t.Fatalf("acknowledgements %d/%d", a, n)
	}

	_, err := repo.Acknowledge(ctx, m.ID, lead, userCarol)
	wantErr(t, err, domain.ErrConflict)
	_, err = repo.Acknowledge(ctx, m.ID, log, userCarol)
	wantErr(t, err, domain.ErrNotFound)

	m = must[domain.Message](t)(repo.UpdateTags(ctx, m.ID, func(m *domain.Message) error {
		m.TagIDs = []string{global.ID, scoped.ID}
		return nil
	}))
	if len(m.TagIDs) != 2 || m.TagIDs[0] != global.ID {
		t.Fatalf("tags %v", m.TagIDs)
	}

	// The triggers back up the use case.
	write := func(sql string, args ...any) error {
		return pgx.BeginFunc(t.Context(), s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(t.Context(), `SELECT set_config('app.actor', 'mallory', true)`); err != nil {
				return err
			}

			_, err := tx.Exec(t.Context(), sql, args...)

			return err
		})
	}
	for _, sql := range []string{
		`UPDATE messages SET text = 'changed' WHERE id = $1::uuid`,
		`UPDATE messages SET priority = 1 WHERE id = $1::uuid`,
		`UPDATE messages SET deleted_at = now() WHERE id = $1::uuid`,
		`UPDATE message_receivers SET acknowledged_at = NULL, acknowledged_by = NULL WHERE message = $1::uuid AND kind = 'to' AND acknowledged_at IS NOT NULL`,
		`UPDATE message_receivers SET acknowledged_at = now(), acknowledged_by = 'x' WHERE message = $1::uuid AND kind = 'cc'`,
		`UPDATE message_receivers SET kind = 'cc' WHERE message = $1::uuid AND acknowledged_at IS NULL AND kind = 'to'`,
		`DELETE FROM message_receivers WHERE message = $1::uuid`,
	} {
		if err := write(sql, m.ID); err == nil {
			t.Errorf("%s: accepted", sql)
		}
	}

	if err := write(`UPDATE messages SET tags = '{}' WHERE id = $1::uuid`, m.ID); err != nil {
		t.Errorf("changing the tags: %v", err)
	}

	// Deleted tags are listed on request only.
	if err := tags.Delete(ctx, scoped.ID, func(domain.MessageTag) error { return nil }); err != nil {
		t.Fatal(err)
	}

	if list := must[[]domain.MessageTag](t)(tags.List(ctx, north.ID, true)); len(list) != 2 || !list[1].Deleted {
		t.Fatalf("tags with deleted %+v", list)
	}

	if list := must[[]domain.MessageTag](t)(tags.List(ctx, north.ID, false)); len(list) != 1 {
		t.Fatalf("active tags %+v", list)
	}
}
