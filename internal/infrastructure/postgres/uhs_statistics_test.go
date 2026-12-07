package postgres_test

import (
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

func TestUHSStatistics(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	sessions := postgres.NewSessionRepository(s.pool)
	uhsSvc := usecase.NewUHSService(postgres.NewUHSRepository(s.pool), sessions)
	patients := usecase.NewPatientService(postgres.NewPatientRepository(s.pool))
	transports := usecase.NewTransportService(postgres.NewTransportRepository(s.pool), patients)

	admin := withPerms(t.Context(), userAdmin, domain.PermissionUHSManage, domain.PermissionCatalogsManage, domain.PermissionPatientsManage)
	global := inSession(admin, domain.AllPermissionsFunctionID, "", "")
	group := must[domain.CatalogEntry](t)(s.groups.Create(admin, "Transport"))
	ambulance := must[domain.MissionType](t)(s.types.Create(admin,
		domain.MissionType{Name: "Ambulance", GroupID: group.ID, TransportRequest: true}))

	tent := must[domain.UHS](t)(uhsSvc.Create(global, domain.UHS{Name: uhsTent, Active: true}, false))
	other := must[domain.UHS](t)(uhsSvc.Create(global, domain.UHS{Name: nameOther, Active: true}, false))
	staff := withPerms(t.Context(), userMedic, domain.PermissionPatientsEdit)
	inTent := inSession(staff, tent.FunctionID, "", tent.ID)

	// Inbound: assigned from a mission, red.
	mission := must[domain.Mission](t)(s.missions.Create(global, domain.Mission{OccurredEvent: "Run", Status: domain.MissionOpen}))
	inbound := must[domain.Patient](t)(patients.Create(global,
		domain.Patient{FirstName: "In", CriticalCategory: domain.PatientCriticalRed}, []string{mission.ID}, ""))
	must[domain.Patient](t)(patients.AssignUHS(global, inbound.ID, tent.ID))
	// Arrived walk-in with a transport request.
	walkIn := must[domain.Patient](t)(patients.Create(inTent, domain.Patient{FirstName: "Walk"}, nil, tent.ID))
	must[domain.TransportRequest](t)(transports.Request(inTent, walkIn.ID, ambulance.ID))
	// Checked out.
	out := must[domain.Patient](t)(patients.Create(inTent, domain.Patient{FirstName: "Out"}, nil, tent.ID))
	must[domain.Patient](t)(patients.CheckoutUHS(inTent, out.ID))
	// Moved to the other UHS.
	moved := must[domain.Patient](t)(patients.Create(inTent, domain.Patient{FirstName: "Moved"}, nil, tent.ID))
	must[domain.Patient](t)(patients.AssignUHS(global, moved.ID, other.ID))
	// Released with a reason: does not count at all.
	gone := must[domain.Patient](t)(patients.Create(inTent, domain.Patient{FirstName: "Gone"}, nil, tent.ID))
	must[domain.Patient](t)(patients.ReleaseUHS(inTent, gone.ID, "Went home"))
	// Deleted: does not count at all.
	dup := must[domain.Patient](t)(patients.Create(inTent, domain.Patient{FirstName: "Dup"}, nil, tent.ID))
	if err := patients.Delete(global, dup.ID, "Recorded twice"); err != nil {
		t.Fatal(err)
	}

	r := must[domain.UHSStatisticsReport](t)(uhsSvc.Statistics(global, 0))
	if len(r.UHS) != 2 || r.UHS[0].UHSID != other.ID || r.UHS[1].UHSID != tent.ID {
		t.Fatalf("report %+v", r.UHS)
	}

	if got := r.Until.Sub(r.Since); got != usecase.DefaultUHSStatisticsHours*time.Hour {
		t.Errorf("window %v", got)
	}

	st := r.UHS[1]
	if st.Arrived != 1 || st.Inbound != 1 || st.Critical[domain.PatientCriticalRed] != 1 || st.Critical[domain.PatientCriticalNotSet] != 1 {
		t.Errorf("current %+v", st)
	}

	if len(st.Medical) != 1 || st.Medical[0].CategoryID != "" || st.Medical[0].Count != 2 {
		t.Errorf("medical %+v", st.Medical)
	}

	if st.Admitted != 4 || st.CheckedOut != 1 || st.MovedOut != 1 || st.Transports != 1 || st.AvgStay == nil {
		t.Errorf("window %+v", st)
	}

	arrivals := 0
	for _, h := range st.ArrivalsPerHour {
		arrivals += h.Count
	}

	if arrivals != 3 || len(st.ArrivalsPerHour) < 24 {
		t.Errorf("%d arrivals in %d hours", arrivals, len(st.ArrivalsPerHour))
	}

	if o := r.UHS[0]; o.Arrived+o.Inbound != 1 || o.Admitted != 1 {
		t.Errorf("other %+v", o)
	}

	// An UHS session counts its own UHS only; the window is bounded.
	if r := must[domain.UHSStatisticsReport](t)(uhsSvc.Statistics(inTent, 6)); len(r.UHS) != 1 || r.UHS[0].UHSID != tent.ID {
		t.Errorf("UHS session %+v", r.UHS)
	}

	_, err := uhsSvc.Statistics(global, domain.MaxUHSStatisticsHours+1)
	wantErr(t, err, domain.ErrInvalid)
	_, err = uhsSvc.Statistics(inSession(withPerms(t.Context(), userBob), "f", "", ""), 1)
	wantErr(t, err, domain.ErrForbidden)
}
