package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/slicesx"
)

// MissionService manages missions. Callers need domain.PermissionMissionsView
// to read, domain.PermissionMissionsEdit to create and change and
// domain.PermissionMissionsManage to close, delete or move missions to
// another scope, and see only the missions of their session's scope. A
// mission moves only between scopes of the same type, so an exercise never
// ends up among real deployments.
type MissionService struct {
	repo       MissionRepository
	scopeTypes ScopeTypeReader
	settings   MissionSettingsReader
}

// NewMissionService creates a MissionService; settings name the fields a new
// mission must have.
func NewMissionService(repo MissionRepository, scopeTypes ScopeTypeReader, settings MissionSettingsReader) *MissionService {
	return &MissionService{repo: repo, scopeTypes: scopeTypes, settings: settings}
}

// MissionPatch is a change of a mission. Tags replaces all tags; TagsAdd and
// TagsRemove are applied afterwards, a tag in both is kept (add wins).
type MissionPatch struct {
	OccurredEvent      Field[string]
	Status             Field[domain.MissionStatus]
	Tags               Field[[]string]
	TagsAdd            []string
	TagsRemove         []string
	TypeID             Field[string]
	ScopeID            Field[string]
	AddressStreet      Field[string]
	AddressHouseNumber Field[string]
	AddressCity        Field[string]
	AddressDistrict    Field[string]
	AddressObjectName  Field[string]
	AddressCoordinates Field[*domain.Coordinates]
	Destination        AddressPatch
	Callee             Field[string]
	CalleePhone        Field[string]
}

// AddressPatch is a change of a domain.Address.
type AddressPatch struct {
	Street      Field[string]
	HouseNumber Field[string]
	City        Field[string]
	District    Field[string]
	ObjectName  Field[string]
	Coordinates Field[*domain.Coordinates]
}

// Values returns the address the patch sets, unset fields empty.
func (p AddressPatch) Values() domain.Address {
	var a domain.Address
	p.apply(&a)

	return a
}

func (p AddressPatch) apply(a *domain.Address) {
	p.Street.apply(&a.Street)
	p.HouseNumber.apply(&a.HouseNumber)
	p.City.apply(&a.City)
	p.District.apply(&a.District)
	p.ObjectName.apply(&a.ObjectName)
	p.Coordinates.apply(&a.Coordinates)
}

// List returns a page of missions matching f, newest first, and the cursor of
// the next page (empty on the last one).
func (s *MissionService) List(ctx context.Context, f domain.MissionFilter) ([]domain.Mission, string, error) {
	page, want, err := normalizePage(f.Page)
	if err != nil {
		return nil, "", err
	}

	f.Page = page

	if err := requirePermission(ctx, domain.PermissionMissionsView); err != nil {
		return nil, "", err
	}

	f.Scope = domain.ScopeFilterFrom(ctx)
	if f.Status != "" && !f.Status.Valid() {
		return nil, "", fmt.Errorf("%w: unknown status %q", ErrInvalidFilter, f.Status)
	}

	if f.IncludeClosed && !domain.PermissionsFrom(ctx).Has(domain.PermissionMissionsHistorySearch) {
		return nil, "", fmt.Errorf("%w: historic needs permission %s", domain.ErrForbidden, domain.PermissionMissionsHistorySearch)
	}

	cutoff := time.Now().Add(-domain.ClosedMissionRetention)

	f.ClosedSince = time.Time{}
	if !f.IncludeClosed {
		f.ClosedSince = cutoff
	}

	missions, err := s.repo.List(ctx, f)
	if err != nil {
		return nil, "", fmt.Errorf("listing missions: %w", err)
	}

	missions, next := pageOf(missions, want, func(m domain.Mission) string { return m.ID })
	hideClosedDetails(ctx, missions, cutoff)

	return missions, next, nil
}

// hidesClosedDetails reports whether the caller sees missions closed long ago
// without their details.
func hidesClosedDetails(ctx context.Context) bool {
	return !domain.PermissionsFrom(ctx).Has(domain.PermissionMissionsHistoryDetails)
}

