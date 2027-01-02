package postgres_test

import (
	"slices"
	"testing"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/usecase"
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

	const unknownID = "0190a5e0-0000-7000-8000-000000000000"

	staff := withPerms(t.Context(), userMedic, domain.PermissionPatientsEdit)
	inTent := inSession(staff, fn, "", tent.ID)
	jane := must[domain.Patient](t)(patients.Create(inTent, domain.Patient{LastName: lastNameDoe}, nil, tent.ID))

	// Only an UHS session requests, with a type offered for it.
	_, err = transports.Request(global, jane.ID, ambulance.ID)
	wantErr(t, err, domain.ErrForbidden)
	_, err = transports.Request(inTent, jane.ID, fire.ID)
	wantErr(t, err, domain.ErrInvalidReference)
	_, err = transports.Request(inTent, jane.ID, unknownID)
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

	// The UHS sees the units on its request's mission while they are on it.
	units := postgres.NewMissionUnitRepository(s.pool)
	open := func(domain.Mission) error { return nil }
	ktw1 := domain.TransportUnit{UnitID: "u1", Name: "KTW 1", CallSign: "Rotkreuz 85-1"}
	ktw2 := domain.TransportUnit{UnitID: "u2", Name: "KTW 2"}
	first := must[domain.MissionUnit](t)(units.Create(global, domain.MissionUnit{
		MissionID: m.ID, UnitID: ktw1.UnitID, UnitName: ktw1.Name, UnitCallSign: ktw1.CallSign,
	}, open))
	must[domain.MissionUnit](t)(units.Create(global, domain.MissionUnit{MissionID: m.ID, UnitID: ktw2.UnitID, UnitName: ktw2.Name}, open))
	must[domain.MissionUnit](t)(units.Create(global, domain.MissionUnit{MissionID: other.ID, UnitID: "u3"}, open))

	if got := must[domain.TransportRequest](t)(transports.Latest(inTent, jane.ID)).Units; !slices.Equal(got, []domain.TransportUnit{ktw1, ktw2}) {
		t.Errorf("units %+v", got)
	}

	must[domain.MissionUnit](t)(units.Release(global, first.ID, userAdmin, open))

	// Changing the destination answers with them too.
	r = must[domain.TransportRequest](t)(transports.UpdateDestination(inTent, m.ID, usecase.AddressPatch{Street: usecase.Set("Side St")}))
	if !slices.Equal(r.Units, []domain.TransportUnit{ktw2}) {
		t.Errorf("units after a release %+v", r.Units)
	}

	// Done, the patient may get another request.
	must[domain.Mission](t)(s.missions.Update(global, m.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionDone)}))

	second := must[domain.TransportRequest](t)(transports.Request(inTent, jane.ID, ambulance.ID))
	if second.Mission.ID == m.ID {
		t.Fatal("no new mission")
	}

	// Every request is listed, the done one too; another UHS's are left out
	// for an UHS session only.
	list := must[[]domain.TransportRequest](t)(transports.List(inTent, jane.ID))
	if len(list) != 2 || list[0].ID != second.ID || list[1].ID != r.ID || list[1].Mission.Status != domain.MissionDone {
		t.Errorf("list %+v", list)
	}

	repo := postgres.NewTransportRepository(s.pool)
	if got := must[[]domain.TransportRequest](t)(repo.List(t.Context(), jane.ID, unknownID)); len(got) != 0 {
		t.Errorf("other UHS's list %+v", got)
	}

	if got := must[[]domain.TransportRequest](t)(transports.List(global, jane.ID)); len(got) != 2 {
		t.Errorf("dispatch list %+v", got)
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
	_, err = transports.List(inTent, jane.ID)
	wantErr(t, err, domain.ErrNotFound)
	_, err = transports.UpdateDestination(inTent, second.Mission.ID, usecase.AddressPatch{City: usecase.Set("X")})
	wantErr(t, err, domain.ErrNotFound)
}
