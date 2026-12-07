package usecase

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/slicesx"
)

// UserFunctionService lets admins manage the user functions: their
// functional permissions and the groups that may choose them.
type UserFunctionService struct {
	repo     UserFunctionRepository
	groups   GroupRepository
	sessions SessionRepository
	now      func() time.Time
}

// NewUserFunctionService creates a UserFunctionService.
func NewUserFunctionService(repo UserFunctionRepository, groups GroupRepository, sessions SessionRepository) *UserFunctionService {
	return &UserFunctionService{repo: repo, groups: groups, sessions: sessions, now: time.Now}
}

// UserFunctionPatch is a change of a user function's name, description and
// message flags. Clearing CanReceiveMessages clears AlwaysCC too.
type UserFunctionPatch struct {
	Name               Field[string]
	Description        Field[string]
	CanReceiveMessages Field[bool]
	AlwaysCC           Field[bool]
}

// List returns the user functions, ordered by name.
func (s *UserFunctionService) List(ctx context.Context) ([]domain.UserFunction, error) {
	list, err := s.repo.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing user functions: %w", err)
	}

	list = slicesx.NonNil(list)

	return list, nil
}

// Get returns the user function with the UUID id.
func (s *UserFunctionService) Get(ctx context.Context, id string) (domain.UserFunction, error) {
	if !validID(id) {
		return domain.UserFunction{}, fmt.Errorf("%w: invalid id %q", domain.ErrUserFunctionNotFound, id)
	}

	f, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.UserFunction{}, fmt.Errorf("loading user function %q: %w", id, err)
	}

	return f, nil
}

// Create adds a user function without permissions or groups.
func (s *UserFunctionService) Create(ctx context.Context, f domain.UserFunction) (domain.UserFunction, error) {
	f = domain.UserFunction{
		Name: strings.TrimSpace(f.Name), Description: strings.TrimSpace(f.Description),
		CanReceiveMessages: f.CanReceiveMessages, AlwaysCC: f.AlwaysCC,
	}
	if err := validateUserFunction(f); err != nil {
		return domain.UserFunction{}, err
	}

	out, err := s.repo.Create(ctx, f)
	if err != nil {
		return domain.UserFunction{}, fmt.Errorf("creating user function: %w", err)
	}

	return out, nil
}

// Update changes the name or description of the user function id.
func (s *UserFunctionService) Update(ctx context.Context, id string, p UserFunctionPatch) (domain.UserFunction, error) {
	if !validID(id) {
		return domain.UserFunction{}, fmt.Errorf("%w: invalid id %q", domain.ErrUserFunctionNotFound, id)
	}

	out, err := s.repo.Update(ctx, id, func(f *domain.UserFunction) error {
		if f.UHSID != "" && p.Name.Set && strings.TrimSpace(p.Name.Value) != f.Name {
			return fmt.Errorf("%w: the name of an UHS function follows its UHS: rename the UHS", domain.ErrInvalid)
		}

		p.Name.apply(&f.Name)
		p.Description.apply(&f.Description)
		p.CanReceiveMessages.apply(&f.CanReceiveMessages)
		p.AlwaysCC.apply(&f.AlwaysCC)

		if p.CanReceiveMessages.Set && !f.CanReceiveMessages && !p.AlwaysCC.Set {
			f.AlwaysCC = false
		}

		f.Name, f.Description = strings.TrimSpace(f.Name), strings.TrimSpace(f.Description)

		return validateUserFunction(*f)
	})
	if err != nil {
		return domain.UserFunction{}, fmt.Errorf("updating user function %q: %w", id, err)
	}

	return out, nil
}

// Delete deletes the user function id and ends its sessions.
func (s *UserFunctionService) Delete(ctx context.Context, id string) error {
	f, err := s.Get(ctx, id)
	if err != nil {
		return err
	}

	if f.UHSID != "" {
		return fmt.Errorf("%w: an UHS function is deleted with its UHS", domain.ErrConflict)
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting user function %q: %w", id, err)
	}

	if err := s.sessions.EndForFunction(ctx, id, domain.SessionFunctionRevoked, s.now()); err != nil {
		return fmt.Errorf("ending the sessions of user function %q: %w", id, err)
	}

	return nil
}

// SetPermissions makes perms, functional permissions, those of the user
// function id and returns it.
func (s *UserFunctionService) SetPermissions(ctx context.Context, id string, perms []string) (domain.UserFunction, error) {
	perms, err := normalizePermissions(perms, domain.PermissionFunctional)
	if err != nil {
		return domain.UserFunction{}, err
	}

	f, err := s.Get(ctx, id)
	if err != nil {
		return domain.UserFunction{}, err
	}

	if f.UHSID != "" {
		for _, p := range perms {
			if !slices.Contains(uhsFunctionPermissions, p) {
				return domain.UserFunction{}, fmt.Errorf("%w: an UHS function may only hold %s",
					domain.ErrInvalid, strings.Join(uhsFunctionPermissions, ", "))
			}
		}
	}

	if err := s.repo.SetPermissions(ctx, id, perms); err != nil {
		return domain.UserFunction{}, fmt.Errorf("setting permissions of user function %q: %w", id, err)
	}

	return s.Get(ctx, id)
}

