package postgres_test

import (
	"slices"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

func TestTransportRequests(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	sessions := postgres.NewSessionRepository(s.pool)
	uhsSvc := usecase.NewUHSService(postgres.NewUHSRepository(s.pool), sessions)
	patients := usecase.NewPatientService(postgres.NewPatientRepository(s.pool))
	transports := usecase.NewTransportService(postgres.NewTransportRepository(s.pool), patients)

	admin := withPerms(t.Context(), userAdmin, domain.PermissionUHSManage, domain.PermissionCatalogsManage, domain.PermissionPatientsEdit)
	global := inSession(admin, domain.AllPermissionsFunctionID, "", "")
	group := must[domain.CatalogEntry](t)(s.groups.Create(admin, "Transport"))
	ambulance := must[domain.MissionType](t)(s.types.Create(admin,
		domain.MissionType{Name: "Ambulance", GroupID: group.ID, TransportRequest: true}))

	fire := must[domain.MissionType](t)(s.types.Create(admin, domain.MissionType{Name: eventFire, GroupID: group.ID}))
	if !ambulance.TransportRequest || fire.TransportRequest {
		t.Fatalf("types %+v %+v", ambulance, fire)
	}

	// The UHS keeps its address, trimmed.
	tent := must[domain.UHS](t)(uhsSvc.Create(global, domain.UHS{Name: uhsTent, Active: true, Address: domain.Address{
		Street: " Main St ", HouseNumber: "1", City: cityBonn, Coordinates: &domain.Coordinates{Lat: 50.7, Lon: 7.1},
	}}, false))
	if tent.Address.Street != "Main St" || tent.Address.Coordinates == nil || tent.Address.Coordinates.Lat != 50.7 {
		t.Fatalf("address %+v", tent.Address)
	}

	tent = must[domain.UHS](t)(uhsSvc.Update(admin, tent.ID, usecase.UHSPatch{
		Address: usecase.AddressPatch{ObjectName: usecase.Set("Gate 3")},
	}))
	if tent.Address.ObjectName != "Gate 3" || tent.Address.Street != "Main St" {
		t.Fatalf("patched address %+v", tent.Address)
	}

	_, err := uhsSvc.Update(admin, tent.ID, usecase.UHSPatch{
		Address: usecase.AddressPatch{Coordinates: usecase.Set(&domain.Coordinates{Lat: 91})},
	})
	wantErr(t, err, domain.ErrInvalid)
	fn := must[domain.UHS](t)(uhsSvc.Get(admin, tent.ID)).FunctionID

	staff := withPerms(t.Context(), userMedic, domain.PermissionPatientsEdit)
	inTent := inSession(staff, fn, "", tent.ID)
	jane := must[domain.Patient](t)(patients.Create(inTent, domain.Patient{LastName: lastNameDoe}, nil, tent.ID))

	// Only an UHS session requests, with a type offered for it.
	_, err = transports.Request(global, jane.ID, ambulance.ID)
	wantErr(t, err, domain.ErrForbidden)
	_, err = transports.Request(inTent, jane.ID, fire.ID)
	wantErr(t, err, domain.ErrInvalidReference)
	_, err = transports.Request(inTent, jane.ID, "0190a5e0-0000-7000-8000-000000000000")
	wantErr(t, err, domain.ErrInvalidReference)
	_, err = transports.Latest(inTent, jane.ID)
	wantErr(t, err, domain.ErrNotFound)

	r := must[domain.TransportRequest](t)(transports.Request(inTent, jane.ID, ambulance.ID))

	m := r.Mission
	if r.PatientID != jane.ID || r.UHSID != tent.ID || r.UHSName != uhsTent || r.CreatedBy != userMedic || !r.Open() {
		t.Fatalf("request %+v", r)
	}

	if m.Status != domain.MissionOpen || m.OccurredEvent != "Ambulance" || m.TypeID != ambulance.ID || m.ScopeID != "" ||
		!slices.Equal(m.Tags, []string{uhsTent, domain.TransportTag}) || m.Address.ObjectName != "Gate 3" ||
		m.Address.Coordinates == nil || m.Destination != (domain.Address{}) {
		t.Fatalf("mission %+v", m)
	}
	// The patient is linked, by name only for the UHS.
	if p := must[domain.Patient](t)(patients.Get(inTent, jane.ID)); len(p.Missions) != 1 || !p.Missions[0].OutOfScope {
		t.Errorf("links %+v", p.Missions)
	}

	if p := must[domain.Patient](t)(patients.Get(global, jane.ID)); len(p.Missions) != 1 || p.Missions[0].MissionID != m.ID {
		t.Errorf("dispatch links %+v", p.Missions)
	}

	entries, _, err := s.logbook.ListEntries(global, domain.LogFilter{MissionID: m.ID})
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 1 || entries[0].Text != "Transport requested by UHS Tent" || entries[0].CreatedBy != userMedic {
		t.Errorf("log %+v", entries)
	}

	// One open request at a time.
	_, err = transports.Request(inTent, jane.ID, ambulance.ID)
	wantErr(t, err, domain.ErrConflict)

	if got := must[domain.TransportRequest](t)(transports.Latest(inTent, jane.ID)); got.ID != r.ID {
		t.Errorf("latest %+v", got)
	}

	// The UHS fills in the destination, nothing else.
	r = must[domain.TransportRequest](t)(transports.UpdateDestination(inTent, m.ID, usecase.AddressPatch{
		ObjectName: usecase.Set(" Hospital "), City: usecase.Set(cityBonn),
	}))
	if r.Mission.Destination.ObjectName != objectHospital || r.Mission.Destination.City != cityBonn ||
		r.Mission.Address.ObjectName != "Gate 3" || !r.Mission.UpdatedAt.After(m.UpdatedAt) {
		t.Fatalf("destination %+v", r.Mission)
	}

	_, err = transports.UpdateDestination(inTent, m.ID, usecase.AddressPatch{
		Coordinates: usecase.Set(&domain.Coordinates{Lon: 181}),
	})
	wantErr(t, err, domain.ErrInvalid)
	other := must[domain.Mission](t)(s.missions.Create(global, domain.Mission{OccurredEvent: nameOther}))
	_, err = transports.UpdateDestination(inTent, other.ID, usecase.AddressPatch{City: usecase.Set("X")})
	wantErr(t, err, domain.ErrNotFound)

	// Done, the patient may get another request.
	must[domain.Mission](t)(s.missions.Update(global, m.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionDone)}))

	second := must[domain.TransportRequest](t)(transports.Request(inTent, jane.ID, ambulance.ID))
	if second.Mission.ID == m.ID {
		t.Fatal("no new mission")
	}

	// An inbound patient waits for its arrival.
	mission := must[domain.Mission](t)(s.missions.Create(global, domain.Mission{OccurredEvent: "Run"}))
	must[domain.Mission](t)(s.missions.Update(global, mission.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionOpen)}))
	roe := must[domain.Patient](t)(patients.Create(global, domain.Patient{LastName: "Roe"}, []string{mission.ID}, ""))
	must[domain.Patient](t)(patients.AssignUHS(global, roe.ID, tent.ID))
	_, err = transports.Request(inTent, roe.ID, ambulance.ID)
	wantErr(t, err, domain.ErrConflict)

	// Once the patient left the UHS, its requests are out of its sight.
	must[domain.Patient](t)(patients.CheckoutUHS(inTent, jane.ID))
	_, err = transports.Latest(inTent, jane.ID)
	wantErr(t, err, domain.ErrNotFound)
	_, err = transports.UpdateDestination(inTent, second.Mission.ID, usecase.AddressPatch{City: usecase.Set("X")})
	wantErr(t, err, domain.ErrNotFound)
}
