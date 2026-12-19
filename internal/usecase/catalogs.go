package usecase

import (
	"context"
	"fmt"
	"strings"

	"nilswitt.dev/tmd-api/internal/domain"
)

// CatalogService manages one name-only catalog (mission type groups, logbook
// types or file types).
type CatalogService struct {
	repo CatalogRepository
	kind domain.CatalogKind
}

// NewCatalogService creates a CatalogService for the catalog kind.
func NewCatalogService(repo CatalogRepository, kind domain.CatalogKind) *CatalogService {
	return &CatalogService{repo: repo, kind: kind}
}

// Kind returns the catalog the service manages.
func (s *CatalogService) Kind() domain.CatalogKind { return s.kind }

// List returns a page of entries, newest first, and the cursor of the next
// page (empty on the last one).
func (s *CatalogService) List(ctx context.Context, p domain.Page) ([]domain.CatalogEntry, string, error) {
	p, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}

	entries, err := s.repo.List(ctx, s.kind, p)
	if err != nil {
		return nil, "", fmt.Errorf("listing %s: %w", s.kind, err)
	}

	entries, next := pageOf(entries, want, func(e domain.CatalogEntry) string { return e.ID })

	return entries, next, nil
}

// Get returns the entry with the UUID id.
func (s *CatalogService) Get(ctx context.Context, id string) (domain.CatalogEntry, error) {
	if err := requireID(id); err != nil {
		return domain.CatalogEntry{}, err
	}

	e, err := s.repo.Get(ctx, s.kind, id)
	if err != nil {
		return domain.CatalogEntry{}, fmt.Errorf("loading %s %q: %w", s.kind, id, err)
	}

	return e, nil
}

// CatalogPatch is a change of a catalog entry; ChatEnabled, Type and
// ParentID apply to scopes only. A scope's type is fixed on create: Type may
// only repeat it, so clients can PUT back what they read. ParentID moves a
// scope with its sub scopes; empty makes it a top-level scope.
type CatalogPatch struct {
	Name        Field[string]
	ChatEnabled Field[bool]
	Type        Field[domain.ScopeType]
	ParentID    Field[string]
}

var (
	errScopeType      = fmt.Errorf("%w: type must be testing, training or production", domain.ErrInvalid)
	errScopeTypeFixed = fmt.Errorf("%w: a scope's type is set on create and cannot change", domain.ErrInvalid)
)

// Create adds an entry with the given name.
func (s *CatalogService) Create(ctx context.Context, name string) (domain.CatalogEntry, error) {
	return s.CreateEntry(ctx, domain.CatalogEntry{Name: name})
}

// CreateEntry adds the entry e; its ChatEnabled, Type and ParentID are kept
// for scopes only. An empty Type means the parent's type, or production for
// a top-level scope; the repository checks the parent (see
// CatalogRepository).
func (s *CatalogService) CreateEntry(ctx context.Context, e domain.CatalogEntry) (domain.CatalogEntry, error) {
	if err := checkNotBlank("name", e.Name); err != nil {
		return domain.CatalogEntry{}, err
	}

	if s.kind == domain.CatalogScopes {
		e.ParentID = strings.ToLower(strings.TrimSpace(e.ParentID))
		if err := checkRef("parent_id", e.ParentID); err != nil {
			return domain.CatalogEntry{}, err
		}

		if e.Type == "" && e.ParentID == "" {
			e.Type = domain.ScopeTypeProduction
		}

		if e.Type != "" && !e.Type.Valid() {
			return domain.CatalogEntry{}, errScopeType
		}

		e = domain.CatalogEntry{Name: e.Name, ChatEnabled: e.ChatEnabled, Type: e.Type, ParentID: e.ParentID}
	} else {
		e = domain.CatalogEntry{Name: e.Name}
	}

	e, err := s.repo.Create(ctx, s.kind, e)
	if err != nil {
		return domain.CatalogEntry{}, fmt.Errorf("creating %s: %w", s.kind, err)
	}

	return e, nil
}

// Update changes the name of the entry with the UUID id.
func (s *CatalogService) Update(ctx context.Context, id string, name Field[string]) (domain.CatalogEntry, error) {
	return s.UpdateEntry(ctx, id, CatalogPatch{Name: name})
}

// UpdateEntry changes the entry with the UUID id.
func (s *CatalogService) UpdateEntry(ctx context.Context, id string, p CatalogPatch) (domain.CatalogEntry, error) {
	if err := requireID(id); err != nil {
		return domain.CatalogEntry{}, err
	}

	if err := s.checkPatch(&p); err != nil {
		return domain.CatalogEntry{}, err
	}

	e, err := s.repo.Update(ctx, s.kind, id, func(e *domain.CatalogEntry) error {
		p.Name.apply(&e.Name)
		p.ChatEnabled.apply(&e.ChatEnabled)
		p.ParentID.apply(&e.ParentID)

		if p.Type.Set && p.Type.Value != e.ScopeType() {
			return errScopeTypeFixed
		}

		return nil
	})
	if err != nil {
		return domain.CatalogEntry{}, fmt.Errorf("updating %s %q: %w", s.kind, id, err)
	}

	return e, nil
}