// hideClosedDetails removes the details of the missions closed before cutoff
// unless the caller has domain.PermissionMissionsHistoryDetails.
func hideClosedDetails(ctx context.Context, missions []domain.Mission, cutoff time.Time) {
	if !hidesClosedDetails(ctx) {
		return
	}

	for i, m := range missions {
		if m.ClosedBefore(cutoff) {
			missions[i] = m.WithoutDetails()
		}
	}
}

// Search returns the page q.Page (default 1) of the missions matching q,
// with q.PageSize (default DefaultPageLimit, at most MaxPageLimit) missions,
// ordered by q.Sort (default created) in q.Order (default descending for
// created, else ascending). Unlike List it includes missions closed long ago
// if the caller has domain.PermissionMissionsHistorySearch; without
// domain.PermissionMissionsHistoryDetails they come without their details,
// and the filters and sort keys on details do not use them.
func (s *MissionService) Search(ctx context.Context, q domain.MissionSearch) (domain.MissionSearchPage, error) {
	if err := normalizeSearch(&q); err != nil {
		return domain.MissionSearchPage{}, err
	}

	if err := requirePermission(ctx, domain.PermissionMissionsView); err != nil {
		return domain.MissionSearchPage{}, err
	}

	scope, ok := domain.NarrowScopeFilter(ctx, q.Scope)
	if !ok {
		return domain.MissionSearchPage{Missions: []domain.Mission{}, Page: q.Page, PageSize: q.PageSize}, nil
	}

	q.Scope = scope

	cutoff := time.Now().Add(-domain.ClosedMissionRetention)

	q.ClosedSince, q.DetailsSince = time.Time{}, time.Time{}
	if !domain.PermissionsFrom(ctx).Has(domain.PermissionMissionsHistorySearch) {
		q.ClosedSince = cutoff
	}

	if hidesClosedDetails(ctx) {
		q.DetailsSince = cutoff
	}

	missions, total, err := s.repo.Search(ctx, q)
	if err != nil {
		return domain.MissionSearchPage{}, fmt.Errorf("searching missions: %w", err)
	}

	missions = slicesx.NonNil(missions)
	hideClosedDetails(ctx, missions, cutoff)

	return domain.MissionSearchPage{Missions: missions, Total: total, Page: q.Page, PageSize: q.PageSize}, nil
}

// normalizeSearch fills in the defaults of q and rejects invalid values.
func normalizeSearch(q *domain.MissionSearch) error {
	if err := normalizePaging(q); err != nil {
		return err
	}

	if err := normalizeSort(q); err != nil {
		return err
	}

	return validateSearchFilters(*q)
}

func normalizePaging(q *domain.MissionSearch) error {
	switch {
	case q.Page < 0:
		return fmt.Errorf("%w: page must be at least 1", ErrInvalidFilter)
	case q.Page == 0:
		q.Page = 1
	}

	switch {
	case q.PageSize < 0:
		return fmt.Errorf("%w: negative page_size", ErrInvalidFilter)
	case q.PageSize == 0:
		q.PageSize = DefaultPageLimit
	case q.PageSize > MaxPageLimit:
		q.PageSize = MaxPageLimit
	}

	return nil
}

// normalizeSort defaults to the newest missions first, and to ascending
// order for every other sort.
func normalizeSort(q *domain.MissionSearch) error {
	if q.Sort == "" {
		q.Sort = domain.MissionSortCreated
	}

	if !q.Sort.Valid() {
		return fmt.Errorf("%w: unknown sort %q", ErrInvalidFilter, q.Sort)
	}

	switch q.Order {
	case "":
		q.Order = domain.SortAscending
		if q.Sort == domain.MissionSortCreated {
			q.Order = domain.SortDescending
		}
	case domain.SortAscending, domain.SortDescending:
	default:
		return fmt.Errorf("%w: order must be asc or desc", ErrInvalidFilter)
	}

	return nil
}