// uhsFunctionPermissions are the permissions an UHS function may hold.
var uhsFunctionPermissions = []string{
	domain.PermissionPatientsView, domain.PermissionPatientsEdit,
	domain.PermissionMessagesView, domain.PermissionMessagesSend,
}

// SetGroups makes groupIDs the groups that may choose the user function id
// and returns it.
func (s *UserFunctionService) SetGroups(ctx context.Context, id string, groupIDs []string) (domain.UserFunction, error) {
	ids := slices.Clone(groupIDs)
	slices.Sort(ids)

	ids = slices.Compact(ids)
	for _, g := range ids {
		if !validID(g) {
			return domain.UserFunction{}, fmt.Errorf("%w: group %q is not a UUID", domain.ErrInvalidReference, g)
		}

		if _, err := s.groups.Get(ctx, g); err != nil {
			return domain.UserFunction{}, fmt.Errorf("%w: unknown group %q", domain.ErrInvalidReference, g)
		}
	}

	if _, err := s.Get(ctx, id); err != nil {
		return domain.UserFunction{}, err
	}

	ids = slicesx.NonNil(ids)
	if err := s.repo.SetGroups(ctx, id, ids); err != nil {
		return domain.UserFunction{}, fmt.Errorf("setting groups of user function %q: %w", id, err)
	}

	return s.Get(ctx, id)
}

// SetViews makes views (at least one of domain.Views) and pages (of
// domain.ResponsivePages) the views and responsive pages of the user function
// id and returns it. Sessions of the function keep running; the frontend
// applies the change when it next loads whoami.
func (s *UserFunctionService) SetViews(ctx context.Context, id string, views, pages []string) (domain.UserFunction, error) {
	f, err := s.Get(ctx, id)
	if err != nil {
		return domain.UserFunction{}, err
	}

	if f.UHSID != "" {
		if slices.Equal(views, f.Views) && slices.Equal(pages, f.ResponsivePages) {
			return f, nil
		}

		return domain.UserFunction{}, fmt.Errorf("%w: the views of an UHS function are fixed", domain.ErrInvalid)
	}

	views, err = normalizeChoices("view", views, domain.Views)
	if err != nil {
		return domain.UserFunction{}, err
	}

	if len(views) == 0 {
		return domain.UserFunction{}, fmt.Errorf("%w: choose at least one view", domain.ErrInvalid)
	}

	pages, err = normalizeChoices("responsive page", pages, domain.ResponsivePages)
	if err != nil {
		return domain.UserFunction{}, err
	}

	if err := s.repo.SetViews(ctx, id, views, pages); err != nil {
		return domain.UserFunction{}, fmt.Errorf("setting views of user function %q: %w", id, err)
	}

	return s.Get(ctx, id)
}

// normalizeChoices checks that every value is one of known and returns them
// in the order of known without duplicates, never nil.
func normalizeChoices(what string, values, known []string) ([]string, error) {
	for _, v := range values {
		if !slices.Contains(known, v) {
			return nil, fmt.Errorf("%w: unknown %s %q", domain.ErrInvalid, what, v)
		}
	}

	out := []string{}

	for _, k := range known {
		if slices.Contains(values, k) {
			out = append(out, k)
		}
	}

	return out, nil
}

func validateUserFunction(f domain.UserFunction) error {
	if err := checkNotBlank("name", f.Name); err != nil {
		return err
	}

	if err := checkMaxLen("name", f.Name, domain.MaxUserFunctionNameLength); err != nil {
		return err
	}

	if f.AlwaysCC && !f.CanReceiveMessages {
		return fmt.Errorf("%w: always_cc needs can_receive_messages", domain.ErrInvalid)
	}

	if strings.EqualFold(f.Name, domain.AllPermissionsFunctionName) {
		return fmt.Errorf("%w: the name %q is reserved", domain.ErrInvalid, domain.AllPermissionsFunctionName)
	}

	return checkMaxLen("description", f.Description, domain.MaxUserFunctionDescriptionLength)
}

// normalizePermissions checks that every name is a grantable permission of
// kind and returns them sorted without duplicates, never nil.
func normalizePermissions(perms []string, kind domain.PermissionKind) ([]string, error) {
	out := slices.Clone(perms)
	slices.Sort(out)

	out = slices.Compact(out)
	for _, p := range out {
		info, ok := domain.LookupPermission(p)
		switch {
		case !ok:
			return nil, fmt.Errorf("%w: unknown permission %q", domain.ErrInvalid, p)
		case info.Kind != kind:
			return nil, fmt.Errorf("%w: %q is a %s permission, not %s", domain.ErrInvalid, p, info.Kind, kind)
		}
	}

	out = slicesx.NonNil(out)

	return out, nil
}
