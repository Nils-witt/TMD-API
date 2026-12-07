package postgres_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

func TestGroupPermissionRepository(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	ctx := asActor(t, userAlice)
	users := postgres.NewUserRepository(pool)

	ops := domain.Group{DN: "cn=ops,ou=groups", Name: "ops"}
	if _, err := users.Upsert(ctx, domain.User{DirectoryID: "a", Username: userAlice, Groups: []domain.Group{ops}}); err != nil {
		t.Fatal(err)
	}

	groups, err := postgres.NewGroupRepository(pool).List(ctx)
	if err != nil || len(groups) != 1 {
		t.Fatalf("groups %v, %v", groups, err)
	}

	opsID := groups[0].ID
	repo := postgres.NewGroupPermissionRepository(pool)

	if err := repo.ReplaceForGroup(t.Context(), opsID, []string{domain.PermissionMissionsHistorySearch}); !errors.Is(err, domain.ErrNoActor) {
		t.Fatalf("replace without actor: %v", err)
	}

	want := func(perms ...string) {
		t.Helper()

		if got, err := repo.ForGroup(ctx, opsID); err != nil || !slices.Equal(got, perms) {
			t.Errorf("ForGroup = %v, %v; want %v", got, err, perms)
		}

		if got, err := repo.ForGroupNames(ctx, []string{"ops", "unknown"}); err != nil || !slices.Equal(got, perms) {
			t.Errorf("ForGroupNames = %v, %v; want %v", got, err, perms)
		}
	}
	want()

	both := []string{domain.PermissionMissionsHistorySearch, domain.PermissionMissionsHistoryView}
	if err := repo.ReplaceForGroup(ctx, opsID, both); err != nil {
		t.Fatal(err)
	}

	want(both...)
	// Replacing with the same set changes nothing; a smaller one revokes.
	if err := repo.ReplaceForGroup(ctx, opsID, both); err != nil {
		t.Fatal(err)
	}

	if err := repo.ReplaceForGroup(ctx, opsID, []string{domain.PermissionMissionsHistoryView}); err != nil {
		t.Fatal(err)
	}

	want(domain.PermissionMissionsHistoryView)
	// Granting a revoked permission again works despite the old row.
	if err := repo.ReplaceForGroup(ctx, opsID, both); err != nil {
		t.Fatal(err)
	}

	want(both...)

	if got, err := repo.ForGroupNames(ctx, []string{"other"}); err != nil || len(got) != 0 {
		t.Errorf("other group = %v, %v", got, err)
	}

	// Every grant and revocation is in the audit log: 3 grants, 1 revocation.
	entries, err := postgres.NewAuditLogRepository(pool).List(ctx, domain.AuditFilter{EntityType: "group_permissions", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}

	actions := map[string]int{}

	for _, e := range entries {
		if e.Actor != userAlice {
			t.Errorf("audit actor %q", e.Actor)
		}

		actions[e.Action]++
	}

	if actions[domain.AuditCreate] != 3 || actions[domain.AuditDelete] != 1 {
		t.Errorf("audit actions %v", actions)
	}
}

// backdate makes the mission id look closed two days ago. The triggers are
// disabled, else entity_meta would keep updated_at.
func backdate(t *testing.T, s services, id string) {
	t.Helper()

	for _, sql := range []string{
		`ALTER TABLE missions DISABLE TRIGGER USER`,
		`UPDATE missions SET updated_at = now() - interval '2 days' WHERE id = '` + id + `'`,
		`ALTER TABLE missions ENABLE TRIGGER USER`,
	} {
		if _, err := s.pool.Exec(t.Context(), sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
}

func TestClosedMissionPermissions(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	ctx := asActor(t, userAlice)
	full := domain.WithPermissions(ctx, domain.NewPermissionSet(domain.PermissionMissionsHistoryView, domain.PermissionMissionsManage))

	old := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: "Old fire"}))
	entry, _ := must2(t)(s.logbook.CreateEntry(ctx, domain.LogEntry{MissionID: old.ID, Text: textArrived}, nil))
	task := must[domain.Task](t)(s.tasks.Create(ctx, domain.Task{MissionID: old.ID, Name: "Secure area"}))
	must[domain.Mission](t)(s.missions.Update(ctx, old.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionClosed)}))
	backdate(t, s, old.ID)
	recent := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: "New fire"}))
	must[domain.Mission](t)(s.missions.Update(ctx, recent.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionClosed)}))

	none := ctx
	search := domain.WithPermissions(ctx, domain.NewPermissionSet(domain.PermissionMissionsHistorySearch, domain.PermissionMissionsManage))
	searchIDs := func(ctx context.Context) []string {
		t.Helper()

		page, err := s.missions.Search(ctx, domain.MissionSearch{})
		if err != nil {
			t.Fatal(err)
		}

		ids := []string{}
		for _, m := range page.Missions {
			ids = append(ids, m.ID)
		}

		slices.Sort(ids)

		return ids
	}
	both := []string{old.ID, recent.ID}
	slices.Sort(both)

	if got := searchIDs(none); !slices.Equal(got, []string{recent.ID}) {
		t.Errorf("search without permission = %v", got)
	}

	if got := searchIDs(search); !slices.Equal(got, both) {
		t.Errorf("search with %s = %v", domain.PermissionMissionsHistorySearch, got)
	}

	if got := searchIDs(full); !slices.Equal(got, both) {
		t.Errorf("search with %s = %v", domain.PermissionMissionsHistoryView, got)
	}

	historic := domain.MissionFilter{IncludeClosed: true}
	if _, _, err := s.missions.List(none, historic); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("historic without permission: %v", err)
	}

	if list, _, err := s.missions.List(search, historic); err != nil || len(list) != 2 {
		t.Errorf("historic with search = %d, %v", len(list), err)
	}

	// Details and linked data need missions.closed.view, writes fail with
	// 403 before 409.
	forbiddenWithout := func(name string, call func(context.Context) error) {
		t.Helper()

		for _, set := range []domain.PermissionSet{domain.NewPermissionSet(), domain.NewPermissionSet(domain.PermissionMissionsHistorySearch)} {
			if err := call(domain.WithPermissions(ctx, set)); !errors.Is(err, domain.ErrForbidden) {
				t.Errorf("%s without view (%v): %v", name, set.Names(), err)
			}
		}

		if err := call(full); errors.Is(err, domain.ErrForbidden) {
			t.Errorf("%s with view: %v", name, err)
		}
	}
	forbiddenWithout("get mission", func(c context.Context) error { _, err := s.missions.Get(c, old.ID); return err })
	forbiddenWithout("update mission", func(c context.Context) error {
		_, err := s.missions.Update(c, old.ID, usecase.MissionPatch{OccurredEvent: usecase.Set("x")})
		return err
	})
	forbiddenWithout("list entries", func(c context.Context) error {
		_, _, err := s.logbook.ListEntries(c, domain.LogFilter{MissionID: old.ID})
		return err
	})
	forbiddenWithout("list files", func(c context.Context) error {
		_, _, err := s.logbook.ListFiles(c, domain.LogFilter{MissionID: old.ID})
		return err
	})
	forbiddenWithout("get entry", func(c context.Context) error { _, err := s.logbook.GetEntry(c, entry.ID); return err })
	forbiddenWithout("revoke entry", func(c context.Context) error {
		_, err := s.logbook.RevokeEntry(c, entry.ID, "wrong")
		return err
	})
	forbiddenWithout("list tasks", func(c context.Context) error {
		_, _, err := s.tasks.List(c, domain.TaskFilter{MissionID: old.ID})
		return err
	})
	forbiddenWithout("get task", func(c context.Context) error { _, err := s.tasks.Get(c, task.ID); return err })
	forbiddenWithout("mark task done", func(c context.Context) error { _, err := s.tasks.MarkDone(c, task.ID); return err })

	// With view, writes still fail because the mission is closed.
	if _, err := s.tasks.MarkDone(full, task.ID); !errors.Is(err, domain.ErrMissionClosed) {
		t.Errorf("task write with view: %v", err)
	}
	// A mission closed recently needs no permission.
	if _, err := s.missions.Get(none, recent.ID); err != nil {
		t.Errorf("recent closed mission: %v", err)
	}
}

