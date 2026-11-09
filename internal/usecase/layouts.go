package usecase

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// Limits of a layout, so that one cannot grow without bound.
const (
	maxLayoutName     = 200
	maxLayoutMonitors = 32
	maxLayoutChannels = 64
)

// LayoutActor is who reads or writes dashboard layouts: the acting username
// comes from the context, IsAdmin lets it write the global layouts.
type LayoutActor struct {
	IsAdmin bool
}

// LayoutPatch is a change of a layout. Changing the scope needs the admin
// group: a layout made global loses its owner, one made a user layout becomes
// the caller's.
type LayoutPatch struct {
	Name     Field[string]
	Scope    Field[domain.LayoutScope]
	Monitors Field[json.RawMessage]
	Channels Field[json.RawMessage]
}

// LayoutService manages the dashboard layouts and the per-user preferences.
// Every caller sees the global layouts and its own user layouts; other users'
// layouts do not exist for it.
type LayoutService struct {
	repo LayoutRepository
}

// NewLayoutService creates a LayoutService.
func NewLayoutService(repo LayoutRepository) *LayoutService {
	return &LayoutService{repo: repo}
}

// List returns a page of the layouts the caller sees, newest first, and the
// cursor of the next page (empty on the last one).
func (s *LayoutService) List(ctx context.Context, p domain.Page) ([]domain.Layout, string, error) {
	user, err := actorOf(ctx)
	if err != nil {
		return nil, "", err
	}
	p, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}
	layouts, err := s.repo.List(ctx, user, p)
	if err != nil {
		return nil, "", fmt.Errorf("listing layouts: %w", err)
	}
	layouts, next := pageOf(layouts, want, func(l domain.Layout) string { return l.ID })
	return layouts, next, nil
}

// Get returns the layout with the UUID id if the caller sees it.
func (s *LayoutService) Get(ctx context.Context, id string) (domain.Layout, error) {
	user, err := actorOf(ctx)
	if err != nil {
		return domain.Layout{}, err
	}
	if err := requireID(id); err != nil {
		return domain.Layout{}, err
	}
	l, err := s.repo.Get(ctx, id)
	if err == nil && !l.VisibleTo(user) {
		err = fmt.Errorf("%w: layout %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return domain.Layout{}, fmt.Errorf("loading layout %q: %w", id, err)
	}
	return l, nil
}

// Create adds a layout; a user layout is owned by the caller. Global layouts
// need the admin group. Channels default to none.
func (s *LayoutService) Create(ctx context.Context, a LayoutActor, l domain.Layout) (domain.Layout, error) {
	user, err := actorOf(ctx)
	if err != nil {
		return domain.Layout{}, err
	}
	if l.Scope == "" {
		l.Scope = domain.LayoutScopeUser
	}
	if !l.Scope.Valid() {
		return domain.Layout{}, fmt.Errorf("%w: scope must be global or user", domain.ErrInvalid)
	}
	if err := checkWrite(a, l.Scope); err != nil {
		return domain.Layout{}, err
	}
	if len(l.Channels) == 0 {
		l.Channels = json.RawMessage("[]")
	}
	l = domain.Layout{Name: l.Name, Scope: l.Scope, Monitors: l.Monitors, Channels: l.Channels}
	if l.Scope == domain.LayoutScopeUser {
		l.Owner = user
	}
	if err := validateLayout(&l); err != nil {
		return domain.Layout{}, err
	}
	l, err = s.repo.Create(ctx, l)
	if err != nil {
		return domain.Layout{}, fmt.Errorf("creating layout: %w", err)
	}
	return l, nil
}

// Update changes the layout with the UUID id, which the caller must see and
// may write.
func (s *LayoutService) Update(ctx context.Context, a LayoutActor, id string, p LayoutPatch) (domain.Layout, error) {
	user, err := actorOf(ctx)
	if err != nil {
		return domain.Layout{}, err
	}
	if err := requireID(id); err != nil {
		return domain.Layout{}, err
	}
	l, err := s.repo.Update(ctx, id, func(l *domain.Layout) error {
		if !l.VisibleTo(user) {
			return fmt.Errorf("%w: layout %q", domain.ErrNotFound, id)
		}
		if err := checkWrite(a, l.Scope); err != nil {
			return err
		}
		if p.Scope.Set && p.Scope.Value != l.Scope {
			if err := changeScope(a, user, l, p.Scope.Value); err != nil {
				return err
			}
		}
		p.Name.apply(&l.Name)
		p.Monitors.apply(&l.Monitors)
		p.Channels.apply(&l.Channels)
		return validateLayout(l)
	})
	if err != nil {
		return domain.Layout{}, fmt.Errorf("updating layout %q: %w", id, err)
	}
	return l, nil
}

// Delete soft-deletes the layout with the UUID id, which the caller must see
// and may write. Preferences naming it fall back to the built-in layout.
func (s *LayoutService) Delete(ctx context.Context, a LayoutActor, id string) error {
	l, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if err := checkWrite(a, l.Scope); err != nil {
		return err
	}
	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting layout %q: %w", id, err)
	}
	return nil
}

