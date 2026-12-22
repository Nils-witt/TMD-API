package postgres_test

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/blobfs"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// services wires the mission use cases to the PostgreSQL repositories.
type services struct {
	groups, logbookTypes, fileTypes, scopes *usecase.CatalogService
	types                                   *usecase.MissionTypeService
	missions                                *usecase.MissionService
	missionRepo                             *postgres.MissionRepository
	logbook                                 *usecase.LogbookService
	tasks                                   *usecase.TaskService
	audit                                   *postgres.AuditLogRepository
	pool                                    *pgxpool.Pool
}

// addUsers imports a user for each username: the users rows that sessions,
// layouts and shares reference.
func addUsers(t *testing.T, pool *pgxpool.Pool, usernames ...string) {
	t.Helper()

	users := postgres.NewUserRepository(pool)
	for _, name := range usernames {
		must[string](t)(users.Upsert(domain.WithActor(t.Context(), domain.SystemActor), domain.User{
			DirectoryID: "dir-" + name, Username: name,
		}))
	}
}

func newServices(t *testing.T) services {
	t.Helper()
	pool := newPool(t)

	blobs, err := blobfs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = blobs.Close() })

	catalogs := postgres.NewCatalogRepository(pool)

	return services{
		groups:       usecase.NewCatalogService(catalogs, domain.CatalogMissionTypeGroups),
		logbookTypes: usecase.NewCatalogService(catalogs, domain.CatalogLogbookTypes),
		fileTypes:    usecase.NewCatalogService(catalogs, domain.CatalogFileTypes),
		scopes:       usecase.NewCatalogService(catalogs, domain.CatalogScopes),
		types:        usecase.NewMissionTypeService(postgres.NewMissionTypeRepository(pool)),
		missions:     usecase.NewMissionService(postgres.NewMissionRepository(pool), postgres.NewCatalogRepository(pool), postgres.NewMissionSettingsRepository(pool)),
		missionRepo:  postgres.NewMissionRepository(pool),
		logbook:      usecase.NewLogbookService(postgres.NewLogbookRepository(pool), postgres.NewMissionRepository(pool), blobs),
		tasks:        usecase.NewTaskService(postgres.NewTaskRepository(pool), postgres.NewMissionRepository(pool)),
		audit:        postgres.NewAuditLogRepository(pool),
		pool:         pool,
	}
}

func must[T any](t *testing.T) func(T, error) T {
	t.Helper()

	return func(v T, err error) T {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}

		return v
	}
}

func wantErr(t *testing.T, err, target error) {
	t.Helper()

	if !errors.Is(err, target) {
		t.Fatalf("error = %v, want %v", err, target)
	}
}