func validateSearchFilters(q domain.MissionSearch) error {
	switch {
	case q.Status != "" && !q.Status.Valid():
		return fmt.Errorf("%w: unknown status %q", ErrInvalidFilter, q.Status)
	case q.TypeGroupID != "" && !validID(q.TypeGroupID):
		return fmt.Errorf("%w: type_group is not a UUID", ErrInvalidFilter)
	case q.TypeID != "" && !validID(q.TypeID):
		return fmt.Errorf("%w: type is not a UUID", ErrInvalidFilter)
	case q.Scope != "" && q.Scope != domain.MissionScopeGlobal && !validID(q.Scope):
		return fmt.Errorf("%w: scope is neither a UUID nor %q", ErrInvalidFilter, domain.MissionScopeGlobal)
	case !q.CreatedFrom.IsZero() && !q.CreatedTo.IsZero() && !q.CreatedFrom.Before(q.CreatedTo):
		return fmt.Errorf("%w: created_from must be before created_to", ErrInvalidFilter)
	}

	return nil
}

// Get returns the mission with the UUID id.
func (s *MissionService) Get(ctx context.Context, id string) (domain.Mission, error) {
	if err := requireID(id); err != nil {
		return domain.Mission{}, err
	}

	m, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.Mission{}, fmt.Errorf("loading mission %q: %w", id, err)
	}

	if err := requireMissionAccess(ctx, m); err != nil {
		return domain.Mission{}, err
	}

	return m, nil
}

// Create adds a mission. It always starts as draft, in the session's scope
// or one of its sub scopes, and must fill in the fields the admins require
// (domain.MissionSettings).
func (s *MissionService) Create(ctx context.Context, m domain.Mission) (domain.Mission, error) {
	if err := requirePermission(ctx, domain.PermissionMissionsEdit); err != nil {
		return domain.Mission{}, err
	}

	if scope, restricted := domain.ScopeFrom(ctx); restricted {
		m.ScopeID = strings.ToLower(m.ScopeID)
		if m.ScopeID == "" {
			m.ScopeID = scope
		} else if !domain.InScope(ctx, m.ScopeID) {
			return domain.Mission{}, fmt.Errorf("%w: missions are created in your session's scope or its sub scopes", domain.ErrInvalidReference)
		}
	}

	m.ID, m.TypeGroupID, m.Meta = "", "", domain.Meta{}
	m.Status = domain.MissionDraft

	m.Tags = domain.NormalizeTags(m.Tags)
	if err := validateMission(m); err != nil {
		return domain.Mission{}, err
	}

	if err := s.checkRequiredFields(ctx, m); err != nil {
		return domain.Mission{}, err
	}

	m, err := s.repo.Create(ctx, m)
	if err != nil {
		return domain.Mission{}, fmt.Errorf("creating mission: %w", err)
	}

	return m, nil
}

// checkRequiredFields fails naming every required field m leaves empty.
func (s *MissionService) checkRequiredFields(ctx context.Context, m domain.Mission) error {
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return fmt.Errorf("loading mission settings: %w", err)
	}

	missing := m.MissingFields(settings.RequiredFields)
	if len(missing) == 0 {
		return nil
	}

	names := make([]string, len(missing))
	for i, f := range missing {
		names[i] = string(f)
	}

	return fmt.Errorf("%w: a new mission needs %s", domain.ErrInvalid, strings.Join(names, ", "))
}

// Update changes the mission with the UUID id. A closed mission cannot be
// changed, and a mission that left draft cannot return to it.
func (s *MissionService) Update(ctx context.Context, id string, p MissionPatch) (domain.Mission, error) {
	if err := requireID(id); err != nil {
		return domain.Mission{}, err
	}

	guard := openAndAccessible(ctx)

	m, err := s.repo.Update(ctx, id, func(m *domain.Mission) error {
		if err := guard(*m); err != nil {
			return err
		}

		if err := s.checkManagedChanges(ctx, *m, p); err != nil {
			return err
		}

		if p.Status.Set {
			if err := domain.CheckStatusChange(m.Status, p.Status.Value); err != nil {
				return err
			}

			m.Status = p.Status.Value
		}

		p.OccurredEvent.apply(&m.OccurredEvent)
		p.Tags.apply(&m.Tags)
		m.Tags = domain.ApplyTagChanges(m.Tags, p.TagsAdd, p.TagsRemove)
		p.TypeID.apply(&m.TypeID)
		p.ScopeID.apply(&m.ScopeID)
		p.AddressStreet.apply(&m.Address.Street)
		p.AddressHouseNumber.apply(&m.Address.HouseNumber)
		p.AddressCity.apply(&m.Address.City)
		p.AddressDistrict.apply(&m.Address.District)
		p.AddressObjectName.apply(&m.Address.ObjectName)
		p.AddressCoordinates.apply(&m.Address.Coordinates)
		p.Destination.apply(&m.Destination)
		p.Callee.apply(&m.Callee)
		p.CalleePhone.apply(&m.CalleePhone)

		return validateMission(*m)
	})
	if err != nil {
		return domain.Mission{}, fmt.Errorf("updating mission %q: %w", id, err)
	}

	return m, nil
}

