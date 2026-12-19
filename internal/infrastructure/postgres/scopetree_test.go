package postgres_test

import (
	"context"
	"slices"
	"testing"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/usecase"
)

func TestScopeTree(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	ctx := asActor(t, userAlice)
	sub := func(name, parent string) (domain.CatalogEntry, error) {
		return s.scopes.CreateEntry(ctx, domain.CatalogEntry{Name: name, ParentID: parent})
	}

	// A chain of MaxScopeDepth levels; a sixth is refused.
	chain := []domain.CatalogEntry{must[domain.CatalogEntry](t)(sub("L1", ""))}
	for _, name := range []string{"L2", "L3", "L4", "L5"} {
		chain = append(chain, must[domain.CatalogEntry](t)(sub(name, chain[len(chain)-1].ID)))
	}

	if len(chain) != domain.MaxScopeDepth {
		t.Fatalf("chain of %d", len(chain))
	}

	if got := must[domain.CatalogEntry](t)(s.scopes.Get(ctx, chain[1].ID)); got.ParentID != chain[0].ID ||
		got.Type != domain.ScopeTypeProduction {
		t.Errorf("sub scope %+v", got)
	}

	_, err := sub("L6", chain[4].ID)
	wantErr(t, err, domain.ErrInvalid)
	_, err = sub("Orphan", missingID)
	wantErr(t, err, domain.ErrInvalidReference)

	// The type is the parent's: a new sub scope takes it, another is refused.
	drill := must[domain.CatalogEntry](t)(s.scopes.CreateEntry(ctx, domain.CatalogEntry{Name: "Drill", Type: domain.ScopeTypeTraining}))

	room := must[domain.CatalogEntry](t)(sub("Room", drill.ID))
	if room.Type != domain.ScopeTypeTraining {
		t.Errorf("inherited type %q", room.Type)
	}

	_, err = s.scopes.CreateEntry(ctx, domain.CatalogEntry{Name: "Live", Type: domain.ScopeTypeProduction, ParentID: drill.ID})
	wantErr(t, err, domain.ErrInvalid)
	_, err = s.scopes.UpdateEntry(ctx, room.ID, usecase.CatalogPatch{ParentID: usecase.Set(chain[0].ID)})
	wantErr(t, err, domain.ErrInvalid)

	// No cycles: neither the scope itself nor one below it.
	for _, parent := range []string{chain[2].ID, chain[3].ID} {
		_, err = s.scopes.UpdateEntry(ctx, chain[2].ID, usecase.CatalogPatch{ParentID: usecase.Set(parent)})
		wantErr(t, err, domain.ErrInvalid)
	}

	// A moved scope takes its sub scopes along, which must still fit.
	side := must[domain.CatalogEntry](t)(sub("Side", ""))
	leaf := must[domain.CatalogEntry](t)(sub("Leaf", side.ID))
	_, err = s.scopes.UpdateEntry(ctx, side.ID, usecase.CatalogPatch{ParentID: usecase.Set(chain[3].ID)})
	wantErr(t, err, domain.ErrInvalid)

	moved := must[domain.CatalogEntry](t)(s.scopes.UpdateEntry(ctx, side.ID, usecase.CatalogPatch{ParentID: usecase.Set(chain[2].ID)}))
	if moved.ParentID != chain[2].ID {
		t.Errorf("moved %+v", moved)
	}

	tree := postgres.NewCatalogRepository(s.pool)
	below := must[[]string](t)(tree.SubScopes(ctx, chain[1].ID))
	slices.Sort(below)

	want := []string{chain[2].ID, chain[3].ID, chain[4].ID, side.ID, leaf.ID}
	slices.Sort(want)

	if !slices.Equal(below, want) {
		t.Errorf("sub scopes %v, want %v", below, want)
	}

	// Back to the top level; then a scope with sub scopes cannot be deleted.
	top := must[domain.CatalogEntry](t)(s.scopes.UpdateEntry(ctx, side.ID, usecase.CatalogPatch{ParentID: usecase.Set("")}))
	if top.ParentID != "" {
		t.Errorf("top level %+v", top)
	}

	wantErr(t, s.scopes.Delete(ctx, side.ID), domain.ErrConflict)

	if err := s.scopes.Delete(ctx, leaf.ID); err != nil {
		t.Fatal(err)
	}

	if err := s.scopes.Delete(ctx, side.ID); err != nil {
		t.Errorf("deleting a scope without sub scopes: %v", err)
	}

	_, err = s.groups.UpdateEntry(ctx, must[domain.CatalogEntry](t)(s.groups.Create(ctx, "Group")).ID,
		usecase.CatalogPatch{ParentID: usecase.Set(chain[0].ID)})
	wantErr(t, err, domain.ErrInvalid)
}

