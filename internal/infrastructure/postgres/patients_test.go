package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// withPerms returns ctx acting as actor with the permissions names and
// every mission permission.
func withPerms(ctx context.Context, actor string, names ...string) context.Context {
	return domain.WithPermissions(domain.WithActor(ctx, actor),
		domain.NewPermissionSet(append(names, domain.PermissionMissionsManage)...))
}

func TestPatients(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	repo := postgres.NewPatientRepository(s.pool)
	svc := usecase.NewPatientService(repo)
	ctx := withPerms(t.Context(), "alice", domain.PermissionPatientsEdit)
	viewer := withPerms(t.Context(), "bob", domain.PermissionPatientsView)
	archive := withPerms(t.Context(), "carol", domain.PermissionPatientsView, domain.PermissionPatientsHistoryView)
	nobody := asActor(t, "dave")

	newMission := func(event string) domain.Mission {
		t.Helper()
		return must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: event, Status: domain.MissionOpen}))
	}
	closeMission := func(id string) {
		t.Helper()
		must[domain.Mission](t)(s.missions.Update(ctx, id, usecase.MissionPatch{Status: usecase.Set(domain.MissionClosed)}))
	}
	a, b, c := newMission("Fire"), newMission("Flood"), newMission("Storm")

	// Every field is optional; at least one open mission is required.
	_, err := svc.Create(ctx, domain.Patient{}, nil, "")
	wantErr(t, err, domain.ErrInvalidReference)
	_, err = svc.Create(ctx, domain.Patient{}, []string{missingID}, "")
	wantErr(t, err, domain.ErrInvalidReference)
	_, err = svc.Create(viewer, domain.Patient{}, []string{a.ID}, "")
	wantErr(t, err, domain.ErrForbidden)
	future := time.Now().AddDate(0, 0, 3)
	_, err = svc.Create(ctx, domain.Patient{BirthDate: &future}, []string{a.ID}, "")
	wantErr(t, err, domain.ErrInvalid)

	unknown := must[domain.Patient](t)(svc.Create(ctx, domain.Patient{FirstName: "  "}, []string{a.ID, a.ID}, ""))
	if unknown.FirstName != "" || len(unknown.Missions) != 1 || unknown.CreatedBy != "alice" || unknown.ClosedAt != nil {
		t.Fatalf("unknown patient %+v", unknown)
	}
	born := time.Date(1980, 5, 17, 15, 30, 0, 0, time.FixedZone("x", 3600))
	jane := must[domain.Patient](t)(svc.Create(ctx, domain.Patient{
		FirstName: " Jane ", LastName: "Doe", BirthDate: &born, Event: "City run",
	}, []string{a.ID, b.ID}, ""))
	if jane.FirstName != "Jane" || jane.BirthDate.Format(time.DateOnly) != "1980-05-17" ||
		len(jane.MissionIDs()) != 2 || jane.MissionIDs()[0] != a.ID {
		t.Fatalf("jane %+v", jane)
	}

	// Reading needs patients.view.
	_, err = svc.Get(nobody, jane.ID)
	wantErr(t, err, domain.ErrForbidden)
	if got := must[domain.Patient](t)(svc.Get(viewer, jane.ID)); got.LastName != "Doe" {
		t.Fatalf("get %+v", got)
	}

	list := func(ctx context.Context, f domain.PatientFilter) []string {
		t.Helper()
		ps, _ := mustList[domain.Patient](t)(svc.List(ctx, f))
		ids := make([]string, len(ps))
		for i, p := range ps {
			ids[i] = p.ID
		}
		return ids
	}
	wantIDs := func(name string, got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %v, want %v", name, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s: %v, want %v", name, got, want)
			}
		}
	}
	wantIDs("all", list(viewer, domain.PatientFilter{}), jane.ID, unknown.ID)
	wantIDs("mission b", list(viewer, domain.PatientFilter{MissionID: b.ID}), jane.ID)
	wantIDs("words", list(viewer, domain.PatientFilter{Words: usecase.SearchWords("doe, ja")}), jane.ID)
	wantIDs("no match", list(viewer, domain.PatientFilter{Words: []string{"jane", "smith"}}))
	wantIDs("event", list(viewer, domain.PatientFilter{Event: "city"}), jane.ID)
	wantIDs("global scope", list(viewer, domain.PatientFilter{Scope: domain.MissionScopeGlobal}), jane.ID, unknown.ID)
	_, _, err = svc.List(viewer, domain.PatientFilter{Scope: "nowhere"})
	wantErr(t, err, usecase.ErrInvalidFilter)

	// Links: added and removed, but never the last one.
	jane = must[domain.Patient](t)(svc.Link(ctx, jane.ID, c.ID))
	if len(jane.Missions) != 3 {
		t.Fatalf("linked %+v", jane)
	}
	_, err = svc.Link(ctx, jane.ID, c.ID)
	wantErr(t, err, domain.ErrConflict)
	jane = must[domain.Patient](t)(svc.Unlink(ctx, jane.ID, c.ID))
	_, err = svc.Unlink(ctx, jane.ID, c.ID)
	wantErr(t, err, domain.ErrNotFound)
	_, err = svc.Unlink(ctx, unknown.ID, a.ID)
	wantErr(t, err, domain.ErrConflict)

	// The links to a closed mission are frozen; the patient stays editable.
	closeMission(b.ID)
	_, err = svc.Unlink(ctx, jane.ID, b.ID)
	wantErr(t, err, domain.ErrMissionClosed)
	_, err = svc.Link(ctx, unknown.ID, b.ID)
	wantErr(t, err, domain.ErrMissionClosed)
	_, err = svc.Create(ctx, domain.Patient{}, []string{b.ID}, "")
	wantErr(t, err, domain.ErrInvalidReference)
	// The database refuses it too.
	if _, err := s.pool.Exec(t.Context(), `INSERT INTO patient_missions (patient, mission, created_by, updated_by)
VALUES ($1, $2, 'x', 'x')`, unknown.ID, b.ID); err == nil {
		t.Error("the database linked a closed mission")
	}

	if _, err := s.pool.Exec(t.Context(), `INSERT INTO patients (created_by, updated_by) VALUES ('x', 'x')`); err == nil {
		t.Error("the database stored a patient without a mission")
	}

	closeMission(a.ID)
	jane = must[domain.Patient](t)(svc.Update(ctx, jane.ID, usecase.PatientPatch{LastName: usecase.Set("Roe"), BirthDate: usecase.Set[*time.Time](nil)}))
	if jane.LastName != "Roe" || jane.BirthDate != nil || jane.ClosedAt == nil {
		t.Fatalf("updated %+v", jane)
	}
	// All missions closed: left out unless closed ones are included.
	wantIDs("open only", list(viewer, domain.PatientFilter{}))
	wantIDs("closed", list(viewer, domain.PatientFilter{IncludeClosed: true}), jane.ID, unknown.ID)

	// Closed long ago: hidden without patients.history.view, and read-only.
	backdate(t, s, a.ID)
	backdate(t, s, b.ID)
	wantIDs("hidden", list(viewer, domain.PatientFilter{IncludeClosed: true}))
	wantIDs("archive", list(archive, domain.PatientFilter{IncludeClosed: true}), jane.ID, unknown.ID)
	_, err = svc.Get(viewer, jane.ID)
	wantErr(t, err, domain.ErrNotFound)
	must[domain.Patient](t)(svc.Get(archive, jane.ID))
	_, err = svc.Update(ctx, jane.ID, usecase.PatientPatch{Event: usecase.Set("x")})
	wantErr(t, err, domain.ErrNotFound)
	both := withPerms(t.Context(), "erin", domain.PermissionPatientsManage, domain.PermissionPatientsHistoryView)
	_, err = svc.Update(both, jane.ID, usecase.PatientPatch{Event: usecase.Set("x")})
	wantErr(t, err, domain.ErrForbidden)
	wantErr(t, svc.Delete(both, jane.ID), domain.ErrForbidden)

	// Deleting needs patients.manage and removes the links too, even those
	// to closed missions.
	d := newMission("Quake")
	john := must[domain.Patient](t)(svc.Create(ctx, domain.Patient{FirstName: "John"}, []string{c.ID, d.ID}, ""))
	closeMission(d.ID)
	wantErr(t, svc.Delete(ctx, john.ID), domain.ErrForbidden)
	if err := svc.Delete(both, john.ID); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Get(archive, john.ID)
	wantErr(t, err, domain.ErrNotFound)
	for _, l := range john.Missions {
		link := must[domain.PatientMission](t)(repo.Link(t.Context(), l.ID))
		if link.DeletedAt == nil || link.PatientID != john.ID {
			t.Fatalf("link after delete %+v", link)
		}
	}
	entries, err := s.audit.List(t.Context(), domain.AuditFilter{EntityType: "patients", EntityID: john.ID, Limit: 10})
	if err != nil || len(entries) < 2 || entries[0].Action != domain.AuditDelete {
		t.Errorf("audit log of the patient: %d entries, %v", len(entries), err)
	}
}
