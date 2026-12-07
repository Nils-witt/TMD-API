package usecase

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// Limits of a layout, so that one cannot grow without bound.
const (
	maxLayoutName     = 200
	maxLayoutMonitors = 32
	maxLayoutChannels = 64
	maxLayoutGroups   = 32
	maxGroupName      = 200
)

// LayoutPatch is a change of a layout. Changing the scope or the groups needs
// the admin group: a layout made global or a group layout loses its owner,
// one made a user layout becomes the caller's.
type LayoutPatch struct {
	Name     Field[string]
	Scope    Field[domain.LayoutScope]
	Groups   Field[[]string]
	Monitors Field[json.RawMessage]
	Channels Field[json.RawMessage]
}

// LayoutService manages the dashboard layouts and the per-user preferences.
// Every caller sees the global layouts, the group layouts of its groups and
// its own user layouts; other layouts do not exist for it, except for the
// admin group, which manages them all.
type LayoutService struct {
	repo LayoutRepository
}

// NewLayoutService creates a LayoutService.
func NewLayoutService(repo LayoutRepository) *LayoutService {
	return &LayoutService{repo: repo}
}

// viewer returns the caller as a domain.Viewer: the acting username and the
// caller's group names, which group layouts are matched against.
func viewer(ctx context.Context) (domain.Viewer, error) {
	user, err := actorOf(ctx)
	if err != nil {
		return domain.Viewer{}, err
	}

	return domain.Viewer{Username: user, Groups: domain.CallerFrom(ctx).Groups}, nil
}

// managesLayouts reports whether the caller of ctx holds
// domain.PermissionLayoutsManage, which writes the global and group layouts
// and manages every user's layouts.
func managesLayouts(ctx context.Context) bool {
	return domain.PermissionsFrom(ctx).Has(domain.PermissionLayoutsManage)
}

// List returns a page of the layouts the caller sees, newest first, and the
// cursor of the next page (empty on the last one).
func (s *LayoutService) List(ctx context.Context, p domain.Page) ([]domain.Layout, string, error) {
	return s.list(ctx, false, p)
}

// ListAll is List of every user's layouts; it needs the admin group
// (domain.PermissionLayoutsManage).
func (s *LayoutService) ListAll(ctx context.Context, p domain.Page) ([]domain.Layout, string, error) {
	if !managesLayouts(ctx) {
		return nil, "", fmt.Errorf("%w: listing every user's layouts needs the admin group", domain.ErrForbidden)
	}

	return s.list(ctx, true, p)
}

func (s *LayoutService) list(ctx context.Context, all bool, p domain.Page) ([]domain.Layout, string, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, "", err
	}

	p, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}

	layouts, err := s.repo.List(ctx, v, all, p)
	if err != nil {
		return nil, "", fmt.Errorf("listing layouts: %w", err)
	}

	layouts, next := pageOf(layouts, want, func(l domain.Layout) string { return l.ID })

	return layouts, next, nil
}

// Get returns the layout with the UUID id if the caller sees it; admins see
// every layout.
func (s *LayoutService) Get(ctx context.Context, id string) (domain.Layout, error) {
	v, err := viewer(ctx)
	if err != nil {
		return domain.Layout{}, err
	}

	if err := requireID(id); err != nil {
		return domain.Layout{}, err
	}

	l, err := s.repo.Get(ctx, id)
	if err == nil && !sees(ctx, v, l) {
		err = fmt.Errorf("%w: layout %q", domain.ErrNotFound, id)
	}

	if err != nil {
		return domain.Layout{}, fmt.Errorf("loading layout %q: %w", id, err)
	}

	return l, nil
}