// Missions closed long ago come without their details, and cannot be found
// or ordered by them, unless the caller has missions.closed.details.
func TestClosedMissionDetails(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	ctx := asActor(t, userAlice)
	withDetails := func(m domain.Mission) domain.Mission {
		m.Address = domain.Address{Street: "Dummystr", City: "Dummytown", Coordinates: &domain.Coordinates{Lat: 50.7, Lon: 7.1}}
		m.Callee, m.CalleePhone = "Dummy Caller", "+49-000-DUMMY"

		return m
	}
	old := must[domain.Mission](t)(s.missions.Create(ctx, withDetails(domain.Mission{OccurredEvent: "Old fire"})))
	must[domain.Mission](t)(s.missions.Update(ctx, old.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionClosed)}))
	backdate(t, s, old.ID)
	recent := must[domain.Mission](t)(s.missions.Create(ctx, withDetails(domain.Mission{OccurredEvent: "New fire"})))
	must[domain.Mission](t)(s.missions.Update(ctx, recent.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionClosed)}))

	searchOnly := domain.WithPermissions(ctx, domain.NewPermissionSet(domain.PermissionMissionsHistorySearch, domain.PermissionMissionsManage))
	details := domain.WithPermissions(ctx, domain.NewPermissionSet(domain.PermissionMissionsHistoryDetails, domain.PermissionMissionsManage))
	view := domain.WithPermissions(ctx, domain.NewPermissionSet(domain.PermissionMissionsHistoryView, domain.PermissionMissionsManage))

	// byID searches with q and returns the matches by ID.
	byID := func(ctx context.Context, q domain.MissionSearch) map[string]domain.Mission {
		t.Helper()

		page, err := s.missions.Search(ctx, q)
		if err != nil {
			t.Fatal(err)
		}

		if page.Total != len(page.Missions) {
			t.Errorf("total %d for %d missions", page.Total, len(page.Missions))
		}

		out := map[string]domain.Mission{}
		for _, m := range page.Missions {
			out[m.ID] = m
		}

		return out
	}
	hidden := func(m domain.Mission) bool {
		return m.DetailsHidden && m.Callee == "" && m.CalleePhone == "" && m.Address == (domain.Address{})
	}

	got := byID(searchOnly, domain.MissionSearch{})
	if len(got) != 2 || !hidden(got[old.ID]) || got[old.ID].OccurredEvent != "Old fire" {
		t.Errorf("old mission with search only = %+v", got[old.ID])
	}

	if r := got[recent.ID]; r.DetailsHidden || r.Callee != "Dummy Caller" {
		t.Errorf("recent mission with search only = %+v", r)
	}

	for _, ctx := range []context.Context{details, view} {
		if o := byID(ctx, domain.MissionSearch{})[old.ID]; o.DetailsHidden || o.Callee != "Dummy Caller" || o.Address.Street != "Dummystr" {
			t.Errorf("old mission with %v = %+v", domain.PermissionsFrom(ctx).Names(), o)
		}
	}

	// Detail filters only match visible details; other filters still match.
	for _, q := range []domain.MissionSearch{
		{Callee: "dummy"}, {Callee: "000-DUMMY"}, {Street: "dummystr"}, {City: "dummytown"}, {Text: "dummy caller"},
	} {
		if got := byID(searchOnly, q); len(got) != 1 || got[recent.ID].ID == "" {
			t.Errorf("%+v with search only matched %d missions, want the recent one", q, len(got))
		}

		if got := byID(details, q); len(got) != 2 {
			t.Errorf("%+v with details matched %d missions, want 2", q, len(got))
		}
	}

	if got := byID(searchOnly, domain.MissionSearch{Text: "old fire"}); len(got) != 1 || !hidden(got[old.ID]) {
		t.Errorf("event text search with search only = %v", got)
	}

	for _, sort := range []domain.MissionSort{domain.MissionSortCity, domain.MissionSortLocation} {
		if got := byID(searchOnly, domain.MissionSearch{Sort: sort}); len(got) != 2 {
			t.Errorf("sort %s with search only = %d missions", sort, len(got))
		}
	}

	historic := domain.MissionFilter{IncludeClosed: true}
	for ctx, wantHidden := range map[context.Context]bool{searchOnly: true, details: false} {
		list, _, err := s.missions.List(ctx, historic)
		if err != nil {
			t.Fatal(err)
		}

		for _, m := range list {
			if m.ID == old.ID && hidden(m) != wantHidden {
				t.Errorf("historic list %v: old mission %+v, want hidden %v", domain.PermissionsFrom(ctx).Names(), m, wantHidden)
			}

			if m.ID == recent.ID && m.DetailsHidden {
				t.Errorf("historic list: recent mission hidden")
			}
		}
	}
}

func must2(t *testing.T) func(domain.LogEntry, []domain.LogFile, error) (domain.LogEntry, []domain.LogFile) {
	t.Helper()

	return func(e domain.LogEntry, f []domain.LogFile, err error) (domain.LogEntry, []domain.LogFile) {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}

		return e, f
	}
}