func TestCatalogs(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	ctx := asActor(t, userAdmin)

	fire := must[domain.CatalogEntry](t)(s.groups.Create(ctx, eventFire))
	if !isUUIDv7(fire.ID) || fire.Name != eventFire || fire.CreatedBy != userAdmin || fire.UpdatedBy != userAdmin {
		t.Fatalf("created %+v", fire)
	}

	_, err := s.groups.Create(ctx, "fire")
	wantErr(t, err, domain.ErrDuplicate)
	// Catalogs are independent.
	must[domain.CatalogEntry](t)(s.logbookTypes.Create(ctx, eventFire))

	rescue := must[domain.CatalogEntry](t)(s.groups.Create(asActor(t, userBob), "Rescue"))

	renamed := must[domain.CatalogEntry](t)(s.groups.Update(asActor(t, userCarol), rescue.ID, usecase.Set("Technical Rescue")))
	if renamed.Name != "Technical Rescue" || renamed.CreatedBy != userBob || renamed.UpdatedBy != userCarol {
		t.Errorf("renamed %+v", renamed)
	}

	_, err = s.groups.Update(ctx, rescue.ID, usecase.Set("FIRE"))
	wantErr(t, err, domain.ErrDuplicate)
	_, err = s.groups.Update(ctx, rescue.ID, usecase.Set(" "))
	wantErr(t, err, domain.ErrInvalid)

	// Paging: newest first.
	page, next := mustList[domain.CatalogEntry](t)(s.groups.List(ctx, domain.Page{Limit: 1}))
	if len(page) != 1 || page[0].ID != rescue.ID || next != rescue.ID {
		t.Fatalf("page 1: %+v next %q", page, next)
	}

	page, next = mustList[domain.CatalogEntry](t)(s.groups.List(ctx, domain.Page{Limit: 1, Before: next}))
	if len(page) != 1 || page[0].ID != fire.ID || next != "" {
		t.Fatalf("page 2: %+v next %q", page, next)
	}

	// Mission types: unique per group, the group must be active.
	accident := must[domain.MissionType](t)(s.types.Create(ctx, domain.MissionType{Name: "Accident", GroupID: fire.ID}))
	_, err = s.types.Create(ctx, domain.MissionType{Name: "ACCIDENT", GroupID: fire.ID})
	wantErr(t, err, domain.ErrDuplicate)
	must[domain.MissionType](t)(s.types.Create(ctx, domain.MissionType{Name: "Accident", GroupID: rescue.ID}))
	_, err = s.types.Create(ctx, domain.MissionType{Name: "X", GroupID: missingID})
	wantErr(t, err, domain.ErrInvalidReference)

	// Deleting frees the name; deleted entries are not found.
	if err := s.groups.Delete(ctx, fire.ID); err != nil {
		t.Fatal(err)
	}

	_, err = s.groups.Get(ctx, fire.ID)
	wantErr(t, err, domain.ErrNotFound)
	wantErr(t, s.groups.Delete(ctx, fire.ID), domain.ErrNotFound)
	must[domain.CatalogEntry](t)(s.groups.Create(ctx, eventFire))
	// A type keeps its deleted group but cannot move to a deleted one.
	if got := must[domain.MissionType](t)(s.types.Update(ctx, accident.ID, usecase.MissionTypePatch{Name: usecase.Set("Crash")})); got.GroupID != fire.ID {
		t.Errorf("kept group: %+v", got)
	}

	_, err = s.types.Update(ctx, accident.ID, usecase.MissionTypePatch{GroupID: usecase.Set(fire.ID)})
	if err != nil {
		t.Errorf("unchanged deleted group rejected: %v", err)
	}

	other := must[domain.MissionType](t)(s.types.Create(ctx, domain.MissionType{Name: nameOther, GroupID: rescue.ID}))
	_, err = s.types.Update(ctx, other.ID, usecase.MissionTypePatch{GroupID: usecase.Set(fire.ID)})
	wantErr(t, err, domain.ErrInvalidReference)

	entries, err := s.audit.List(ctx, domain.AuditFilter{EntityType: "mission_type_groups", EntityID: fire.ID, Limit: 10})
	if err != nil || len(entries) != 2 || entries[0].Action != domain.AuditDelete || entries[1].Action != domain.AuditCreate {
		t.Errorf("audit of deleted group: %+v %v", entries, err)
	}
}

func mustList[T any](t *testing.T) func([]T, string, error) ([]T, string) {
	t.Helper()

	return func(items []T, next string, err error) ([]T, string) {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}

		return items, next
	}
}

// TestMissionScopes checks the mission scope reference.
func TestMissionScopes(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	ctx := asActor(t, userAlice)

	// Scopes: none is Global; a new reference must be active, a deleted one is kept.
	m := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: eventFire}))
	if m.ScopeID != "" {
		t.Errorf("default scope %q", m.ScopeID)
	}

	site := must[domain.CatalogEntry](t)(s.scopes.Create(ctx, "Festival"))
	_, err := s.missions.Create(ctx, domain.Mission{OccurredEvent: "x", ScopeID: missingID})
	wantErr(t, err, domain.ErrInvalidReference)

	scoped := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: "Injury", ScopeID: site.ID}))
	if got := must[domain.Mission](t)(s.missions.Get(ctx, scoped.ID)); got.ScopeID != site.ID {
		t.Errorf("scope %q, want %q", got.ScopeID, site.ID)
	}

	for _, c := range []struct{ scope, want string }{
		{domain.MissionScopeGlobal, m.ID}, {site.ID, scoped.ID},
	} {
		page := must[domain.MissionSearchPage](t)(s.missions.Search(ctx, domain.MissionSearch{Scope: c.scope}))
		if len(page.Missions) != 1 || page.Missions[0].ID != c.want {
			t.Errorf("search scope %q: %+v", c.scope, page.Missions)
		}
	}

	if page := must[domain.MissionSearchPage](t)(s.missions.Search(ctx, domain.MissionSearch{})); page.Total != 2 {
		t.Errorf("search all scopes: %d", page.Total)
	}

	_, err = s.missions.Search(ctx, domain.MissionSearch{Scope: "nope"})
	wantErr(t, err, usecase.ErrInvalidFilter)

	if err := s.scopes.Delete(ctx, site.ID); err != nil {
		t.Fatal(err)
	}

	scoped = must[domain.Mission](t)(s.missions.Update(ctx, scoped.ID, usecase.MissionPatch{Callee: usecase.Set(firstNameJane)}))
	if scoped.ScopeID != site.ID {
		t.Errorf("kept scope %q", scoped.ScopeID)
	}

	_, err = s.missions.Update(ctx, m.ID, usecase.MissionPatch{ScopeID: usecase.Set(site.ID)})
	wantErr(t, err, domain.ErrInvalidReference)
}

