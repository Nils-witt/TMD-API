package postgres_test

import (
	"slices"
	"testing"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
)

// TestUserFunctionsAndGrants walks through user functions, user grants and
// sessions as one scenario: each subtest builds on the state the ones before
// left.
//
//nolint:paralleltest // subtests build on each other's state and run in order.
func TestUserFunctionsAndGrants(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	ctx := asActor(t, userAdmin)
	users := postgres.NewUserRepository(pool)
	userID := must[string](t)(users.Upsert(domain.WithActor(t.Context(), domain.SystemActor), domain.User{
		DirectoryID: dirAlice, Username: userAlice, Groups: []domain.Group{{DN: "cn=medics", Name: "medics"}},
	}))
	groups := must[[]domain.Group](t)(postgres.NewGroupRepository(pool).List(t.Context()))
	medics := groups[0].ID

	addUsers(t, pool, userBob)
	repo := postgres.NewUserFunctionRepository(pool)
	sessions := postgres.NewSessionRepository(pool)
	// The function and sessions the subtests share.
	var (
		fn                    domain.UserFunction
		session, adminSession domain.Session
	)

	t.Run("a function is created with every view and unique name", func(t *testing.T) {
		fn = must[domain.UserFunction](t)(repo.Create(ctx, domain.UserFunction{Name: fnMedic, Description: "d"}))
		if fn.Name != fnMedic || len(fn.Permissions) != 0 || len(fn.GroupIDs) != 0 || fn.CreatedBy != userAdmin {
			t.Fatalf("created %+v", fn)
		}

		_, err := repo.Create(ctx, domain.UserFunction{Name: userMedic})
		wantErr(t, err, domain.ErrDuplicate)

		if !slices.Equal(fn.Views, domain.Views) || !slices.Equal(fn.ResponsivePages, domain.ResponsivePages) {
			t.Errorf("default views %v %v", fn.Views, fn.ResponsivePages)
		}
	})

	t.Run("the views are replaced", func(t *testing.T) {
		if err := repo.SetViews(ctx, fn.ID, []string{domain.ViewResponsive}, []string{"map"}); err != nil {
			t.Fatal(err)
		}

		if got := must[domain.UserFunction](t)(repo.Get(ctx, fn.ID)); !slices.Equal(got.Views, []string{domain.ViewResponsive}) ||
			!slices.Equal(got.ResponsivePages, []string{"map"}) {
			t.Errorf("views %v %v", got.Views, got.ResponsivePages)
		}

		wantErr(t, repo.SetViews(ctx, missingID, domain.Views, nil), domain.ErrUserFunctionNotFound)
	})

	t.Run("permissions and groups are granted and replaced", func(t *testing.T) {
		if err := repo.SetPermissions(ctx, fn.ID, []string{domain.PermissionPatientsEdit, domain.PermissionMissionsView}); err != nil {
			t.Fatal(err)
		}

		if err := repo.SetGroups(ctx, fn.ID, []string{medics}); err != nil {
			t.Fatal(err)
		}

		wantErr(t, repo.SetGroups(ctx, fn.ID, []string{missingID}), domain.ErrInvalidReference)

		got := must[domain.UserFunction](t)(repo.Get(ctx, fn.ID))
		if !slices.Equal(got.Permissions, []string{domain.PermissionMissionsView, domain.PermissionPatientsEdit}) ||
			!slices.Equal(got.GroupIDs, []string{medics}) {
			t.Errorf("function %+v", got)
		}
		// Replacing keeps the unchanged grants and revokes the others.
		if err := repo.SetPermissions(ctx, fn.ID, []string{domain.PermissionPatientsEdit}); err != nil {
			t.Fatal(err)
		}

		if got := must[domain.UserFunction](t)(repo.Get(ctx, fn.ID)); !slices.Equal(got.Permissions, []string{domain.PermissionPatientsEdit}) {
			t.Errorf("after replacing %v", got.Permissions)
		}
	})

	t.Run("a group's members may choose its functions", func(t *testing.T) {
		if list := must[[]domain.UserFunction](t)(repo.ForGroupNames(ctx, []string{"medics"})); len(list) != 1 || list[0].ID != fn.ID {
			t.Errorf("for medics %+v", list)
		}

		if list := must[[]domain.UserFunction](t)(repo.ForGroupNames(ctx, []string{"other"})); len(list) != 0 {
			t.Errorf("for other %+v", list)
		}
	})

	t.Run("a rename keeps the other fields", func(t *testing.T) {
		renamed := must[domain.UserFunction](t)(repo.Update(ctx, fn.ID, func(f *domain.UserFunction) error {
			f.Name = "Paramedic"
			return nil
		}))
		if renamed.Name != "Paramedic" || renamed.Description != "d" {
			t.Errorf("renamed %+v", renamed)
		}
	})

	t.Run("a user's own grants are replaced", func(t *testing.T) {
		grants := postgres.NewUserPermissionRepository(pool)
		if err := grants.ReplaceForUser(ctx, userID, []string{domain.PermissionAuditView, domain.PermissionWorkflowsView}); err != nil {
			t.Fatal(err)
		}

		if got := must[[]string](t)(grants.ForUsername(ctx, userAlice)); !slices.Equal(got, []string{domain.PermissionAuditView, domain.PermissionWorkflowsView}) {
			t.Errorf("user grants %v", got)
		}

		if err := grants.ReplaceForUser(ctx, userID, nil); err != nil {
			t.Fatal(err)
		}

		if got := must[[]string](t)(grants.ForUser(ctx, userID)); len(got) != 0 {
			t.Errorf("after revoking %v", got)
		}
	})

	t.Run("sessions are created and touched", func(t *testing.T) {
		session = must[domain.Session](t)(sessions.Create(ctx, domain.Session{
			Username: userAlice, FunctionID: fn.ID, FunctionName: "Paramedic", ScopeName: domain.GlobalScopeName,
		}))

		adminSession = must[domain.Session](t)(sessions.Create(ctx, domain.Session{
			Username: userBob, FunctionID: domain.AllPermissionsFunctionID, FunctionName: domain.AllPermissionsFunctionName,
			ScopeName: domain.GlobalScopeName,
		}))
		if adminSession.FunctionID != domain.AllPermissionsFunctionID || session.ScopeID != "" || session.Ended() {
			t.Errorf("sessions %+v %+v", session, adminSession)
		}

		later := time.Now().Add(time.Hour)
		if err := sessions.Touch(ctx, session.ID, later, time.Minute); err != nil {
			t.Fatal(err)
		}

		if got := must[domain.Session](t)(sessions.Get(ctx, session.ID)); !got.LastSeen.After(session.LastSeen) {
			t.Errorf("not touched %+v", got)
		}

		if list := must[[]domain.Session](t)(sessions.ListActive(ctx, "")); len(list) != 2 {
			t.Errorf("active %+v", list)
		}
	})

	t.Run("deleting a function revokes its grants and its sessions end", func(t *testing.T) {
		// The use case ends the sessions.
		if err := repo.Delete(ctx, fn.ID); err != nil {
			t.Fatal(err)
		}

		_, err := repo.Get(ctx, fn.ID)
		wantErr(t, err, domain.ErrUserFunctionNotFound)

		if err := sessions.EndForFunction(ctx, fn.ID, domain.SessionFunctionRevoked, time.Now()); err != nil {
			t.Fatal(err)
		}

		if got := must[domain.Session](t)(sessions.Get(ctx, session.ID)); got.EndReason != domain.SessionFunctionRevoked {
			t.Errorf("not ended %+v", got)
		}

		if err := sessions.End(ctx, adminSession.ID, domain.SessionLogout, time.Now()); err != nil {
			t.Fatal(err)
		}

		if list := must[[]domain.Session](t)(sessions.ListActive(ctx, "")); len(list) != 0 {
			t.Errorf("active after ending %+v", list)
		}
	})
}

