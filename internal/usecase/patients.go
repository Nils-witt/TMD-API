package usecase

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/slicesx"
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
	// CriticalCategory: empty sets domain.PatientCriticalNotSet.
	CriticalCategory Field[domain.PatientCriticalCategory]
	// MedicalCategoryID: empty clears it.
	MedicalCategoryID Field[string]
}

// validateOptionalIDs fails for the first non-empty value of ids, by filter
// name, that is not a UUID.
func validateOptionalIDs(ids map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(ids)) {
		if id := ids[name]; id != "" && !validID(id) {
			return fmt.Errorf("%w: %s is not a UUID", ErrInvalidFilter, name)
		}
	}

	return nil
}

// restrictPatientFilter validates the IDs in f and narrows it to the UHS and
// scope of the caller's session. It reports false when f asks for patients
// outside of them, which the caller cannot see.
func restrictPatientFilter(ctx context.Context, f *domain.PatientFilter) (bool, error) {
	if err := validateOptionalIDs(map[string]string{"mission": f.MissionID, "uhs": f.UHSID}); err != nil {
		return false, err
	}

	// An UHS session sees only the patients currently in its UHS.
	if own := domain.SessionUHS(ctx); own != "" {
		if f.UHSID != "" && f.UHSID != own {
			return false, nil
		}

		f.UHSID = own
	}

	f.Scope = strings.ToLower(strings.TrimSpace(f.Scope))
	if f.Scope != "" && f.Scope != domain.MissionScopeGlobal && !validID(f.Scope) {
		return false, fmt.Errorf("%w: scope is neither a UUID nor %q", ErrInvalidFilter, domain.MissionScopeGlobal)
	}

	if scope := domain.ScopeFilterFrom(ctx); scope != "" {
		if f.Scope != "" && f.Scope != scope {
			return false, nil
		}

		f.Scope = scope
	}

	return true, nil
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

	visible, err := restrictPatientFilter(ctx, &f)
	if err != nil || !visible {
		return []domain.Patient{}, "", err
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
// scope. An UHS session holds no missions.view, so it sees every mission by
// name only.
func markScope(ctx context.Context, p *domain.Patient) {
	uhs := domain.SessionUHS(ctx) != ""
	for i, m := range p.Missions {
		p.Missions[i].OutOfScope = uhs || !domain.InScope(ctx, m.MissionScopeID)
	}
}

// inScope reports whether p is linked to a mission in the caller's scope or
// its current (or last) UHS is in it.
func inScope(ctx context.Context, p domain.Patient) bool {
	if p.Stay != nil && domain.InScope(ctx, p.Stay.UHSScopeID) {
		return true
	}

	return slices.ContainsFunc(p.Missions, func(m domain.PatientMission) bool { return domain.InScope(ctx, m.MissionScopeID) })
}

// errUHSSession refuses what an UHS session may not do.
func errUHSSession(what string) error {
	return fmt.Errorf("%w: an UHS function cannot %s", domain.ErrForbidden, what)
}

// refuseInUHSSession fails for an UHS session, which may not do what.
func refuseInUHSSession(ctx context.Context, what string) error {
	if domain.SessionUHS(ctx) != "" {
		return errUHSSession(what)
	}

	return nil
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

// Create adds a patient linked to the missions missionIDs (all open) and,
// if uhsID is set, in that UHS (active, in the caller's scope). One of the
// two is required; with only the UHS it is a walk-in. An UHS session may
// only add walk-ins to its own UHS.
func (s *PatientService) Create(ctx context.Context, p domain.Patient, missionIDs []string, uhsID string) (domain.Patient, error) {
	if err := requirePermission(ctx, domain.PermissionPatientsEdit); err != nil {
		return domain.Patient{}, err
	}

	p = domain.Patient{
		FirstName: p.FirstName, LastName: p.LastName, BirthDate: p.BirthDate, Event: p.Event,
		CriticalCategory: p.CriticalCategory, MedicalCategoryID: p.MedicalCategoryID,
	}
	if err := s.normalize(&p); err != nil {
		return domain.Patient{}, err
	}

	if own := domain.SessionUHS(ctx); own != "" {
		if len(missionIDs) > 0 {
			return domain.Patient{}, errUHSSession("link patients to missions")
		}

		if uhsID != own {
			return domain.Patient{}, errUHSSession("add patients to another UHS")
		}
	}

	if uhsID != "" {
		if err := checkRequiredRef("uhs", uhsID); err != nil {
			return domain.Patient{}, err
		}
	}

	ids, err := checkPatientMissions(missionIDs, uhsID != "")
	if err != nil {
		return domain.Patient{}, err
	}

	out, err := s.repo.Create(ctx, NewPatient{Patient: p, MissionIDs: ids, UHSID: uhsID}, func(m domain.Mission) error {
		if err := missionInScope(ctx, m); err != nil {
			return err
		}

		if m.Status == domain.MissionClosed {
			return fmt.Errorf("%w: mission %q is closed", domain.ErrInvalidReference, m.ID)
		}

		return nil
	}, uhsGuard(ctx))
	if err != nil {
		return domain.Patient{}, fmt.Errorf("creating patient: %w", err)
	}

	markScope(ctx, &out)

	return out, nil
}

// uhsGuard is the UHSGuard of starting a stay: the UHS must be in the
// caller's scope (else it does not exist for it) and active.
func uhsGuard(ctx context.Context) UHSGuard {
	return func(u domain.UHS) error {
		if !domain.InScope(ctx, u.ScopeID) {
			return fmt.Errorf("%w: UHS %q does not exist", domain.ErrInvalidReference, u.ID)
		}

		if !u.Active {
			return fmt.Errorf("%w: UHS %q is inactive", domain.ErrConflict, u.Name)
		}

		return nil
	}
}

// AssignUHS moves the patient with the UUID id into the UHS uhsID (active,
// in the caller's scope), ending its current stay. Not for UHS sessions.
func (s *PatientService) AssignUHS(ctx context.Context, id, uhsID string) (domain.Patient, error) {
	if err := s.requireWrite(ctx, id); err != nil {
		return domain.Patient{}, err
	}

	if err := refuseInUHSSession(ctx, "move patients to another UHS"); err != nil {
		return domain.Patient{}, err
	}

	if err := checkRequiredRef("uhs", uhsID); err != nil {
		return domain.Patient{}, err
	}

	p, err := s.repo.AssignUHS(ctx, id, uhsID, s.writable(ctx), uhsGuard(ctx))
	if err != nil {
		return domain.Patient{}, fmt.Errorf("assigning patient %q to an UHS: %w", id, err)
	}

	markScope(ctx, &p)

	return p, nil
}

// ArriveUHS marks the patient with the UUID id as arrived in its current
// UHS (also by its UHS session). Without a stay it is domain.ErrNotFound;
// an arrived patient stays as it is.
func (s *PatientService) ArriveUHS(ctx context.Context, id string) (domain.Patient, error) {
	if err := s.requireWrite(ctx, id); err != nil {
		return domain.Patient{}, err
	}

	p, err := s.repo.ArriveUHS(ctx, id, s.writable(ctx))
	if err != nil {
		return domain.Patient{}, fmt.Errorf("marking patient %q as arrived: %w", id, err)
	}

	markScope(ctx, &p)

	return p, nil
}

// ReleaseUHS ends the current stay of the patient with the UUID id for
// reason (required), also in an UHS of another scope. Without one it is
// domain.ErrNotFound.
func (s *PatientService) ReleaseUHS(ctx context.Context, id, reason string) (domain.Patient, error) {
	if err := s.requireWrite(ctx, id); err != nil {
		return domain.Patient{}, err
	}

	reason, err := removalReason(reason)
	if err != nil {
		return domain.Patient{}, err
	}

	p, err := s.repo.ReleaseUHS(ctx, id, reason, s.writable(ctx))
	if err != nil {
		return domain.Patient{}, fmt.Errorf("releasing patient %q from its UHS: %w", id, err)
	}

	markScope(ctx, &p)

	return p, nil
}

// CheckoutUHS ends the current stay of the patient with the UUID id as a
// checkout (also by its UHS session): the patient was there and leaves, as
// against ReleaseUHS for one assigned in error. Without a stay it is
// domain.ErrNotFound; an inbound patient is domain.ErrConflict.
func (s *PatientService) CheckoutUHS(ctx context.Context, id string) (domain.Patient, error) {
	if err := s.requireWrite(ctx, id); err != nil {
		return domain.Patient{}, err
	}

	p, err := s.repo.CheckoutUHS(ctx, id, s.writable(ctx))
	if err != nil {
		return domain.Patient{}, fmt.Errorf("checking patient %q out of its UHS: %w", id, err)
	}

	markScope(ctx, &p)

	return p, nil
}

// Stays returns the UHS stays of the patient with the UUID id, newest
// first.
func (s *PatientService) Stays(ctx context.Context, id string) ([]domain.PatientStay, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}

	stays, err := s.repo.Stays(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("loading the stays of patient %q: %w", id, err)
	}

	stays = slicesx.NonNil(stays)

	return stays, nil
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
		patch.CriticalCategory.apply(&p.CriticalCategory)
		patch.MedicalCategoryID.apply(&p.MedicalCategoryID)

		return s.normalize(p)
	}, s.writable(ctx))
	if err != nil {
		return domain.Patient{}, fmt.Errorf("updating patient %q: %w", id, err)
	}

	markScope(ctx, &p)

	return p, nil
}