func TestMissions(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	ctx := asActor(t, userAlice)

	group := must[domain.CatalogEntry](t)(s.groups.Create(ctx, eventFire))
	building := must[domain.MissionType](t)(s.types.Create(ctx, domain.MissionType{Name: "Building", GroupID: group.ID}))
	vehicle := must[domain.MissionType](t)(s.types.Create(ctx, domain.MissionType{Name: "Vehicle", GroupID: group.ID}))

	_, err := s.missions.Create(ctx, domain.Mission{OccurredEvent: "  "})
	wantErr(t, err, domain.ErrInvalid)

	m := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{
		OccurredEvent: "Fire on 3rd floor", Status: domain.MissionClosed, Tags: []string{"b", "a", "b"},
		TypeID:  building.ID,
		Address: domain.Address{City: cityBonn, Coordinates: &domain.Coordinates{Lat: 50.73, Lon: 7.1}},
		Destination: domain.Address{
			ObjectName: objectHospital, Street: "Venusberg", HouseNumber: "1",
			Coordinates: &domain.Coordinates{Lat: 50.7, Lon: 7.09},
		},
		Callee: firstNameJane,
	}))
	if m.Status != domain.MissionDraft || !slices.Equal(m.Tags, []string{"a", "b"}) || m.TypeID != building.ID ||
		m.TypeGroupID != group.ID || m.Address.City != cityBonn || *m.Address.Coordinates != (domain.Coordinates{Lat: 50.73, Lon: 7.1}) ||
		m.CreatedBy != userAlice || !isUUIDv7(m.ID) {
		t.Fatalf("created %+v", m)
	}

	if got := must[domain.Mission](t)(s.missions.Get(ctx, m.ID)); got.Callee != firstNameJane || got.TypeGroupID != group.ID ||
		got.Destination.ObjectName != objectHospital || got.Destination.HouseNumber != "1" ||
		got.Destination.Coordinates == nil || *got.Destination.Coordinates != (domain.Coordinates{Lat: 50.7, Lon: 7.09}) {
		t.Errorf("get %+v", got)
	}

	m = must[domain.Mission](t)(s.missions.Update(ctx, m.ID, usecase.MissionPatch{
		Destination: usecase.AddressPatch{City: usecase.Set(cityBonn), Coordinates: usecase.Set[*domain.Coordinates](nil)},
	}))
	if m.Destination.City != cityBonn || m.Destination.ObjectName != objectHospital || m.Destination.Coordinates != nil ||
		m.Address.Coordinates == nil {
		t.Errorf("destination patch %+v", m)
	}

	_, err = s.missions.Update(ctx, m.ID, usecase.MissionPatch{
		Destination: usecase.AddressPatch{Coordinates: usecase.Set(&domain.Coordinates{Lon: 181})},
	})
	wantErr(t, err, domain.ErrInvalid)

	// Tags: add wins over remove.
	m = must[domain.Mission](t)(s.missions.Update(ctx, m.ID, usecase.MissionPatch{
		TagsAdd: []string{"c", "a"}, TagsRemove: []string{"a", "b"},
	}))
	if !slices.Equal(m.Tags, []string{"a", "c"}) {
		t.Errorf("tags %v", m.Tags)
	}

	// A deleted type stays referenced; a new reference must be active.
	if err := s.types.Delete(ctx, building.ID); err != nil {
		t.Fatal(err)
	}

	m = must[domain.Mission](t)(s.missions.Update(ctx, m.ID, usecase.MissionPatch{Callee: usecase.Set("John")}))
	if m.TypeID != building.ID || m.TypeGroupID != group.ID {
		t.Errorf("kept type %+v", m)
	}

	_, err = s.missions.Update(ctx, m.ID, usecase.MissionPatch{TypeID: usecase.Set(missingID)})
	wantErr(t, err, domain.ErrInvalidReference)

	m = must[domain.Mission](t)(s.missions.Update(ctx, m.ID, usecase.MissionPatch{
		TypeID: usecase.Set(vehicle.ID), AddressCoordinates: usecase.Set[*domain.Coordinates](nil),
	}))
	if m.TypeID != vehicle.ID || m.Address.Coordinates != nil {
		t.Errorf("changed type %+v", m)
	}

	_, err = s.missions.Update(ctx, m.ID, usecase.MissionPatch{
		AddressCoordinates: usecase.Set(&domain.Coordinates{Lat: 91}),
	})
	wantErr(t, err, domain.ErrInvalid)

	// Filters.
	other := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: "Flood", Tags: []string{"c"}}))

	list, _ := mustList[domain.Mission](t)(s.missions.List(ctx, domain.MissionFilter{Tags: []string{"a", "c"}}))
	if len(list) != 1 || list[0].ID != m.ID {
		t.Errorf("tag filter: %+v", list)
	}

	// Status rules: draft cannot be re-entered, only drafts can be deleted.
	m = must[domain.Mission](t)(s.missions.Update(ctx, m.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionInProgress)}))
	_, err = s.missions.Update(ctx, m.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionDraft)})
	wantErr(t, err, domain.ErrConflict)
	_, err = s.missions.Update(ctx, m.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionStatus("bogus"))})
	wantErr(t, err, domain.ErrInvalid)
	wantErr(t, s.missions.Delete(ctx, m.ID), domain.ErrConflict)

	list, _ = mustList[domain.Mission](t)(s.missions.List(ctx, domain.MissionFilter{Status: domain.MissionDraft}))
	if len(list) != 1 || list[0].ID != other.ID {
		t.Errorf("status filter: %+v", list)
	}

	// A deleted draft hides its tasks.
	task := must[domain.Task](t)(s.tasks.Create(ctx, domain.Task{MissionID: other.ID, Name: "Pump"}))
	if err := s.missions.Delete(ctx, other.ID); err != nil {
		t.Fatal(err)
	}

	_, err = s.missions.Get(ctx, other.ID)
	wantErr(t, err, domain.ErrNotFound)
	_, err = s.tasks.Get(ctx, task.ID)
	wantErr(t, err, domain.ErrNotFound)
	_, err = s.tasks.Create(ctx, domain.Task{MissionID: other.ID, Name: "x"})
	wantErr(t, err, domain.ErrInvalidReference)

	// Closing freezes the mission.
	m = must[domain.Mission](t)(s.missions.Update(ctx, m.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionClosed)}))
	_, err = s.missions.Update(ctx, m.ID, usecase.MissionPatch{Callee: usecase.Set("x")})
	wantErr(t, err, domain.ErrMissionClosed)
	_, err = s.missions.Update(ctx, m.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionClosed)})
	wantErr(t, err, domain.ErrMissionClosed)

	// Closed missions drop out of the list once closed before ClosedSince;
	// open ones never do.
	open := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: "Storm"}))
	open = must[domain.Mission](t)(s.missions.Update(ctx, open.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionOpen)}))
	ids := func(f domain.MissionFilter) []string {
		t.Helper()

		f.Limit = 100

		list, err := s.missionRepo.List(ctx, f)
		if err != nil {
			t.Fatal(err)
		}

		var out []string
		for _, m := range list {
			out = append(out, m.ID)
		}

		return out
	}

	both := []string{open.ID, m.ID}
	if got := ids(domain.MissionFilter{}); !slices.Equal(got, both) {
		t.Errorf("no cutoff: %v, want %v", got, both)
	}

	if got := ids(domain.MissionFilter{ClosedSince: m.UpdatedAt.Add(-time.Minute)}); !slices.Equal(got, both) {
		t.Errorf("past cutoff: %v, want %v", got, both)
	}

	if got := ids(domain.MissionFilter{ClosedSince: m.UpdatedAt.Add(time.Minute)}); !slices.Equal(got, []string{open.ID}) {
		t.Errorf("future cutoff: %v, want [%s]", got, open.ID)
	}
	// Through the use case, a mission closed just now is still listed.
	list, _ = mustList[domain.Mission](t)(s.missions.List(ctx, domain.MissionFilter{Status: domain.MissionClosed}))
	if len(list) != 1 || list[0].ID != m.ID {
		t.Errorf("recently closed: %+v", list)
	}

	// The audit log records coordinates as one field.
	entries, err := s.audit.List(ctx, domain.AuditFilter{EntityType: entityMissions, EntityID: m.ID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}

	created := entries[len(entries)-1]
	if created.Action != domain.AuditCreate || created.Actor != userAlice {
		t.Fatalf("create entry %+v", created)
	}

	coords, ok := created.Changes["address_coordinates"].New.(map[string]any)
	if !ok || coords["lat"] != 50.73 || coords["lon"] != 7.1 {
		t.Errorf("coordinates change %+v", created.Changes["address_coordinates"])
	}
}

