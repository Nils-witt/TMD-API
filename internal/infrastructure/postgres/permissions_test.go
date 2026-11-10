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
	ctx := asActor(t, "alice")
	users := postgres.NewUserRepository(pool)
	ops := domain.Group{DN: "cn=ops,ou=groups", Name: "ops"}
	if _, err := users.Upsert(ctx, domain.User{DirectoryID: "a", Username: "alice", Groups: []domain.Group{ops}}); err != nil {
		t.Fatal(err)
	}
	groups, err := postgres.NewGroupRepository(pool).List(ctx)
	if err != nil || len(groups) != 1 {
		t.Fatalf("groups %v, %v", groups, err)
	}
	opsID := groups[0].ID
	repo := postgres.NewGroupPermissionRepository(pool)

	if err := repo.ReplaceForGroup(t.Context(), opsID, []string{domain.PermissionMissionsClosedSearch}); !errors.Is(err, domain.ErrNoActor) {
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
	both := []string{domain.PermissionMissionsClosedSearch, domain.PermissionMissionsClosedView}
	if err := repo.ReplaceForGroup(ctx, opsID, both); err != nil {
		t.Fatal(err)
	}
	want(both...)
	// Replacing with the same set changes nothing; a smaller one revokes.
	if err := repo.ReplaceForGroup(ctx, opsID, both); err != nil {
		t.Fatal(err)
	}
	if err := repo.ReplaceForGroup(ctx, opsID, []string{domain.PermissionMissionsClosedView}); err != nil {
		t.Fatal(err)
	}
	want(domain.PermissionMissionsClosedView)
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
		if e.Actor != "alice" {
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
	ctx := asActor(t, "alice")
	full := domain.WithPermissions(ctx, domain.NewPermissionSet(domain.PermissionMissionsClosedView))

	old := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: "Old fire"}))
	entry, _ := must2(t)(s.logbook.CreateEntry(ctx, domain.LogEntry{MissionID: old.ID, Text: "Arrived"}, nil))
	task := must[domain.Task](t)(s.tasks.Create(ctx, domain.Task{MissionID: old.ID, Name: "Secure area"}))
	must[domain.Mission](t)(s.missions.Update(ctx, old.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionClosed)}))
	backdate(t, s, old.ID)
	recent := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: "New fire"}))
	must[domain.Mission](t)(s.missions.Update(ctx, recent.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionClosed)}))

	none := ctx
	search := domain.WithPermissions(ctx, domain.NewPermissionSet(domain.PermissionMissionsClosedSearch))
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
		t.Errorf("search with %s = %v", domain.PermissionMissionsClosedSearch, got)
	}
	if got := searchIDs(full); !slices.Equal(got, both) {
		t.Errorf("search with %s = %v", domain.PermissionMissionsClosedView, got)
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
		for _, set := range []domain.PermissionSet{domain.NewPermissionSet(), domain.NewPermissionSet(domain.PermissionMissionsClosedSearch)} {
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
	forbiddenWithout("mark task done", func(c context.Context) error { _, err := s.tasks.SetDone(c, task.ID, true); return err })

	// With view, writes still fail because the mission is closed.
	if _, err := s.tasks.SetDone(full, task.ID, true); !errors.Is(err, domain.ErrMissionClosed) {
		t.Errorf("task write with view: %v", err)
	}
	// A mission closed recently needs no permission.
	if _, err := s.missions.Get(none, recent.ID); err != nil {
		t.Errorf("recent closed mission: %v", err)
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
