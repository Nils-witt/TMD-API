package usecase_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

const medicID = "0196f3a0-0000-7000-8000-0000000000f1"

type noGrants struct{}

func (noGrants) ForGroupNames(context.Context, []string) ([]string, error) { return nil, nil }
func (noGrants) ForGroup(context.Context, string) ([]string, error)        { return nil, nil }
func (noGrants) ReplaceForGroup(context.Context, string, []string) error   { return nil }

// oneFunction lets the members of group "medics" choose the medic function.
type oneFunction struct{ usecase.UserFunctionRepository }

func (oneFunction) ForGroupNames(_ context.Context, names []string) ([]domain.UserFunction, error) {
	if !slices.Contains(names, "medics") {
		return nil, nil
	}

	return []domain.UserFunction{{ID: medicID, Name: "Medic", Permissions: []string{domain.PermissionPatientsEdit}}}, nil
}

type sessionStore struct {
	mu   sync.Mutex
	byID map[string]domain.Session
}

func (s *sessionStore) Create(_ context.Context, sess domain.Session) (domain.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess.ID = "0196f3a0-0000-7000-8000-000000005001"
	sess.LastSeen = time.Now()
	s.byID[sess.ID] = sess

	return sess, nil
}

func (s *sessionStore) Get(_ context.Context, id string) (domain.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess, ok := s.byID[id]
	if !ok {
		return domain.Session{}, domain.ErrNotFound
	}

	return sess, nil
}

func (s *sessionStore) Touch(context.Context, string, time.Time, time.Duration) error { return nil }

func (s *sessionStore) End(_ context.Context, id string, reason domain.SessionEndReason, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess := s.byID[id]
	sess.EndedAt, sess.EndReason = &now, reason
	s.byID[id] = sess

	return nil
}

func (s *sessionStore) EndForFunction(context.Context, string, domain.SessionEndReason, time.Time) error {
	return nil
}

func (s *sessionStore) ListActive(_ context.Context, username string) ([]domain.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []domain.Session

	for _, sess := range s.byID {
		if !sess.Ended() && (username == "" || sess.Username == username) {
			out = append(out, sess)
		}
	}

	return out, nil
}

// setLastSeen moves a session's last use back by ago.
func (s *sessionStore) setLastSeen(id string, ago time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess := s.byID[id]
	sess.LastSeen = time.Now().Add(-ago)
	s.byID[id] = sess
}

func newIdentity(idle time.Duration) (*usecase.IdentityService, *sessionStore) {
	store := &sessionStore{byID: map[string]domain.Session{}}

	return usecase.NewIdentityService(usecase.IdentityDeps{
		AdminGroup: groupAdmins, Grants: noGrants{}, Functions: oneFunction{}, Sessions: store, IdleTimeout: idle,
	}), store
}

func wantEnded(t *testing.T, err error, reason domain.SessionEndReason) {
	t.Helper()

	var ended domain.SessionEndedError
	if !errors.As(err, &ended) || ended.Reason != reason {
		t.Fatalf("error = %v, want session ended (%s)", err, reason)
	}
}

