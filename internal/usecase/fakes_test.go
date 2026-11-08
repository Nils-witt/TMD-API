package usecase_test

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

type fakeVerifier struct {
	p   domain.Principal
	err error
}

func (f fakeVerifier) Verify(context.Context, string) (domain.Principal, error) { return f.p, f.err }

type fakeRepo struct {
	mu      sync.Mutex
	byID    map[string]domain.User
	err     error
	upserts int
}

func newFakeRepo(users ...domain.User) *fakeRepo {
	r := &fakeRepo{byID: map[string]domain.User{}}
	for _, u := range users {
		r.byID[u.ID] = u
	}
	return r
}

func (r *fakeRepo) GetByUsername(_ context.Context, username string) (domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return domain.User{}, r.err
	}
	for _, u := range r.byID {
		if u.Username == username {
			return u, nil
		}
	}
	return domain.User{}, fmt.Errorf("%w: %s", domain.ErrUserNotFound, username)
}

func (r *fakeRepo) GetByID(_ context.Context, id string) (domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return domain.User{}, r.err
	}
	u, ok := r.byID[id]
	if !ok {
		return domain.User{}, fmt.Errorf("%w: id %s", domain.ErrUserNotFound, id)
	}
	return u, nil
}

func (r *fakeRepo) Upsert(_ context.Context, u domain.User) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	r.upserts++
	u.Disabled = false
	r.byID[u.ID] = u
	return nil
}

func (r *fakeRepo) List(context.Context) ([]domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	return slices.Collect(maps.Values(r.byID)), nil
}

func (r *fakeRepo) SetDisabled(_ context.Context, id string, disabled bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	u := r.byID[id]
	u.Disabled = disabled
	r.byID[id] = u
	return nil
}

func (r *fakeRepo) get(id string) domain.User {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byID[id]
}

type fakeDir struct {
	users []domain.User
	// errIDs makes FindByID fail with a non-NotFound error.
	errIDs map[string]bool
	err    error
}

func (d *fakeDir) FindByUsername(_ context.Context, username string) (domain.User, error) {
	if d.err != nil {
		return domain.User{}, d.err
	}
	for _, u := range d.users {
		if strings.EqualFold(u.Username, username) { // LDAP cn matching is case-insensitive
			return u, nil
		}
	}
	return domain.User{}, domain.ErrUserNotFound
}

func (d *fakeDir) FindByID(_ context.Context, id string) (domain.User, error) {
	if d.errIDs[id] {
		return domain.User{}, fmt.Errorf("ldap timeout")
	}
	for _, u := range d.users {
		if u.ID == id {
			return u, nil
		}
	}
	return domain.User{}, domain.ErrUserNotFound
}