func TestLogbook(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	ctx := asActor(t, userAlice)

	radio := must[domain.CatalogEntry](t)(s.logbookTypes.Create(ctx, "Radio"))
	image := must[domain.CatalogEntry](t)(s.fileTypes.Create(ctx, "Image"))
	transcript := must[domain.CatalogEntry](t)(s.fileTypes.Create(ctx, "Transcript"))
	m := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: eventFire}))

	upload := func(name, typeID, mediaType, content string) usecase.FileUpload {
		return usecase.FileUpload{Name: name, TypeID: typeID, MediaType: mediaType, Content: strings.NewReader(content)}
	}

	e, files, err := s.logbook.CreateEntry(ctx, domain.LogEntry{MissionID: m.ID, TypeID: radio.ID, Text: textArrived, Sender: "Unit 1"},
		[]usecase.FileUpload{
			upload(`C:\photos\front.png`, image.ID, "", "\x89PNG\r\n\x1a\nrest"),
			upload("call.txt", transcript.ID, "text/plain", "hello"),
			upload("copy.txt", transcript.ID, "text/plain", "hello"),
		})
	if err != nil {
		t.Fatal(err)
	}

	if e.MissionID != m.ID || e.TypeID != radio.ID || e.Text != textArrived || e.Sender != "Unit 1" || e.Revoked != nil || e.CreatedBy != userAlice {
		t.Fatalf("entry %+v", e)
	}

	if len(files) != 3 || files[0].Name != "front.png" || files[0].MediaType != "image/png" || files[0].EntryID != e.ID ||
		files[0].MissionID != m.ID || files[1].Size != 5 || files[1].Digest != files[2].Digest ||
		files[1].Digest != "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" {
		t.Fatalf("files %+v", files)
	}

	_, content, err := s.logbook.OpenFile(ctx, files[1].ID)
	if err != nil {
		t.Fatal(err)
	}

	if b, _ := io.ReadAll(content); string(b) != "hello" {
		t.Errorf("content %q", b)
	}

	_ = content.Close()

	// Free-text entry without files; invalid references are rejected.
	free := must[domain.LogEntry](t)(func() (domain.LogEntry, error) {
		e, _, err := s.logbook.CreateEntry(ctx, domain.LogEntry{MissionID: m.ID, Text: "Note"}, nil)
		return e, err
	}())
	if free.TypeID != "" {
		t.Errorf("free-text entry %+v", free)
	}

	_, _, err = s.logbook.CreateEntry(ctx, domain.LogEntry{MissionID: missingID, Text: "x"}, nil)
	wantErr(t, err, domain.ErrInvalidReference)
	_, _, err = s.logbook.CreateEntry(ctx, domain.LogEntry{MissionID: m.ID, Text: "x"}, []usecase.FileUpload{upload("a", missingID, "", "")})
	wantErr(t, err, domain.ErrInvalidReference)
	_, _, err = s.logbook.CreateEntry(ctx, domain.LogEntry{MissionID: m.ID, Text: " "}, nil)
	wantErr(t, err, domain.ErrInvalid)

	// Revoking a file, then the entry with its remaining files.
	f := must[domain.LogFile](t)(s.logbook.RevokeFile(asActor(t, userBob), files[2].ID, "duplicate"))
	if f.Revoked == nil || f.Revoked.Reason != "duplicate" || f.Revoked.By != userBob || f.Revoked.At.IsZero() {
		t.Fatalf("revoked file %+v", f)
	}

	_, err = s.logbook.RevokeFile(ctx, files[2].ID, "again")
	wantErr(t, err, domain.ErrNotFound)
	_, err = s.logbook.RevokeEntry(ctx, e.ID, "")
	wantErr(t, err, domain.ErrInvalid)

	e = must[domain.LogEntry](t)(s.logbook.RevokeEntry(asActor(t, userCarol), e.ID, "wrong mission"))
	if e.Revoked == nil || e.Revoked.By != userCarol || e.Revoked.Reason != "wrong mission" {
		t.Fatalf("revoked entry %+v", e)
	}

	_, err = s.logbook.GetEntry(ctx, e.ID)
	wantErr(t, err, domain.ErrNotFound)
	_, _, err = s.logbook.OpenFile(ctx, files[0].ID)
	wantErr(t, err, domain.ErrNotFound)

	active, _ := mustList[domain.LogFile](t)(s.logbook.ListFiles(ctx, domain.LogFilter{MissionID: m.ID}))

	all, _ := mustList[domain.LogFile](t)(s.logbook.ListFiles(ctx, domain.LogFilter{MissionID: m.ID, EntryID: e.ID, IncludeRevoked: true}))
	if len(active) != 0 || len(all) != 3 || all[2].Revoked.Reason != "wrong mission" || all[0].Revoked.Reason != "duplicate" {
		t.Errorf("files active %+v all %+v", active, all)
	}

	entries, _ := mustList[domain.LogEntry](t)(s.logbook.ListEntries(ctx, domain.LogFilter{MissionID: m.ID}))
	if len(entries) != 1 || entries[0].ID != free.ID {
		t.Errorf("active entries %+v", entries)
	}

	entries, _ = mustList[domain.LogEntry](t)(s.logbook.ListEntries(ctx, domain.LogFilter{MissionID: m.ID, IncludeRevoked: true}))
	if len(entries) != 2 {
		t.Errorf("all entries %+v", entries)
	}

	_, _, err = s.logbook.ListEntries(ctx, domain.LogFilter{})
	wantErr(t, err, usecase.ErrInvalidFilter)

	// Closing the mission freezes the logbook.
	must[domain.Mission](t)(s.missions.Update(ctx, m.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionClosed)}))
	_, _, err = s.logbook.CreateEntry(ctx, domain.LogEntry{MissionID: m.ID, Text: "late"}, nil)
	wantErr(t, err, domain.ErrMissionClosed)
	_, err = s.logbook.RevokeEntry(ctx, free.ID, "late")
	wantErr(t, err, domain.ErrMissionClosed)
}