// Create adds a layout; a user layout is owned by the caller. Global and group
// layouts need the admin group. Channels default to none.
func (s *LayoutService) Create(ctx context.Context, l domain.Layout) (domain.Layout, error) {
	user, err := actorOf(ctx)
	if err != nil {
		return domain.Layout{}, err
	}

	if l.Scope == "" {
		l.Scope = domain.LayoutScopeUser
	}

	if !l.Scope.Valid() {
		return domain.Layout{}, errScope
	}

	if err := checkWrite(ctx, l.Scope); err != nil {
		return domain.Layout{}, err
	}

	if len(l.Channels) == 0 {
		l.Channels = json.RawMessage("[]")
	}

	l = domain.Layout{Name: l.Name, Scope: l.Scope, Groups: l.Groups, Monitors: l.Monitors, Channels: l.Channels}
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
// may write. Admins may change every user's layouts.
func (s *LayoutService) Update(ctx context.Context, id string, p LayoutPatch) (domain.Layout, error) {
	v, err := viewer(ctx)
	if err != nil {
		return domain.Layout{}, err
	}

	if err := requireID(id); err != nil {
		return domain.Layout{}, err
	}

	l, err := s.repo.Update(ctx, id, func(l *domain.Layout) error {
		if !sees(ctx, v, *l) {
			return fmt.Errorf("%w: layout %q", domain.ErrNotFound, id)
		}

		if err := checkWrite(ctx, l.Scope); err != nil {
			return err
		}

		if err := share(ctx, v.Username, l, p); err != nil {
			return err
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
func (s *LayoutService) Delete(ctx context.Context, id string) error {
	l, err := s.Get(ctx, id)
	if err != nil {
		return err
	}

	if err := checkWrite(ctx, l.Scope); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting layout %q: %w", id, err)
	}

	return nil
}

// Preferences returns the caller's preferences.
func (s *LayoutService) Preferences(ctx context.Context) (domain.Preferences, error) {
	v, err := viewer(ctx)
	if err != nil {
		return domain.Preferences{}, err
	}

	p, err := s.repo.Preferences(ctx, v)
	if err != nil {
		return domain.Preferences{}, fmt.Errorf("loading preferences: %w", err)
	}

	return p, nil
}

// SetDefaultLayout makes the layout with the UUID id, which the caller must
// see itself (being an admin does not count), its default; empty chooses the
// built-in layout.
func (s *LayoutService) SetDefaultLayout(ctx context.Context, id string) (domain.Preferences, error) {
	v, err := viewer(ctx)
	if err != nil {
		return domain.Preferences{}, err
	}

	if err := checkRef("default_layout_id", id); err != nil {
		return domain.Preferences{}, err
	}

	p, err := s.repo.SetPreferences(ctx, v.Username, domain.Preferences{DefaultLayoutID: id}, func(l domain.Layout) error {
		if !l.VisibleTo(v) {
			return fmt.Errorf("%w: default_layout_id %q does not exist", domain.ErrInvalidReference, id)
		}

		return nil
	})
	if err != nil {
		return domain.Preferences{}, fmt.Errorf("storing preferences: %w", err)
	}

	return p, nil
}

var errScope = fmt.Errorf("%w: scope must be global, group or user", domain.ErrInvalid)

// sees reports whether the caller may read l.
func sees(ctx context.Context, v domain.Viewer, l domain.Layout) bool {
	return managesLayouts(ctx) || l.VisibleTo(v)
}

// share applies a change of the scope or the groups, which needs the admin
// group. Groups alone change those of a group layout; a scope other than group
// drops them.
func share(ctx context.Context, user string, l *domain.Layout, p LayoutPatch) error {
	scopeChanged := p.Scope.Set && p.Scope.Value != l.Scope

	groupsChanged := p.Groups.Set && !slices.Equal(normalizeGroups(p.Groups.Value), l.Groups)
	if !scopeChanged && !groupsChanged {
		return nil
	}

	if p.Scope.Set && !p.Scope.Value.Valid() {
		return errScope
	}

	if !managesLayouts(ctx) {
		return fmt.Errorf("%w: sharing a layout is changed by the admin group", domain.ErrForbidden)
	}

	p.Scope.apply(&l.Scope)
	p.Groups.apply(&l.Groups)

	if scopeChanged {
		l.Owner = ""
		if l.Scope == domain.LayoutScopeUser {
			l.Owner = user
		}

		if l.Scope != domain.LayoutScopeGroup && !p.Groups.Set {
			l.Groups = nil
		}
	}

	return nil
}

func checkWrite(ctx context.Context, scope domain.LayoutScope) error {
	if scope != domain.LayoutScopeUser && !managesLayouts(ctx) {
		return fmt.Errorf("%w: global and group layouts are changed by the admin group", domain.ErrForbidden)
	}

	return nil
}

// normalizeGroups trims, sorts and deduplicates group names.
func normalizeGroups(groups []string) []string {
	out := make([]string, 0, len(groups))
	for _, g := range groups {
		out = append(out, strings.TrimSpace(g))
	}

	slices.Sort(out)

	return slices.Compact(out)
}

// validateGroups normalises the groups of l: a group layout needs at least
// one, the other scopes none.
func validateGroups(l *domain.Layout) error {
	l.Groups = normalizeGroups(l.Groups)
	switch {
	case l.Scope != domain.LayoutScopeGroup && len(l.Groups) > 0:
		return fmt.Errorf("%w: only group layouts name groups", domain.ErrInvalid)
	case l.Scope == domain.LayoutScopeGroup && len(l.Groups) == 0:
		return fmt.Errorf("%w: a group layout needs at least one group", domain.ErrInvalid)
	case len(l.Groups) > maxLayoutGroups:
		return fmt.Errorf("%w: groups has more than %d entries", domain.ErrInvalid, maxLayoutGroups)
	}

	for _, g := range l.Groups {
		if err := checkNotBlank("group name", g); err != nil {
			return err
		}

		if err := checkMaxLen("group name", g, maxGroupName); err != nil {
			return err
		}
	}

	return nil
}

// validateLayout checks l and compacts its JSON.
func validateLayout(l *domain.Layout) error {
	if err := checkNotBlank("name", l.Name); err != nil {
		return err
	}

	if err := validateGroups(l); err != nil {
		return err
	}

	if err := checkMaxLen("name", l.Name, maxLayoutName); err != nil {
		return err
	}

	ids, err := validateMonitors(l.Monitors)
	if err != nil {
		return err
	}

	if err := validateChannels(l.Channels, ids); err != nil {
		return err
	}

	if l.Monitors, err = compact(l.Monitors); err != nil {
		return err
	}

	l.Channels, err = compact(l.Channels)

	return err
}

// validateMonitors checks the monitors of a layout and returns their ids.
func validateMonitors(raw json.RawMessage) (map[string]bool, error) {
	monitors, err := objects("monitors", raw, maxLayoutMonitors)
	if err != nil {
		return nil, err
	}

	if len(monitors) == 0 {
		return nil, fmt.Errorf("%w: monitors must not be empty", domain.ErrInvalid)
	}

	ids := map[string]bool{}

	for i, m := range monitors {
		id, ok := stringMember(m, "id")
		if !ok || id == "" || ids[id] {
			return nil, fmt.Errorf("%w: monitors[%d] needs a unique, non-empty string id", domain.ErrInvalid, i)
		}

		ids[id] = true

		if w, ok := m["widgets"]; !ok || !isArray(w) {
			return nil, fmt.Errorf("%w: monitors[%d].widgets must be an array", domain.ErrInvalid, i)
		}
	}

	return ids, nil
}

// validateChannels checks that every channel names monitors among ids.
func validateChannels(raw json.RawMessage, ids map[string]bool) error {
	channels, err := objects("channels", raw, maxLayoutChannels)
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

	return nil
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