// Preferences returns the caller's preferences.
func (s *LayoutService) Preferences(ctx context.Context) (domain.Preferences, error) {
	user, err := actorOf(ctx)
	if err != nil {
		return domain.Preferences{}, err
	}
	p, err := s.repo.Preferences(ctx, user)
	if err != nil {
		return domain.Preferences{}, fmt.Errorf("loading preferences: %w", err)
	}
	return p, nil
}

// SetDefaultLayout makes the layout with the UUID id, which the caller must
// see, its default; empty chooses the built-in layout.
func (s *LayoutService) SetDefaultLayout(ctx context.Context, id string) (domain.Preferences, error) {
	user, err := actorOf(ctx)
	if err != nil {
		return domain.Preferences{}, err
	}
	if err := checkRef("default_layout_id", id); err != nil {
		return domain.Preferences{}, err
	}
	p, err := s.repo.SetPreferences(ctx, user, domain.Preferences{DefaultLayoutID: id}, func(l domain.Layout) error {
		if !l.VisibleTo(user) {
			return fmt.Errorf("%w: default_layout_id %q does not exist", domain.ErrInvalidReference, id)
		}
		return nil
	})
	if err != nil {
		return domain.Preferences{}, fmt.Errorf("storing preferences: %w", err)
	}
	return p, nil
}

// changeScope moves l to scope.
func changeScope(a LayoutActor, user string, l *domain.Layout, scope domain.LayoutScope) error {
	if !scope.Valid() {
		return fmt.Errorf("%w: scope must be global or user", domain.ErrInvalid)
	}
	if !a.IsAdmin {
		return fmt.Errorf("%w: the scope of a layout is changed by the admin group", domain.ErrForbidden)
	}
	l.Scope, l.Owner = scope, ""
	if scope == domain.LayoutScopeUser {
		l.Owner = user
	}
	return nil
}

func checkWrite(a LayoutActor, scope domain.LayoutScope) error {
	if scope == domain.LayoutScopeGlobal && !a.IsAdmin {
		return fmt.Errorf("%w: global layouts are changed by the admin group", domain.ErrForbidden)
	}
	return nil
}

// validateLayout checks l and compacts its JSON.
func validateLayout(l *domain.Layout) error {
	if err := checkNotBlank("name", l.Name); err != nil {
		return err
	}
	if err := checkMaxLen("name", l.Name, maxLayoutName); err != nil {
		return err
	}
	monitors, err := objects("monitors", l.Monitors, maxLayoutMonitors)
	if err != nil {
		return err
	}
	if len(monitors) == 0 {
		return fmt.Errorf("%w: monitors must not be empty", domain.ErrInvalid)
	}
	ids := map[string]bool{}
	for i, m := range monitors {
		id, ok := stringMember(m, "id")
		if !ok || id == "" || ids[id] {
			return fmt.Errorf("%w: monitors[%d] needs a unique, non-empty string id", domain.ErrInvalid, i)
		}
		ids[id] = true
		if w, ok := m["widgets"]; !ok || !isArray(w) {
			return fmt.Errorf("%w: monitors[%d].widgets must be an array", domain.ErrInvalid, i)
		}
	}
	channels, err := objects("channels", l.Channels, maxLayoutChannels)
	if err != nil {
		return err
	}
	for i, c := range channels {
		var members []string
		if err := json.Unmarshal(c["monitors"], &members); err != nil {
			return fmt.Errorf("%w: channels[%d].monitors must be an array of monitor ids", domain.ErrInvalid, i)
		}
		for _, m := range members {
			if !ids[m] {
				return fmt.Errorf("%w: channels[%d] names the unknown monitor %q", domain.ErrInvalid, i, m)
			}
		}
	}
	if l.Monitors, err = compact(l.Monitors); err != nil {
		return err
	}
	l.Channels, err = compact(l.Channels)
	return err
}

// objects decodes raw as an array of at most maxLen JSON objects.
func objects(field string, raw json.RawMessage, maxLen int) ([]map[string]json.RawMessage, error) {
	var items []map[string]json.RawMessage
	if !isArray(raw) || json.Unmarshal(raw, &items) != nil {
		return nil, fmt.Errorf("%w: %s must be an array of objects", domain.ErrInvalid, field)
	}
	for _, it := range items {
		if it == nil {
			return nil, fmt.Errorf("%w: %s must be an array of objects", domain.ErrInvalid, field)
		}
	}
	if len(items) > maxLen {
		return nil, fmt.Errorf("%w: %s has more than %d entries", domain.ErrInvalid, field, maxLen)
	}
	return items, nil
}

// stringMember returns the string member key of m, ok false if it is
// missing or not a string.
func stringMember(m map[string]json.RawMessage, key string) (string, bool) {
	var s string
	return s, json.Unmarshal(m[key], &s) == nil
}

func isArray(raw json.RawMessage) bool {
	return bytes.HasPrefix(bytes.TrimSpace(raw), []byte("["))
}

func compact(raw json.RawMessage) (json.RawMessage, error) {
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return nil, fmt.Errorf("%w: malformed JSON", domain.ErrInvalid)
	}
	return b.Bytes(), nil
}