func TestLogEntriesAreImmutable(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	s := services{
		missions: usecase.NewMissionService(postgres.NewMissionRepository(pool), postgres.NewCatalogRepository(pool), postgres.NewMissionSettingsRepository(pool)),
		logbook:  usecase.NewLogbookService(postgres.NewLogbookRepository(pool), postgres.NewMissionRepository(pool), nil),
	}
	ctx := asActor(t, userAlice)
	m := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: eventFire}))

	e, _, err := s.logbook.CreateEntry(ctx, domain.LogEntry{MissionID: m.ID, Text: textArrived}, nil)
	if err != nil {
		t.Fatal(err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT set_config('app.actor', 'alice', true)`); err != nil {
		t.Fatal(err)
	}

	if _, err := tx.Exec(ctx, `UPDATE log_entries SET text = 'changed' WHERE id = $1`, e.ID); err == nil ||
		!strings.Contains(err.Error(), "immutable") {
		t.Errorf("update of text: %v", err)
	}
}

func TestTasks(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	ctx := asActor(t, userAlice)
	m := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: eventFire}))

	_, err := s.tasks.Create(ctx, domain.Task{MissionID: m.ID, Name: strings.Repeat("ä", 201)})
	wantErr(t, err, domain.ErrInvalid)
	_, err = s.tasks.Create(ctx, domain.Task{MissionID: m.ID, Name: "x", Description: strings.Repeat("x", 5001)})
	wantErr(t, err, domain.ErrInvalid)
	_, err = s.tasks.Create(ctx, domain.Task{Name: "x"})
	wantErr(t, err, domain.ErrInvalid)

	at := time.Date(2026, 11, 9, 8, 0, 0, 0, time.UTC)

	task := must[domain.Task](t)(s.tasks.Create(ctx, domain.Task{MissionID: m.ID, Name: strings.Repeat("ä", 200), ScheduledAt: &at}))
	if task.MissionID != m.ID || !task.ScheduledAt.Equal(at) || task.DoneAt != nil || task.ArchivedAt != nil || task.CreatedBy != userAlice {
		t.Fatalf("created %+v", task)
	}

	task = must[domain.Task](t)(s.tasks.Update(ctx, task.ID, usecase.TaskPatch{
		Name: usecase.Set("Pump"), ScheduledAt: usecase.Set[*time.Time](nil),
	}))
	if task.Name != "Pump" || task.ScheduledAt != nil {
		t.Errorf("updated %+v", task)
	}

	done := must[domain.Task](t)(s.tasks.MarkDone(asActor(t, userBob), task.ID))
	if done.DoneAt == nil || done.DoneBy != userBob {
		t.Fatalf("done %+v", done)
	}

	again := must[domain.Task](t)(s.tasks.MarkDone(asActor(t, userCarol), task.ID))
	if !again.DoneAt.Equal(*done.DoneAt) || again.DoneBy != userBob {
		t.Errorf("done twice %+v", again)
	}

	undone := must[domain.Task](t)(s.tasks.MarkUndone(ctx, task.ID))
	if undone.DoneAt != nil || undone.DoneBy != "" {
		t.Errorf("undone %+v", undone)
	}

	archived := must[domain.Task](t)(s.tasks.Archive(asActor(t, userBob), task.ID))
	if archived.ArchivedAt == nil || archived.ArchivedBy != userBob {
		t.Errorf("archived %+v", archived)
	}

	list, _ := mustList[domain.Task](t)(s.tasks.List(ctx, domain.TaskFilter{MissionID: m.ID}))
	if len(list) != 1 || list[0].ArchivedAt == nil {
		t.Errorf("archived tasks are listed: %+v", list)
	}

	restored := must[domain.Task](t)(s.tasks.Unarchive(ctx, task.ID))
	if restored.ArchivedAt != nil || restored.ArchivedBy != "" {
		t.Errorf("restored %+v", restored)
	}

	must[domain.Mission](t)(s.missions.Update(ctx, m.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionClosed)}))
	_, err = s.tasks.MarkDone(ctx, task.ID)
	wantErr(t, err, domain.ErrMissionClosed)
	_, err = s.tasks.Create(ctx, domain.Task{MissionID: m.ID, Name: "late"})
	wantErr(t, err, domain.ErrMissionClosed)

	entries, err := s.audit.List(ctx, domain.AuditFilter{EntityType: "tasks", EntityID: task.ID, Limit: 100})
	if err != nil || len(entries) != 6 {
		t.Errorf("task audit entries: %d %v", len(entries), err)
	}
}

func TestMissionSearch(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	ctx := asActor(t, userAlice)

	fire := must[domain.CatalogEntry](t)(s.groups.Create(ctx, eventFire))
	rescue := must[domain.CatalogEntry](t)(s.groups.Create(ctx, "Rescue"))
	building := must[domain.MissionType](t)(s.types.Create(ctx, domain.MissionType{Name: "Building", GroupID: fire.ID}))
	water := must[domain.MissionType](t)(s.types.Create(ctx, domain.MissionType{Name: "Water", GroupID: rescue.ID}))

	blaze := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{
		OccurredEvent: "Blaze in Town Hall", TypeID: building.ID, Tags: []string{"Press", "night"},
		Address: domain.Address{
			Street: "Marktplatz", HouseNumber: "2", City: cityBonn, District: "Zentrum", ObjectName: "Altes Rathaus",
		},
		Callee: "Jane Doe", CalleePhone: "0228 100_1",
	}))
	units := usecase.NewMissionUnitService(postgres.NewMissionUnitRepository(s.pool), s.missionRepo, fakeUnits{
		"u1": {ID: "u1", Name: "RTW 1", CallSign: "Rotkreuz 83-1"},
		"u2": {ID: "u2", Name: "KTW 2", CallSign: "Rotkreuz 85-2"},
	})
	// Closing blaze releases u1; released units still match.
	must[domain.MissionUnit](t)(units.Assign(ctx, blaze.ID, "u1"))
	blaze = must[domain.Mission](t)(s.missions.Update(ctx, blaze.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionClosed)}))
	flood := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{
		OccurredEvent: "Flooded cellar", TypeID: water.ID,
		Address: domain.Address{Street: "Rheinweg", City: "Köln", District: "Deutz"},
		Callee:  "John 50%",
	}))
	storm := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: "Storm damage"}))
	must[domain.MissionUnit](t)(units.Assign(ctx, flood.ID, "u2"))

	ids := func(ms []domain.Mission) []string {
		out := []string{}
		for _, m := range ms {
			out = append(out, m.ID)
		}

		return out
	}
	search := func(q domain.MissionSearch) domain.MissionSearchPage {
		t.Helper()
		return must[domain.MissionSearchPage](t)(s.missions.Search(ctx, q))
	}
	all := []string{storm.ID, flood.ID, blaze.ID}

	day := blaze.CreatedAt.Truncate(time.Second)
	for name, tc := range map[string]struct {
		q    domain.MissionSearch
		want []string
	}{
		"everything":       {domain.MissionSearch{}, all},
		"text event":       {domain.MissionSearch{Text: "town HALL"}, []string{blaze.ID}},
		"text type name":   {domain.MissionSearch{Text: "fire / build"}, []string{blaze.ID}},
		"text tag":         {domain.MissionSearch{Text: "press"}, []string{blaze.ID}},
		"text id":          {domain.MissionSearch{Text: flood.ID}, []string{flood.ID}},
		"text no span":     {domain.MissionSearch{Text: "rathaus\nmarkt"}, []string{}},
		"event":            {domain.MissionSearch{OccurredEvent: "flood"}, []string{flood.ID}},
		"status closed":    {domain.MissionSearch{Status: domain.MissionClosed}, []string{blaze.ID}},
		"status draft":     {domain.MissionSearch{Status: domain.MissionDraft}, []string{storm.ID, flood.ID}},
		"type group":       {domain.MissionSearch{TypeGroupID: rescue.ID}, []string{flood.ID}},
		"type":             {domain.MissionSearch{TypeID: building.ID}, []string{blaze.ID}},
		"street":           {domain.MissionSearch{Street: "markt"}, []string{blaze.ID}},
		"city umlaut":      {domain.MissionSearch{City: "KÖLN"}, []string{flood.ID}},
		"district":         {domain.MissionSearch{District: "deu"}, []string{flood.ID}},
		"object":           {domain.MissionSearch{ObjectName: "rathaus"}, []string{blaze.ID}},
		"callee phone":     {domain.MissionSearch{Callee: "0228"}, []string{blaze.ID}},
		"wildcards":        {domain.MissionSearch{Callee: "0%"}, []string{flood.ID}},
		"underscore":       {domain.MissionSearch{Callee: "100_"}, []string{blaze.ID}},
		"tag substring":    {domain.MissionSearch{Tag: "nig"}, []string{blaze.ID}},
		"unit released":    {domain.MissionSearch{Unit: "rtw"}, []string{blaze.ID}},
		"unit call sign":   {domain.MissionSearch{Unit: "kreuz 8"}, []string{flood.ID, blaze.ID}},
		"unit id":          {domain.MissionSearch{Unit: "u2"}, []string{flood.ID}},
		"unit none":        {domain.MissionSearch{Unit: "HLF"}, []string{}},
		"combined":         {domain.MissionSearch{City: "bonn", Tag: "press", Status: domain.MissionDraft}, []string{}},
		"created from":     {domain.MissionSearch{CreatedFrom: day}, all},
		"created to":       {domain.MissionSearch{CreatedTo: day}, []string{}},
		"created in range": {domain.MissionSearch{CreatedFrom: day, CreatedTo: day.Add(time.Hour)}, all},
		"sort type":        {domain.MissionSearch{Sort: domain.MissionSortType}, []string{storm.ID, blaze.ID, flood.ID}},
		"sort type desc":   {domain.MissionSearch{Sort: domain.MissionSortType, Order: domain.SortDescending}, []string{flood.ID, blaze.ID, storm.ID}},
		"sort event":       {domain.MissionSearch{Sort: domain.MissionSortEvent}, []string{blaze.ID, flood.ID, storm.ID}},
		"sort city":        {domain.MissionSearch{Sort: domain.MissionSortCity}, []string{storm.ID, blaze.ID, flood.ID}},
		"sort location":    {domain.MissionSearch{Sort: domain.MissionSortLocation}, []string{storm.ID, blaze.ID, flood.ID}},
		// Equal keys (storm and flood are drafts) stay newest first.
		"sort status":       {domain.MissionSearch{Sort: domain.MissionSortStatus}, []string{storm.ID, flood.ID, blaze.ID}},
		"sort created asc":  {domain.MissionSearch{Order: domain.SortAscending}, []string{blaze.ID, flood.ID, storm.ID}},
		"sort created desc": {domain.MissionSearch{Sort: domain.MissionSortCreated}, all},
	} {
		got := search(tc.q)
		if !slices.Equal(ids(got.Missions), tc.want) || got.Total != len(tc.want) {
			t.Errorf("%s: %v (total %d), want %v", name, ids(got.Missions), got.Total, tc.want)
		}
	}

	// Pages: the total counts every match; a page past the end is empty.
	for page, want := range map[int][]string{1: {storm.ID, flood.ID}, 2: {blaze.ID}, 3: {}} {
		got := search(domain.MissionSearch{Page: page, PageSize: 2})
		if !slices.Equal(ids(got.Missions), want) || got.Total != 3 || got.Page != page || got.PageSize != 2 {
			t.Errorf("page %d: %v total %d page %d size %d, want %v", page, ids(got.Missions), got.Total, got.Page, got.PageSize, want)
		}
	}

	if got := search(domain.MissionSearch{}); got.Page != 1 || got.PageSize != usecase.DefaultPageLimit {
		t.Errorf("defaults: page %d size %d", got.Page, got.PageSize)
	}

	if got := search(domain.MissionSearch{PageSize: 10_000}); got.PageSize != usecase.MaxPageLimit {
		t.Errorf("capped page size %d", got.PageSize)
	}

	// Unlike List, the search ignores the closed missions' retention.
	if list, err := s.missionRepo.List(ctx, domain.MissionFilter{ClosedSince: time.Now().Add(time.Hour), Limit: 10}); err != nil || len(list) != 2 {
		t.Errorf("list with retention: %d, %v", len(list), err)
	}

	for _, q := range []domain.MissionSearch{
		{Status: "bogus"},
		{TypeID: "x"},
		{TypeGroupID: "x"},
		{CreatedFrom: day, CreatedTo: day},
		{Page: -1},
		{PageSize: -1},
		{Sort: "bogus"},
		{Order: "sideways"},
	} {
		_, err := s.missions.Search(ctx, q)
		wantErr(t, err, usecase.ErrInvalidFilter)
	}
}