func TestScopeTreeVisibility(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	admin := asActor(t, userAlice)
	parent := must[domain.CatalogEntry](t)(s.scopes.Create(admin, "Event"))
	child := must[domain.CatalogEntry](t)(s.scopes.CreateEntry(admin, domain.CatalogEntry{Name: "Stage", ParentID: parent.ID}))
	other := must[domain.CatalogEntry](t)(s.scopes.Create(admin, "Other"))

	inParent := must[domain.Mission](t)(s.missions.Create(admin, domain.Mission{OccurredEvent: "A", ScopeID: parent.ID}))
	inChild := must[domain.Mission](t)(s.missions.Create(admin, domain.Mission{OccurredEvent: "B", ScopeID: child.ID}))
	must[domain.Mission](t)(s.missions.Create(admin, domain.Mission{OccurredEvent: "C", ScopeID: other.ID}))
	must[domain.Mission](t)(s.missions.Create(admin, domain.Mission{OccurredEvent: "D"}))

	tree := postgres.NewCatalogRepository(s.pool)
	session := func(scope string) context.Context {
		if scope == "" {
			return admin
		}

		return domain.WithSession(admin, domain.Session{
			ID: "s", FunctionID: "f", ScopeID: scope, SubScopeIDs: must[[]string](t)(tree.SubScopes(admin, scope)),
		})
	}

	ids := func(ctx context.Context, filter string) []string {
		page := must[domain.MissionSearchPage](t)(s.missions.Search(ctx, domain.MissionSearch{Scope: filter}))

		var out []string
		for _, m := range page.Missions {
			out = append(out, m.ID)
		}

		slices.Sort(out)

		return out
	}

	both := []string{inParent.ID, inChild.ID}
	slices.Sort(both)

	for _, c := range []struct {
		name        string
		session     string // "" for no session
		filter      string
		want        []string
		description string
	}{
		{"parent session", parent.ID, "", both, "own scope and the one below"},
		{"parent filter", "", parent.ID, both, "a filter includes sub scopes"},
		{"child session", child.ID, "", []string{inChild.ID}, "not the parent's"},
		{"narrowed", parent.ID, child.ID, []string{inChild.ID}, "a sub scope of the session"},
		{"outside", child.ID, parent.ID, nil, "a scope above the session"},
		{"global", parent.ID, domain.MissionScopeGlobal, nil, "Global is no sub scope"},
	} {
		if got := ids(session(c.session), c.filter); !slices.Equal(got, c.want) {
			t.Errorf("%s (%s): %v, want %v", c.name, c.description, got, c.want)
		}
	}

	// A session creates missions in its scope or below it, nowhere else.
	ctx := session(parent.ID)
	if m := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: "E"})); m.ScopeID != parent.ID {
		t.Errorf("default scope %q", m.ScopeID)
	}

	if m := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: "F", ScopeID: child.ID})); m.ScopeID != child.ID {
		t.Errorf("sub scope %q", m.ScopeID)
	}

	_, err := s.missions.Create(ctx, domain.Mission{OccurredEvent: "G", ScopeID: other.ID})
	wantErr(t, err, domain.ErrInvalidReference)
}