// checkPatch validates p, normalizing its parent ID.
func (s *CatalogService) checkPatch(p *CatalogPatch) error {
	if p.Name.Set {
		if err := checkNotBlank("name", p.Name.Value); err != nil {
			return err
		}
	}

	if s.kind != domain.CatalogScopes {
		switch {
		case p.ChatEnabled.Set:
			return fmt.Errorf("%w: only scopes have chat_enabled", domain.ErrInvalid)
		case p.Type.Set:
			return fmt.Errorf("%w: only scopes have a type", domain.ErrInvalid)
		case p.ParentID.Set:
			return fmt.Errorf("%w: only scopes have a parent", domain.ErrInvalid)
		}

		return nil
	}

	if p.Type.Set && !p.Type.Value.Valid() {
		return errScopeType
	}

	if p.ParentID.Set {
		p.ParentID.Value = strings.ToLower(strings.TrimSpace(p.ParentID.Value))
		return checkRef("parent_id", p.ParentID.Value)
	}

	return nil
}

// Delete soft-deletes the entry with the UUID id. Existing references to it
// are kept. A scope with active sub scopes is domain.ErrConflict.
func (s *CatalogService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, s.kind, id); err != nil {
		return fmt.Errorf("deleting %s %q: %w", s.kind, id, err)
	}

	return nil
}

// MissionTypeService manages mission types.
type MissionTypeService struct {
	repo MissionTypeRepository
}

// NewMissionTypeService creates a MissionTypeService.
func NewMissionTypeService(repo MissionTypeRepository) *MissionTypeService {
	return &MissionTypeService{repo: repo}
}

// MissionTypePatch is a change of a mission type.
type MissionTypePatch struct {
	Name             Field[string]
	GroupID          Field[string]
	Description      Field[string]
	TransportRequest Field[bool]
}

// List returns a page of mission types, newest first, and the cursor of the
// next page (empty on the last one).
func (s *MissionTypeService) List(ctx context.Context, p domain.Page) ([]domain.MissionType, string, error) {
	p, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}

	types, err := s.repo.List(ctx, p)
	if err != nil {
		return nil, "", fmt.Errorf("listing mission types: %w", err)
	}

	types, next := pageOf(types, want, func(t domain.MissionType) string { return t.ID })

	return types, next, nil
}

// Get returns the mission type with the UUID id.
func (s *MissionTypeService) Get(ctx context.Context, id string) (domain.MissionType, error) {
	if err := requireID(id); err != nil {
		return domain.MissionType{}, err
	}

	t, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.MissionType{}, fmt.Errorf("loading mission type %q: %w", id, err)
	}

	return t, nil
}

// Create adds a mission type to an active group.
func (s *MissionTypeService) Create(ctx context.Context, t domain.MissionType) (domain.MissionType, error) {
	if err := validateMissionType(t); err != nil {
		return domain.MissionType{}, err
	}

	t, err := s.repo.Create(ctx, domain.MissionType{
		Name: t.Name, GroupID: t.GroupID, Description: t.Description, TransportRequest: t.TransportRequest,
	})
	if err != nil {
		return domain.MissionType{}, fmt.Errorf("creating mission type: %w", err)
	}

	return t, nil
}

// Update changes the mission type with the UUID id.
//
//nolint:dupl // the same update flow as AaoSubstitutionService.Update, for another entity
func (s *MissionTypeService) Update(ctx context.Context, id string, p MissionTypePatch) (domain.MissionType, error) {
	if err := requireID(id); err != nil {
		return domain.MissionType{}, err
	}

	t, err := s.repo.Update(ctx, id, func(t *domain.MissionType) error {
		p.Name.apply(&t.Name)
		p.GroupID.apply(&t.GroupID)
		p.Description.apply(&t.Description)
		p.TransportRequest.apply(&t.TransportRequest)

		return validateMissionType(*t)
	})
	if err != nil {
		return domain.MissionType{}, fmt.Errorf("updating mission type %q: %w", id, err)
	}

	return t, nil
}

// Delete soft-deletes the mission type with the UUID id. Missions keep their
// reference to it.
func (s *MissionTypeService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting mission type %q: %w", id, err)
	}

	return nil
}

func validateMissionType(t domain.MissionType) error {
	if err := checkNotBlank("name", t.Name); err != nil {
		return err
	}

	return checkRequiredRef("group_id", t.GroupID)
}
