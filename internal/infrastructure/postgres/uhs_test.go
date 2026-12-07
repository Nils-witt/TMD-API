package postgres_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// inSession returns ctx with a session of the function fn in the scope
// scopeID (empty for Global), limited to the UHS uhsID if set.
func inSession(ctx context.Context, fn, scopeID, uhsID string) context.Context {
	return domain.WithSession(ctx, domain.Session{ID: "s", FunctionID: fn, FunctionName: fn, ScopeID: scopeID, UHSID: uhsID})
}

// TestUHS walks through the UHS and the patients in them as one scenario:
// each subtest builds on the state the ones before left.
//
//nolint:paralleltest // subtests build on each other's state and run in order.
func TestUHS(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	sessions := postgres.NewSessionRepository(s.pool)
	uhsSvc := usecase.NewUHSService(postgres.NewUHSRepository(s.pool), sessions)
	patients := usecase.NewPatientService(postgres.NewPatientRepository(s.pool))
	functions := usecase.NewUserFunctionService(postgres.NewUserFunctionRepository(s.pool), postgres.NewGroupRepository(s.pool), sessions)

	admin := withPerms(t.Context(), userAdmin, domain.PermissionUHSManage, domain.PermissionPatientsManage)
	north := must[domain.CatalogEntry](t)(s.scopes.Create(admin, "North"))
	global := inSession(admin, domain.AllPermissionsFunctionID, "", "")
	inNorth := inSession(admin, domain.AllPermissionsFunctionID, north.ID, "")
	// The UHS, function, mission, patients and session the subtests share.
	var (
		tent, northTent, second domain.UHS
		fn                      domain.UserFunction
		mission                 domain.Mission
		jane, walkIn            domain.Patient
		inTent                  context.Context
	)

	t.Run("names are unique per scope", func(t *testing.T) {
		// The scope defaults to the session's.
		tent = must[domain.UHS](t)(uhsSvc.Create(global, domain.UHS{Name: " Tent ", Active: true}, false))
		if tent.Name != uhsTent || tent.ScopeID != "" || tent.FunctionID == "" || tent.CreatedBy != userAdmin {
			t.Fatalf("created %+v", tent)
		}

		_, err := uhsSvc.Create(global, domain.UHS{Name: "tent", Active: true}, false)
		wantErr(t, err, domain.ErrDuplicate)
		northTent = must[domain.UHS](t)(uhsSvc.Create(global, domain.UHS{Name: uhsTent, ScopeID: north.ID, Active: true}, true))
		_, err = uhsSvc.Create(withPerms(admin, userBob), domain.UHS{Name: "X"}, false)
		wantErr(t, err, domain.ErrForbidden)
	})

	t.Run("the list is the session scope's or every one's with uhs.manage", func(t *testing.T) {
		names := func(list []domain.UHS, err error) []string {
			t.Helper()

			if err != nil {
				t.Fatal(err)
			}

			var out []string
			for _, u := range list {
				out = append(out, u.ID)
			}

			return out
		}
		if got := names(uhsSvc.ListInScope(inNorth, usecase.UHSQuery{})); !slices.Equal(got, []string{northTent.ID}) {
			t.Errorf("north list %v", got)
		}

		if got := names(uhsSvc.ListAll(global, usecase.UHSQuery{})); len(got) != 2 {
			t.Errorf("all list %v", got)
		}
	})

	t.Run("each UHS has a fixed function whose name follows the UHS", func(t *testing.T) {
		// The function has patients.edit and the responsive UHS view only.
		fn = must[domain.UserFunction](t)(functions.Get(admin, tent.FunctionID))
		if fn.UHSID != tent.ID || fn.Name != uhsTent || !slices.Equal(fn.Permissions, []string{domain.PermissionPatientsEdit}) ||
			!slices.Equal(fn.Views, []string{domain.ViewResponsive}) || !slices.Equal(fn.ResponsivePages, []string{domain.ResponsivePageUHS}) {
			t.Fatalf("function %+v", fn)
		}

		_, err := functions.Update(admin, fn.ID, usecase.UserFunctionPatch{Name: usecase.Set(nameOther)})
		wantErr(t, err, domain.ErrInvalid)
		wantErr(t, functions.Delete(admin, fn.ID), domain.ErrConflict)
		_, err = functions.SetPermissions(admin, fn.ID, []string{domain.PermissionMissionsView})
		wantErr(t, err, domain.ErrInvalid)
		_, err = functions.SetViews(admin, fn.ID, domain.Views, nil)
		wantErr(t, err, domain.ErrInvalid)
		must[domain.UserFunction](t)(functions.SetPermissions(admin, fn.ID, []string{domain.PermissionPatientsView}))
		must[domain.UserFunction](t)(functions.SetPermissions(admin, fn.ID, []string{domain.PermissionPatientsEdit}))

		tent = must[domain.UHS](t)(uhsSvc.Update(admin, tent.ID, usecase.UHSPatch{Name: usecase.Set("Main tent")}))
		if got := must[domain.UserFunction](t)(functions.Get(admin, fn.ID)); got.Name != "Main tent" {
			t.Errorf("function name %q", got.Name)
		}
	})

	t.Run("dispatch assigns a mission's patient and moving ends the old stay", func(t *testing.T) {
		mission = must[domain.Mission](t)(s.missions.Create(global, domain.Mission{OccurredEvent: "Run", Status: domain.MissionOpen}))
		jane = must[domain.Patient](t)(patients.Create(global, domain.Patient{FirstName: firstNameJane}, []string{mission.ID}, ""))
		_, err := patients.AssignUHS(global, jane.ID, northTent.ID)
		wantErr(t, err, domain.ErrInvalidReference)
		second = must[domain.UHS](t)(uhsSvc.Create(global, domain.UHS{Name: "Second", Active: true}, false))
		jane = must[domain.Patient](t)(patients.AssignUHS(global, jane.ID, second.ID))

		jane = must[domain.Patient](t)(patients.AssignUHS(global, jane.ID, tent.ID))
		if cur := jane.CurrentStay(); cur == nil || cur.UHSID != tent.ID || cur.UHSName != "Main tent" || !cur.Inbound() {
			t.Fatalf("stay %+v", jane.Stay)
		}

		stays := must[[]domain.PatientStay](t)(patients.Stays(global, jane.ID))
		if len(stays) != 2 || stays[0].UHSID != tent.ID || stays[1].ReleasedAt == nil {
			t.Fatalf("stays %+v", stays)
		}
		// Assigning the current UHS again changes nothing.
		must[domain.Patient](t)(patients.AssignUHS(global, jane.ID, tent.ID))

		if n := len(must[[]domain.PatientStay](t)(patients.Stays(global, jane.ID))); n != 2 {
			t.Errorf("%d stays after a repeated assignment", n)
		}
		// The last mission may go while the patient is in an UHS.
		jane = must[domain.Patient](t)(patients.Unlink(global, jane.ID, mission.ID, "Walk-in"))
		if len(jane.Missions) != 0 || jane.ClosedAt != nil {
			t.Fatalf("walk-in %+v", jane)
		}
	})

	t.Run("an inactive UHS takes no patients and deleting needs it empty", func(t *testing.T) {
		second = must[domain.UHS](t)(uhsSvc.Update(admin, second.ID, usecase.UHSPatch{Active: usecase.Set(false)}))
		_, err := patients.AssignUHS(global, jane.ID, second.ID)
		wantErr(t, err, domain.ErrConflict)
		wantErr(t, uhsSvc.Delete(admin, tent.ID), domain.ErrConflict)
	})

	t.Run("an UHS session sees only the patients in its UHS", func(t *testing.T) {
		staff := withPerms(admin, userMedic, domain.PermissionPatientsEdit)
		inTent = inSession(staff, fn.ID, "", tent.ID) //nolint:fatcontext // the later subtests share this session on purpose

		walkIn = must[domain.Patient](t)(patients.Create(inTent, domain.Patient{LastName: lastNameDoe}, nil, tent.ID))
		if cur := walkIn.CurrentStay(); cur == nil || len(walkIn.Missions) != 0 || cur.Inbound() || cur.ArrivedBy != userMedic {
			t.Fatalf("walk-in %+v", walkIn)
		}

		_, err := patients.Create(inTent, domain.Patient{}, []string{mission.ID}, tent.ID)
		wantErr(t, err, domain.ErrForbidden)
		_, err = patients.Create(inTent, domain.Patient{}, nil, second.ID)
		wantErr(t, err, domain.ErrForbidden)
		_, err = patients.Create(global, domain.Patient{}, nil, "")
		wantErr(t, err, domain.ErrInvalidReference)
		other := must[domain.Patient](t)(patients.Create(global, domain.Patient{FirstName: nameOther},
			[]string{must[domain.Mission](t)(s.missions.Create(global, domain.Mission{OccurredEvent: "B", Status: domain.MissionOpen})).ID}, ""))

		list, _, err := patients.List(inTent, domain.PatientFilter{})
		if err != nil {
			t.Fatal(err)
		}

		if len(list) != 2 {
			t.Fatalf("UHS session lists %d patients", len(list))
		}

		_, err = patients.Get(inTent, other.ID)
		wantErr(t, err, domain.ErrNotFound)
		_, err = patients.ArriveUHS(inTent, other.ID)
		wantErr(t, err, domain.ErrNotFound)
		_, err = patients.ArriveUHS(global, other.ID)
		wantErr(t, err, domain.ErrNotFound)
	})

	t.Run("an inbound patient cannot be checked out", func(t *testing.T) {
		// It never arrived.
		_, err := patients.CheckoutUHS(inTent, jane.ID)
		wantErr(t, err, domain.ErrConflict)
	})

	t.Run("the UHS staff mark an inbound patient as arrived once", func(t *testing.T) {
		jane = must[domain.Patient](t)(patients.ArriveUHS(inTent, jane.ID))

		arrived := jane.CurrentStay()
		if arrived == nil || arrived.Inbound() || arrived.ArrivedBy != userMedic || arrived.ArrivedAt.Before(arrived.AssignedAt) {
			t.Fatalf("arrived %+v", jane.Stay)
		}

		again := must[domain.Patient](t)(patients.ArriveUHS(global, jane.ID)).CurrentStay()
		if !again.ArrivedAt.Equal(*arrived.ArrivedAt) || again.ArrivedBy != userMedic {
			t.Errorf("repeated arrival %+v", again)
		}

		if st := must[[]domain.PatientStay](t)(patients.Stays(global, jane.ID)); st[0].ArrivedAt == nil || st[1].ArrivedAt != nil {
			t.Errorf("stays after the arrival %+v", st)
		}

		err := pgx.BeginFunc(admin, s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(admin, `SELECT set_config('app.actor', 'test', true)`); err != nil {
				return err
			}

			_, err := tx.Exec(admin, `UPDATE patient_uhs SET arrived_at = now() WHERE id = $1`, arrived.ID)

			return err
		})
		if err == nil || !strings.Contains(err.Error(), "cannot change") {
			t.Errorf("changing an arrival: %v", err)
		}
	})

	t.Run("the UHS staff release a patient with a reason", func(t *testing.T) {
		_, err := patients.AssignUHS(inTent, walkIn.ID, tent.ID)
		wantErr(t, err, domain.ErrForbidden)

		if _, err := patients.Update(inTent, walkIn.ID, usecase.PatientPatch{FirstName: usecase.Set("John")}); err != nil {
			t.Fatal(err)
		}

		_, err = patients.ReleaseUHS(inTent, walkIn.ID, "")
		wantErr(t, err, domain.ErrInvalid)
		must[domain.Patient](t)(patients.ReleaseUHS(inTent, walkIn.ID, "Went home"))
		_, err = patients.Get(inTent, walkIn.ID)
		wantErr(t, err, domain.ErrNotFound)

		if st := must[[]domain.PatientStay](t)(patients.Stays(global, walkIn.ID)); len(st) != 1 || st[0].ReleaseReason != "Went home" {
			t.Errorf("released stays %+v", st)
		}

		if _, err := s.pool.Exec(admin, `DELETE FROM patient_uhs WHERE patient = $1`, walkIn.ID); err == nil {
			t.Error("the database deleted a stay")
		}
	})

	t.Run("a patient that was there leaves by a checkout", func(t *testing.T) {
		// The checkout keeps who did it and no reason, and is set once.
		leaving := must[domain.Patient](t)(patients.Create(inTent, domain.Patient{LastName: "Roe"}, nil, tent.ID))
		if out := must[domain.Patient](t)(patients.CheckoutUHS(inTent, leaving.ID)); out.CurrentStay() != nil {
			t.Errorf("checked out %+v", out.Stay)
		}

		_, err := patients.CheckoutUHS(global, leaving.ID)
		wantErr(t, err, domain.ErrNotFound)
		_, err = patients.Get(inTent, leaving.ID)
		wantErr(t, err, domain.ErrNotFound)

		st := must[[]domain.PatientStay](t)(patients.Stays(global, leaving.ID))
		if len(st) != 1 || st[0].CheckedOutBy != userMedic || st[0].ReleaseReason != "" || st[0].ReleasedAt == nil {
			t.Fatalf("checked-out stays %+v", st)
		}

		err = pgx.BeginFunc(admin, s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(admin, `SELECT set_config('app.actor', 'test', true)`); err != nil {
				return err
			}

			_, err := tx.Exec(admin, `UPDATE patient_uhs SET checked_out_by = NULL, release_reason = 'Error' WHERE id = $1`, st[0].ID)

			return err
		})
		if err == nil || !strings.Contains(err.Error(), "cannot change") {
			t.Errorf("changing a checkout: %v", err)
		}
	})

	t.Run("a released walk-in stays visible to dispatch of the UHS's scope", func(t *testing.T) {
		released := must[domain.Patient](t)(patients.Get(global, walkIn.ID))
		if released.ClosedAt == nil || released.CurrentStay() != nil {
			t.Errorf("released walk-in %+v", released)
		}

		_, err := patients.Get(inNorth, walkIn.ID)
		wantErr(t, err, domain.ErrNotFound)
	})

	t.Run("deleting a patient ends its stay so the UHS can go", func(t *testing.T) {
		if err := patients.Delete(global, jane.ID, "Recorded twice"); err != nil {
			t.Fatal(err)
		}

		if err := uhsSvc.Delete(admin, tent.ID); err != nil {
			t.Fatal(err)
		}

		_, err := functions.Get(admin, fn.ID)
		wantErr(t, err, domain.ErrUserFunctionNotFound)
	})
}