// Changes record the session's user function and scope.
func TestChangeAttribution(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	addUsers(t, s.pool, userAlice)
	operator := must[domain.UserFunction](t)(postgres.NewUserFunctionRepository(s.pool).Create(
		asActor(t, userAdmin), domain.UserFunction{Name: fnOperator}))
	ctx := domain.WithSession(asActor(t, userAlice), domain.Session{
		Username: userAlice, FunctionID: operator.ID, FunctionName: fnOperator,
	})
	m := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: eventFire}))

	var fnID, fn, scopeID, scope, byID, aliceID string
	if err := s.pool.QueryRow(t.Context(), `
SELECT m.created_function_id::text, m.created_function, coalesce(m.created_scope_id::text, ''), m.created_scope,
       m.created_by_id::text, u.id::text
FROM missions m, users u WHERE m.id = $1 AND u.username = $2`, m.ID, userAlice).Scan(&fnID, &fn, &scopeID, &scope, &byID, &aliceID); err != nil {
		t.Fatal(err)
	}

	if fnID != operator.ID || fn != fnOperator || scopeID != "" || scope != domain.GlobalScopeName || byID != aliceID {
		t.Errorf("mission attribution %q %q %q %q by %q", fnID, fn, scopeID, scope, byID)
	}

	entries := must[[]domain.AuditEntry](t)(s.audit.List(t.Context(), domain.AuditFilter{EntityType: entityMissions, EntityID: m.ID, Limit: 5}))
	if len(entries) != 1 || entries[0].FunctionID != operator.ID || entries[0].Function != fnOperator ||
		entries[0].ScopeID != "" || entries[0].Scope != domain.GlobalScopeName {
		t.Errorf("audit %+v", entries)
	}
	// Without a session the attribution stays empty; the application's own
	// changes are the system's.
	other := must[domain.Mission](t)(s.missions.Create(asActor(t, userBob), domain.Mission{OccurredEvent: "Flood"}))

	entries = must[[]domain.AuditEntry](t)(s.audit.List(t.Context(), domain.AuditFilter{EntityType: entityMissions, EntityID: other.ID, Limit: 5}))
	if len(entries) != 1 || entries[0].Function != "" {
		t.Errorf("audit without a session %+v", entries)
	}

	system := domain.WithPermissions(domain.WithActor(t.Context(), domain.SystemActor), domain.NewPermissionSet(domain.PermissionMissionsManage))
	sys := must[domain.Mission](t)(s.missions.Create(system, domain.Mission{OccurredEvent: "Storm"}))

	entries = must[[]domain.AuditEntry](t)(s.audit.List(t.Context(), domain.AuditFilter{EntityType: entityMissions, EntityID: sys.ID, Limit: 5}))
	if len(entries) != 1 || entries[0].Function != domain.SystemActor {
		t.Errorf("audit of the system %+v", entries)
	}
}
