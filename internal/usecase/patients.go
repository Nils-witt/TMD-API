package usecase

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// latestTimeZoneOffset is how far ahead of UTC the earliest time zone is: a
// birth date is in the future only once it is in the future everywhere.
const latestTimeZoneOffset = 14 * time.Hour

// PatientService manages patients. Reading them needs
// domain.PermissionPatientsView, writing domain.PermissionPatientsEdit and
// deleting domain.PermissionPatientsManage (else domain.ErrForbidden). A
// caller sees the patients linked to a mission in its session's scope; the
// others do not exist (domain.ErrNotFound), and links to missions outside
// it show only the mission's ID and name (domain.PatientMission.OutOfScope).
// Patients whose missions all closed long ago (domain.Patient.Hidden)
// additionally need domain.PermissionPatientsHistoryView and cannot be
// changed.
type PatientService struct {
	repo PatientRepository
	now  func() time.Time
}

// NewPatientService creates a PatientService.
func NewPatientService(repo PatientRepository) *PatientService {
	return &PatientService{repo: repo, now: time.Now}
}

// PatientPatch is a change of a patient's fields; empty text clears one.
type PatientPatch struct {
	FirstName Field[string]
	LastName  Field[string]
	BirthDate Field[*time.Time]
	Event     Field[string]
}

// List returns a page of the patients matching f, newest first, and the
// cursor of the next page (empty on the last one). f.Words and f.Event are
// matched as given; f.VisibleSince is set from the caller's permissions.
func (s *PatientService) List(ctx context.Context, f domain.PatientFilter) ([]domain.Patient, string, error) {
	if err := requirePermission(ctx, domain.PermissionPatientsView); err != nil {
		return nil, "", err
	}
	page, want, err := normalizePage(f.Page)
	if err != nil {
		return nil, "", err
	}
	f.Page = page
	if f.MissionID != "" && !validID(f.MissionID) {
		return nil, "", fmt.Errorf("%w: mission is not a UUID", ErrInvalidFilter)
	}
	f.Scope = strings.ToLower(strings.TrimSpace(f.Scope))
	if f.Scope != "" && f.Scope != domain.MissionScopeGlobal && !validID(f.Scope) {
		return nil, "", fmt.Errorf("%w: scope is neither a UUID nor %q", ErrInvalidFilter, domain.MissionScopeGlobal)
	}
	if scope := domain.ScopeFilterFrom(ctx); scope != "" {
		if f.Scope != "" && f.Scope != scope {
			return []domain.Patient{}, "", nil
		}
		f.Scope = scope
	}
	f.Words = slices.DeleteFunc(slices.Clone(f.Words), func(w string) bool { return strings.TrimSpace(w) == "" })
	f.Event = strings.TrimSpace(f.Event)
	f.VisibleSince = time.Time{}
	if !domain.PermissionsFrom(ctx).Has(domain.PermissionPatientsHistoryView) {
		f.VisibleSince = s.now().Add(-domain.ClosedMissionRetention)
	}
	patients, err := s.repo.List(ctx, f)
	if err != nil {
		return nil, "", fmt.Errorf("listing patients: %w", err)
	}
	patients, next := pageOf(patients, want, func(p domain.Patient) string { return p.ID })
	for i := range patients {
		markScope(ctx, &patients[i])
	}
	return patients, next, nil
}

// markScope marks the links of p to missions outside the caller's session
// scope.
func markScope(ctx context.Context, p *domain.Patient) {
	for i, m := range p.Missions {
		p.Missions[i].OutOfScope = !domain.InScope(ctx, m.MissionScopeID)
	}
}

// inScope reports whether p is linked to a mission in the caller's scope.
func inScope(ctx context.Context, p domain.Patient) bool {
	return slices.ContainsFunc(p.Missions, func(m domain.PatientMission) bool { return domain.InScope(ctx, m.MissionScopeID) })
}

// missionInScope is the MissionGuard part of linking: the mission must be in
// the caller's scope, else it does not exist for it.
func missionInScope(ctx context.Context, m domain.Mission) error {
	if !domain.InScope(ctx, m.ScopeID) {
		return fmt.Errorf("%w: mission %q does not exist", domain.ErrInvalidReference, m.ID)
	}
	return nil
}