// Delete soft-deletes the patient with the UUID id and its links for reason
// (required), whatever the state of its missions. Patients are never
// removed from the database.
func (s *PatientService) Delete(ctx context.Context, id, reason string) error {
	if err := requirePermission(ctx, domain.PermissionPatientsManage); err != nil {
		return err
	}

	if err := refuseInUHSSession(ctx, "delete patients"); err != nil {
		return err
	}

	if err := s.requireWrite(ctx, id); err != nil {
		return err
	}

	reason, err := removalReason(reason)
	if err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, id, reason, s.writable(ctx)); err != nil {
		return fmt.Errorf("deleting patient %q: %w", id, err)
	}

	return nil
}

// Link links the patient with the UUID id to the open mission missionID.
func (s *PatientService) Link(ctx context.Context, id, missionID string) (domain.Patient, error) {
	if err := s.requireWrite(ctx, id); err != nil {
		return domain.Patient{}, err
	}

	if err := refuseInUHSSession(ctx, "link patients to missions"); err != nil {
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
// mission missionID for reason (required). The last link is removed only
// while the patient is in an UHS.
func (s *PatientService) Unlink(ctx context.Context, id, missionID, reason string) (domain.Patient, error) {
	if err := s.requireWrite(ctx, id); err != nil {
		return domain.Patient{}, err
	}

	if err := refuseInUHSSession(ctx, "unlink patients from missions"); err != nil {
		return domain.Patient{}, err
	}

	if !validID(missionID) {
		return domain.Patient{}, fmt.Errorf("%w: invalid mission id %q", domain.ErrNotFound, missionID)
	}

	reason, err := removalReason(reason)
	if err != nil {
		return domain.Patient{}, err
	}

	writable := s.writable(ctx)

	p, err := s.repo.RemoveMission(ctx, id, missionID, reason, func(p domain.Patient) error {
		if err := writable(p); err != nil {
			return err
		}

		link, ok := p.Link(missionID)
		// A link to a mission outside the caller's scope cannot be removed:
		// the caller cannot see that mission.
		if !ok || !domain.InScope(ctx, link.MissionScopeID) {
			return fmt.Errorf("%w: the patient is not linked to mission %q", domain.ErrNotFound, missionID)
		}

		if len(p.Missions) == 1 && p.CurrentStay() == nil {
			return fmt.Errorf("%w: the last mission of a patient outside an UHS cannot be unlinked", domain.ErrConflict)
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

// removalReason trims and validates the reason of deleting a patient,
// unlinking it or removing it from an UHS.
func removalReason(reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	if err := checkNotBlank("reason", reason); err != nil {
		return "", err
	}

	if err := checkMaxLen("reason", reason, domain.MaxRemovalReasonLength); err != nil {
		return "", err
	}

	return reason, nil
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
			return fmt.Errorf("%w: patient %q closed more than %s ago: it cannot be changed",
				domain.ErrForbidden, p.ID, domain.ClosedMissionRetention)
		}

		return nil
	}
}

// requireVisible hides p if it is hidden from the caller of ctx: outside
// its session's scope or UHS, or historic without
// domain.PermissionPatientsHistoryView.
func (s *PatientService) requireVisible(ctx context.Context, p domain.Patient) error {
	if !inScope(ctx, p) || !domain.InUHS(ctx, p) {
		return fmt.Errorf("%w: patient %q", domain.ErrNotFound, p.ID)
	}

	if p.Hidden(s.now()) && !domain.PermissionsFrom(ctx).Has(domain.PermissionPatientsHistoryView) {
		return fmt.Errorf("%w: patient %q", domain.ErrNotFound, p.ID)
	}

	return nil
}

// normalize trims the text fields of p, truncates its birth date to the day,
// defaults its critical category and validates them.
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

	if p.CriticalCategory == "" {
		p.CriticalCategory = domain.PatientCriticalNotSet
	}

	if !p.CriticalCategory.Valid() {
		return fmt.Errorf("%w: critical_category must be red, yellow, green or not_set", domain.ErrInvalid)
	}

	return checkRef("medical_category", p.MedicalCategoryID)
}

// checkPatientMissions validates the missions a patient is created with and
// removes duplicates. None are needed for a patient created in an UHS
// (inUHS).
func checkPatientMissions(ids []string, inUHS bool) ([]string, error) {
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
	case len(out) == 0 && !inUHS:
		return nil, fmt.Errorf("%w: missions must name at least one mission, or uhs an UHS", domain.ErrInvalidReference)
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