func TestIdentity_Sessions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	id, store := newIdentity(30 * time.Minute)
	medic := domain.Principal{Username: userAlice, Groups: []string{"medics"}}

	// Without a function to choose, there is no session.
	if _, _, err := id.StartSession(ctx, domain.Principal{Username: userBob}, usecase.SessionChoice{FunctionID: medicID}, ""); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("start without function: %v", err)
	}

	if _, _, err := id.StartSession(ctx, medic, usecase.SessionChoice{FunctionID: domain.AllPermissionsFunctionID}, ""); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("non-admin All permissions: %v", err)
	}

	if _, _, err := id.StartSession(ctx, medic, usecase.SessionChoice{FunctionID: medicID, ScopeID: "0196f3a0-0000-7000-8000-0000000000aa"}, ""); !errors.Is(err, domain.ErrInvalidReference) {
		t.Fatalf("unknown scope: %v", err)
	}

	sess, a, err := id.StartSession(ctx, medic, usecase.SessionChoice{FunctionID: medicID, ScopeID: domain.MissionScopeGlobal}, "ua")
	if err != nil {
		t.Fatal(err)
	}

	if !a.Permissions.Has(domain.PermissionPatientsView) || a.Permissions.Has(domain.PermissionMissionsView) || sess.ScopeName != domain.GlobalScopeName {
		t.Errorf("access %v, session %+v", a.Permissions.Names(), sess)
	}
	// Another user cannot use it.
	_, err = id.Access(ctx, domain.Principal{Username: "carol", Groups: []string{"medics"}}, sess.ID)
	wantEnded(t, err, domain.SessionInvalid)

	// Listing ends idle sessions that are never used again.
	if list, err := id.OwnSessions(ctx, medic); err != nil || len(list) != 1 {
		t.Fatalf("own sessions = %v, %v; want 1", list, err)
	}

	store.setLastSeen(sess.ID, time.Hour)

	if list, err := id.OwnSessions(ctx, medic); err != nil || len(list) != 0 {
		t.Fatalf("own sessions after idling = %v, %v; want none", list, err)
	}

	if got, _ := store.Get(ctx, sess.ID); got.EndReason != domain.SessionIdle {
		t.Errorf("idle session end reason %q", got.EndReason)
	}

	// Idle sessions end.
	_, err = id.Access(ctx, medic, sess.ID)
	wantEnded(t, err, domain.SessionIdle)
	_, err = id.Access(ctx, medic, sess.ID)
	wantEnded(t, err, domain.SessionIdle)

	// Losing the function's group ends the session.
	sess, _, err = id.StartSession(ctx, medic, usecase.SessionChoice{FunctionID: medicID}, "")
	if err != nil {
		t.Fatal(err)
	}

	_, err = id.Access(ctx, domain.Principal{Username: userAlice}, sess.ID)
	wantEnded(t, err, domain.SessionFunctionRevoked)
}

func TestIdentity_Admin(t *testing.T) {
	t.Parallel()

	id, _ := newIdentity(0)
	admin := domain.Principal{Username: "root", Groups: []string{groupAdmins}}

	a, err := id.Access(t.Context(), admin, "")
	if err != nil {
		t.Fatal(err)
	}
	// Every personal permission, the historic ones only with a function.
	if !a.Permissions.Has(domain.PermissionAuditView) || a.Permissions.Has(domain.PermissionMissionsHistoryView) || a.Permissions.Has(domain.PermissionMissionsView) {
		t.Errorf("admin without session %v", a.Permissions.Names())
	}

	_, a, err = id.StartSession(t.Context(), admin, usecase.SessionChoice{FunctionID: domain.AllPermissionsFunctionID}, "")
	if err != nil {
		t.Fatal(err)
	}

	if !a.Permissions.Has(domain.PermissionMissionsHistoryView) || !a.Permissions.Has(domain.PermissionUnitsManage) {
		t.Errorf("admin as All permissions %v", a.Permissions.Names())
	}
}

func TestIdentity_TokenFunction(t *testing.T) {
	t.Parallel()

	id, _ := newIdentity(0)
	token := domain.Principal{Username: userAlice, Groups: []string{"medics"}, Token: &domain.TokenAuth{
		ID: "t", Scopes: []string{domain.PermissionPatientsView}, FunctionID: medicID,
	}}

	a, err := id.Access(t.Context(), token, "")
	if err != nil {
		t.Fatal(err)
	}

	if got := a.Permissions.Names(); !slices.Equal(got, []string{domain.PermissionPatientsView}) || a.Session == nil || a.Session.FunctionName != "Medic" {
		t.Errorf("token access %v %+v", got, a.Session)
	}
	// Without the function's group the token's requests fail.
	token.Groups = nil
	_, err = id.Access(t.Context(), token, "")
	wantEnded(t, err, domain.SessionFunctionRevoked)
}