// SearchWords splits a name search into the words PatientFilter.Words
// matches, at white space and commas ("Doe, Jane").
func SearchWords(q string) []string {
	return strings.FieldsFunc(q, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' })
}

// Get returns the patient with the UUID id.
func (s *PatientService) Get(ctx context.Context, id string) (domain.Patient, error) {
	if err := requirePermission(ctx, domain.PermissionPatientsView); err != nil {
		return domain.Patient{}, err
	}
	if err := requireID(id); err != nil {
		return domain.Patient{}, err
	}
	p, err := s.repo.Get(ctx, id)
	if err == nil {
		err = s.requireVisible(ctx, p)
	}
	if err != nil {
		return domain.Patient{}, fmt.Errorf("loading patient %q: %w", id, err)
	}
	markScope(ctx, &p)
	return p, nil
}

// Create adds a patient linked to the missions missionIDs: at least one, all
// open.
func (s *PatientService) Create(ctx context.Context, p domain.Patient, missionIDs []string) (domain.Patient, error) {
	if err := requirePermission(ctx, domain.PermissionPatientsEdit); err != nil {
		return domain.Patient{}, err
	}
	p = domain.Patient{FirstName: p.FirstName, LastName: p.LastName, BirthDate: p.BirthDate, Event: p.Event}
	if err := s.normalize(&p); err != nil {
		return domain.Patient{}, err
	}
	ids, err := checkPatientMissions(missionIDs)
	if err != nil {
		return domain.Patient{}, err
	}
	out, err := s.repo.Create(ctx, p, ids, func(m domain.Mission) error {
		if err := missionInScope(ctx, m); err != nil {
			return err
		}
		if m.Status == domain.MissionClosed {
			return fmt.Errorf("%w: mission %q is closed", domain.ErrInvalidReference, m.ID)
		}
		return nil
	})
	if err != nil {
		return domain.Patient{}, fmt.Errorf("creating patient: %w", err)
	}
	markScope(ctx, &out)
	return out, nil
}

// Update changes the fields of the patient with the UUID id, whatever the
// state of its missions.
func (s *PatientService) Update(ctx context.Context, id string, patch PatientPatch) (domain.Patient, error) {
	if err := s.requireWrite(ctx, id); err != nil {
		return domain.Patient{}, err
	}
	p, err := s.repo.Update(ctx, id, func(p *domain.Patient) error {
		patch.FirstName.apply(&p.FirstName)
		patch.LastName.apply(&p.LastName)
		patch.BirthDate.apply(&p.BirthDate)
		patch.Event.apply(&p.Event)
		return s.normalize(p)
	}, s.writable(ctx))
	if err != nil {
		return domain.Patient{}, fmt.Errorf("updating patient %q: %w", id, err)
	}
	markScope(ctx, &p)
	return p, nil
}

// Delete soft-deletes the patient with the UUID id and its links, whatever
// the state of its missions.
func (s *PatientService) Delete(ctx context.Context, id string) error {
	if err := requirePermission(ctx, domain.PermissionPatientsManage); err != nil {
		return err
	}
	if err := s.requireWrite(ctx, id); err != nil {
		return err
	}
	if err := s.repo.Delete(ctx, id, s.writable(ctx)); err != nil {
		return fmt.Errorf("deleting patient %q: %w", id, err)
	}
	return nil
}

// Link links the patient with the UUID id to the open mission missionID.
func (s *PatientService) Link(ctx context.Context, id, missionID string) (domain.Patient, error) {
	if err := s.requireWrite(ctx, id); err != nil {
		return domain.Patient{}, err
	}
	if err := checkRequiredRef("mission", missionID); err != nil {
		return domain.Patient{}, err
	}
	writable := s.writable(ctx)
	p, err := s.repo.AddMission(ctx, id, missionID, func(p domain.Patient) error {
		if err := writable(p); err != nil {
			return err
		}
		if _, ok := p.Link(missionID); ok {
			return fmt.Errorf("%w: the patient is already linked to mission %q", domain.ErrConflict, missionID)
		}
		return nil
	}, s.linkGuard(ctx))
	if err != nil {
		return domain.Patient{}, fmt.Errorf("linking patient %q: %w", id, err)
	}
	markScope(ctx, &p)
	return p, nil
}

// Unlink removes the link of the patient with the UUID id to the open
// mission missionID. The last link is never removed.
func (s *PatientService) Unlink(ctx context.Context, id, missionID string) (domain.Patient, error) {
	if err := s.requireWrite(ctx, id); err != nil {
		return domain.Patient{}, err
	}
	if !validID(missionID) {
		return domain.Patient{}, fmt.Errorf("%w: invalid mission id %q", domain.ErrNotFound, missionID)
	}
	writable := s.writable(ctx)
	p, err := s.repo.RemoveMission(ctx, id, missionID, func(p domain.Patient) error {
		if err := writable(p); err != nil {
			return err
		}
		link, ok := p.Link(missionID)
		// A link to a mission outside the caller's scope cannot be removed:
		// the caller cannot see that mission.
		if !ok || !domain.InScope(ctx, link.MissionScopeID) {
			return fmt.Errorf("%w: the patient is not linked to mission %q", domain.ErrNotFound, missionID)
		}
		if len(p.Missions) == 1 {
			return fmt.Errorf("%w: the last mission of a patient cannot be unlinked", domain.ErrConflict)
		}
		return nil
	}, s.linkGuard(ctx))
	if err != nil {
		return domain.Patient{}, fmt.Errorf("unlinking patient %q: %w", id, err)
	}
	markScope(ctx, &p)
	return p, nil
}

// linkGuard is the MissionGuard of linking and unlinking: the mission must
// be in the caller's scope and open (frozenLinks).
func (s *PatientService) linkGuard(ctx context.Context) MissionGuard {
	return func(m domain.Mission) error {
		if err := missionInScope(ctx, m); err != nil {
			return err
		}
		return frozenLinks(m)
	}
}

// frozenLinks is the MissionGuard of linking and unlinking: the links to a
// closed mission are frozen.
func frozenLinks(m domain.Mission) error {
	if m.Status == domain.MissionClosed {
		return fmt.Errorf("%w: the patient links of mission %q are frozen", domain.ErrMissionClosed, m.ID)
	}
	return nil
}

// requireWrite checks the permission and id of a write.
func (s *PatientService) requireWrite(ctx context.Context, id string) error {
	if err := requirePermission(ctx, domain.PermissionPatientsEdit); err != nil {
		return err
	}
	return requireID(id)
}

// writable is the PatientCheck of every write to an existing patient: it
// must be visible and not historic (historic patients are read-only).
func (s *PatientService) writable(ctx context.Context) PatientCheck {
	return func(p domain.Patient) error {
		if err := s.requireVisible(ctx, p); err != nil {
			return err
		}
		if p.Hidden(s.now()) {
			return fmt.Errorf("%w: the missions of patient %q closed more than %s ago: it cannot be changed",
				domain.ErrForbidden, p.ID, domain.ClosedMissionRetention)
		}
		return nil
	}
}

// requireVisible hides p if it is hidden from the caller of ctx: outside
// its session's scope, or historic without
// domain.PermissionPatientsHistoryView.
func (s *PatientService) requireVisible(ctx context.Context, p domain.Patient) error {
	if !inScope(ctx, p) {
		return fmt.Errorf("%w: patient %q", domain.ErrNotFound, p.ID)
	}
	if p.Hidden(s.now()) && !domain.PermissionsFrom(ctx).Has(domain.PermissionPatientsHistoryView) {
		return fmt.Errorf("%w: patient %q", domain.ErrNotFound, p.ID)
	}
	return nil
}

// normalize trims the text fields of p, truncates its birth date to the day
// and validates them.
func (s *PatientService) normalize(p *domain.Patient) error {
	for _, f := range []struct {
		name  string
		value *string
	}{{"first_name", &p.FirstName}, {"last_name", &p.LastName}, {"event", &p.Event}} {
		*f.value = strings.TrimSpace(*f.value)
		if err := checkMaxLen(f.name, *f.value, domain.MaxPatientTextLength); err != nil {
			return err
		}
	}
	if p.BirthDate != nil {
		y, m, d := p.BirthDate.Date()
		day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		ly, lm, ld := s.now().UTC().Add(latestTimeZoneOffset).Date()
		if day.After(time.Date(ly, lm, ld, 0, 0, 0, 0, time.UTC)) {
			return fmt.Errorf("%w: birth_date is in the future", domain.ErrInvalid)
		}
		p.BirthDate = &day
	}
	return nil
}

// checkPatientMissions validates the missions a patient is created with and
// removes duplicates.
func checkPatientMissions(ids []string) ([]string, error) {
	var out []string
	for _, id := range ids {
		if err := checkRequiredRef("missions", id); err != nil {
			return nil, err
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	switch {
	case len(out) == 0:
		return nil, fmt.Errorf("%w: missions must name at least one mission", domain.ErrInvalidReference)
	case len(out) > domain.MaxPatientMissions:
		return nil, fmt.Errorf("%w: missions names more than %d missions", domain.ErrInvalid, domain.MaxPatientMissions)
	}
	return out, nil
}

// requirePermission fails with domain.ErrForbidden unless the caller of ctx
// holds the permission name. For a functional permission without a session
// the error also wraps domain.ErrSessionRequired.
func requirePermission(ctx context.Context, name string) error {
	if domain.PermissionsFrom(ctx).Has(name) {
		return nil
	}
	if _, ok := domain.SessionFrom(ctx); !ok && domain.IsPermissionOfKind(name, domain.PermissionFunctional) {
		return fmt.Errorf("%w: needs permission %s: %w", domain.ErrForbidden, name, domain.ErrSessionRequired)
	}
	return fmt.Errorf("%w: needs permission %s", domain.ErrForbidden, name)
}
