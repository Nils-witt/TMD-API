package postgres_test

import (
	"slices"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
)

func TestUserFunctionsAndGrants(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	ctx := asActor(t, "admin")
	users := postgres.NewUserRepository(pool)
	userID := must[string](t)(users.Upsert(domain.WithActor(t.Context(), domain.SystemActor), domain.User{
		DirectoryID: "dir-a", Username: "alice", Groups: []domain.Group{{DN: "cn=medics", Name: "medics"}},
	}))
	groups := must[[]domain.Group](t)(postgres.NewGroupRepository(pool).List(t.Context()))
	medics := groups[0].ID

	repo := postgres.NewUserFunctionRepository(pool)
	fn := must[domain.UserFunction](t)(repo.Create(ctx, domain.UserFunction{Name: "Medic", Description: "d"}))
	if fn.Name != "Medic" || len(fn.Permissions) != 0 || len(fn.GroupIDs) != 0 || fn.CreatedBy != "admin" {
		t.Fatalf("created %+v", fn)
	}
	_, err := repo.Create(ctx, domain.UserFunction{Name: "medic"})
	wantErr(t, err, domain.ErrDuplicate)
	if !slices.Equal(fn.Views, domain.Views) || !slices.Equal(fn.ResponsivePages, domain.ResponsivePages) {
		t.Errorf("default views %v %v", fn.Views, fn.ResponsivePages)
	}
	if err := repo.SetViews(ctx, fn.ID, []string{domain.ViewResponsive}, []string{"map"}); err != nil {
		t.Fatal(err)
	}
	if got := must[domain.UserFunction](t)(repo.Get(t.Context(), fn.ID)); !slices.Equal(got.Views, []string{domain.ViewResponsive}) ||
		!slices.Equal(got.ResponsivePages, []string{"map"}) {
		t.Errorf("views %v %v", got.Views, got.ResponsivePages)
	}
	wantErr(t, repo.SetViews(ctx, "0196f3a0-0000-7000-8000-0000000000ff", domain.Views, nil), domain.ErrUserFunctionNotFound)

	if err := repo.SetPermissions(ctx, fn.ID, []string{domain.PermissionPatientsEdit, domain.PermissionMissionsView}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetGroups(ctx, fn.ID, []string{medics}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, repo.SetGroups(ctx, fn.ID, []string{"0196f3a0-0000-7000-8000-0000000000ff"}), domain.ErrInvalidReference)
	got := must[domain.UserFunction](t)(repo.Get(t.Context(), fn.ID))
	if !slices.Equal(got.Permissions, []string{domain.PermissionMissionsView, domain.PermissionPatientsEdit}) ||
		!slices.Equal(got.GroupIDs, []string{medics}) {
		t.Errorf("function %+v", got)
	}
	// Replacing keeps the unchanged grants and revokes the others.
	if err := repo.SetPermissions(ctx, fn.ID, []string{domain.PermissionPatientsEdit}); err != nil {
		t.Fatal(err)
	}
	if got := must[domain.UserFunction](t)(repo.Get(t.Context(), fn.ID)); !slices.Equal(got.Permissions, []string{domain.PermissionPatientsEdit}) {
		t.Errorf("after replacing %v", got.Permissions)
	}
	if list := must[[]domain.UserFunction](t)(repo.ForGroupNames(t.Context(), []string{"medics"})); len(list) != 1 || list[0].ID != fn.ID {
		t.Errorf("for medics %+v", list)
	}
	if list := must[[]domain.UserFunction](t)(repo.ForGroupNames(t.Context(), []string{"other"})); len(list) != 0 {
		t.Errorf("for other %+v", list)
	}
	renamed := must[domain.UserFunction](t)(repo.Update(ctx, fn.ID, func(f *domain.UserFunction) error {
		f.Name = "Paramedic"
		return nil
	}))
	if renamed.Name != "Paramedic" || renamed.Description != "d" {
		t.Errorf("renamed %+v", renamed)
	}

	grants := postgres.NewUserPermissionRepository(pool)
	if err := grants.ReplaceForUser(ctx, userID, []string{domain.PermissionAuditView, domain.PermissionWorkflowsView}); err != nil {
		t.Fatal(err)
	}
	if got := must[[]string](t)(grants.ForUsername(t.Context(), "alice")); !slices.Equal(got, []string{domain.PermissionAuditView, domain.PermissionWorkflowsView}) {
		t.Errorf("user grants %v", got)
	}
	if err := grants.ReplaceForUser(ctx, userID, nil); err != nil {
		t.Fatal(err)
	}
	if got := must[[]string](t)(grants.ForUser(t.Context(), userID)); len(got) != 0 {
		t.Errorf("after revoking %v", got)
	}

	sessions := postgres.NewSessionRepository(pool)
	s := must[domain.Session](t)(sessions.Create(t.Context(), domain.Session{
		Username: "alice", FunctionID: fn.ID, FunctionName: "Paramedic", ScopeName: domain.GlobalScopeName,
	}))
	admin := must[domain.Session](t)(sessions.Create(t.Context(), domain.Session{
		Username: "bob", FunctionID: domain.AllPermissionsFunctionID, FunctionName: domain.AllPermissionsFunctionName,
		ScopeName: domain.GlobalScopeName,
	}))
	if admin.FunctionID != domain.AllPermissionsFunctionID || s.ScopeID != "" || s.Ended() {
		t.Errorf("sessions %+v %+v", s, admin)
	}
	later := time.Now().Add(time.Hour)
	if err := sessions.Touch(t.Context(), s.ID, later, time.Minute); err != nil {
		t.Fatal(err)
	}
	if got := must[domain.Session](t)(sessions.Get(t.Context(), s.ID)); !got.LastSeen.After(s.LastSeen) {
		t.Errorf("not touched %+v", got)
	}
	if list := must[[]domain.Session](t)(sessions.ListActive(t.Context(), "")); len(list) != 2 {
		t.Errorf("active %+v", list)
	}

	// Deleting the function revokes its grants; its sessions are ended by
	// the use case.
	if err := repo.Delete(ctx, fn.ID); err != nil {
		t.Fatal(err)
	}
	_, err = repo.Get(t.Context(), fn.ID)
	wantErr(t, err, domain.ErrUserFunctionNotFound)
	if err := sessions.EndForFunction(t.Context(), fn.ID, domain.SessionFunctionRevoked, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := must[domain.Session](t)(sessions.Get(t.Context(), s.ID)); got.EndReason != domain.SessionFunctionRevoked {
		t.Errorf("not ended %+v", got)
	}
	if err := sessions.End(t.Context(), admin.ID, domain.SessionLogout, time.Now()); err != nil {
		t.Fatal(err)
	}
	if list := must[[]domain.Session](t)(sessions.ListActive(t.Context(), "")); len(list) != 0 {
		t.Errorf("active after ending %+v", list)
	}
}

// Changes record the session's user function and scope.
func TestChangeAttribution(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	ctx := domain.WithSession(asActor(t, "alice"), domain.Session{
		Username: "alice", FunctionID: "0196f3a0-0000-7000-8000-0000000000f1", FunctionName: "Operator",
	})
	m := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: "Fire"}))
	var fnID, fn, scopeID, scope string
	if err := s.pool.QueryRow(t.Context(), `SELECT created_function_id, created_function, created_scope_id, created_scope
FROM missions WHERE id = $1`, m.ID).Scan(&fnID, &fn, &scopeID, &scope); err != nil {
		t.Fatal(err)
	}
	if fnID != "0196f3a0-0000-7000-8000-0000000000f1" || fn != "Operator" || scopeID != "" || scope != domain.GlobalScopeName {
		t.Errorf("mission attribution %q %q %q %q", fnID, fn, scopeID, scope)
	}
	entries := must[[]domain.AuditEntry](t)(s.audit.List(t.Context(), domain.AuditFilter{EntityType: "missions", EntityID: m.ID, Limit: 5}))
	if len(entries) != 1 || entries[0].Function != "Operator" || entries[0].Scope != domain.GlobalScopeName {
		t.Errorf("audit %+v", entries)
	}
	// Without a session the attribution stays empty; the application's own
	// changes are the system's.
	other := must[domain.Mission](t)(s.missions.Create(asActor(t, "bob"), domain.Mission{OccurredEvent: "Flood"}))
	entries = must[[]domain.AuditEntry](t)(s.audit.List(t.Context(), domain.AuditFilter{EntityType: "missions", EntityID: other.ID, Limit: 5}))
	if len(entries) != 1 || entries[0].Function != "" {
		t.Errorf("audit without a session %+v", entries)
	}
	system := domain.WithPermissions(domain.WithActor(t.Context(), domain.SystemActor), domain.NewPermissionSet(domain.PermissionMissionsManage))
	sys := must[domain.Mission](t)(s.missions.Create(system, domain.Mission{OccurredEvent: "Storm"}))
	entries = must[[]domain.AuditEntry](t)(s.audit.List(t.Context(), domain.AuditFilter{EntityType: "missions", EntityID: sys.ID, Limit: 5}))
	if len(entries) != 1 || entries[0].Function != domain.SystemActor {
		t.Errorf("audit of the system %+v", entries)
	}
}