// Delete soft-deletes the mission with the UUID id. Only draft missions can
// be deleted; their log entries, files and tasks become invisible with them.
func (s *MissionService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	err := s.repo.Delete(ctx, id, func(m domain.Mission) error {
		if err := requireMissionAccess(ctx, m); err != nil {
			return err
		}

		if err := requirePermission(ctx, domain.PermissionMissionsManage); err != nil {
			return err
		}

		if m.Status != domain.MissionDraft {
			return fmt.Errorf("%w: only draft missions can be deleted", domain.ErrConflict)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("deleting mission %q: %w", id, err)
	}

	return nil
}

// checkManagedChanges checks the parts of p that go beyond editing: closing
// the mission and moving it to another scope need missions.manage, and a move
// must keep the scope's type.
func (s *MissionService) checkManagedChanges(ctx context.Context, m domain.Mission, p MissionPatch) error {
	closing := p.Status.Set && p.Status.Value == domain.MissionClosed && m.Status != domain.MissionClosed
	moving := p.ScopeID.Set && p.ScopeID.Value != m.ScopeID

	if !closing && !moving {
		return nil
	}

	if err := requirePermission(ctx, domain.PermissionMissionsManage); err != nil {
		return err
	}

	if moving {
		return s.checkScopeMove(ctx, m.ScopeID, p.ScopeID.Value)
	}

	return nil
}

// checkScopeMove allows a mission to move from the scope from to the scope to
// (either empty for Global) only when both have the same type.
func (s *MissionService) checkScopeMove(ctx context.Context, from, to string) error {
	if err := checkRef("scope", to); err != nil {
		return err
	}

	fromType, err := s.scopeType(ctx, from)
	if err != nil {
		return err
	}

	toType, err := s.scopeType(ctx, to)
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("%w: scope %q does not exist", domain.ErrInvalidReference, to)
	}

	if err != nil {
		return err
	}

	if fromType != toType {
		return fmt.Errorf("%w: a %s mission can only move to another %s scope, not to a %s one",
			domain.ErrConflict, fromType, fromType, toType)
	}

	return nil
}

// scopeType returns the type of the scope id: production for Global and for
// scopes stored without a valid type, as on create.
func (s *MissionService) scopeType(ctx context.Context, id string) (domain.ScopeType, error) {
	if id == "" {
		return domain.ScopeTypeProduction, nil
	}

	t, err := s.scopeTypes.ScopeType(ctx, id)
	if err != nil {
		return "", fmt.Errorf("loading the type of scope %q: %w", id, err)
	}

	return domain.CatalogEntry{Type: t}.ScopeType(), nil
}

func validateMission(m domain.Mission) error {
	if err := checkNotBlank("occurred_event", m.OccurredEvent); err != nil {
		return err
	}

	if !m.Status.Valid() {
		return fmt.Errorf("%w: unknown status %q", domain.ErrInvalid, m.Status)
	}

	for _, t := range m.Tags {
		if err := checkNotBlank("tag", t); err != nil {
			return err
		}
	}

	if err := checkRef("mission_type", m.TypeID); err != nil {
		return err
	}

	if err := checkRef("scope", m.ScopeID); err != nil {
		return err
	}

	for _, c := range []*domain.Coordinates{m.Address.Coordinates, m.Destination.Coordinates} {
		if err := checkCoordinates(c); err != nil {
			return err
		}
	}

	return nil
}

// checkCoordinates fails for coordinates outside WGS 84's range; nil passes.
func checkCoordinates(c *domain.Coordinates) error {
	if c != nil && !c.Valid() {
		return fmt.Errorf("%w: coordinates out of range", domain.ErrInvalid)
	}

	return nil
}
