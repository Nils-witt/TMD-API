package usecase_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"nilswitt.dev/tmd-api/internal/domain"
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
	// actors records the actor of every write.
	actors []string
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

func (r *fakeRepo) GetByDirectoryID(_ context.Context, id string) (domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.err != nil {
		return domain.User{}, r.err
	}

	for _, u := range r.byID {
		if u.DirectoryID == id {
			return u, nil
		}
	}

	return domain.User{}, fmt.Errorf("%w: directory id %s", domain.ErrUserNotFound, id)
}

// recordActor mimics the database: writes need an actor.
func (r *fakeRepo) recordActor(ctx context.Context) error {
	actor, ok := domain.ActorFrom(ctx)
	if !ok {
		return domain.ErrNoActor
	}

	r.actors = append(r.actors, actor)

	return nil
}

// Upsert stores u keyed by DirectoryID; new users get the ID
// "uuid-<DirectoryID>".
func (r *fakeRepo) Upsert(ctx context.Context, u domain.User) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.err != nil {
		return "", r.err
	}

	if err := r.recordActor(ctx); err != nil {
		return "", err
	}

	r.upserts++

	u.ID = "uuid-" + u.DirectoryID
	for _, k := range r.byID {
		if k.DirectoryID == u.DirectoryID {
			u.ID = k.ID
		}
	}

	u.Disabled = false
	r.byID[u.ID] = u

	return u.ID, nil
}

func (r *fakeRepo) List(context.Context) ([]domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.err != nil {
		return nil, r.err
	}

	return slices.Collect(maps.Values(r.byID)), nil
}

func (r *fakeRepo) Disable(ctx context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := r.recordActor(ctx); err != nil {
		return err
	}

	u := r.byID[id]
	u.Disabled = true
	r.byID[id] = u

	return nil
}

func (r *fakeRepo) get(id string) domain.User {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.byID[id]
}

func (r *fakeRepo) writeActors() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.actors)
}

type fakeDir struct {
	users []domain.User
	// errIDs (directory IDs) makes FindByID fail with a non-NotFound error.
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
		return domain.User{}, errors.New("ldap timeout")
	}

	for _, u := range d.users {
		if u.DirectoryID == id {
			return u, nil
		}
	}

	return domain.User{}, domain.ErrUserNotFound
}

func (d *fakeDir) FindByEmail(_ context.Context, email string) (domain.User, error) {
	if d.err != nil {
		return domain.User{}, d.err
	}

	for _, u := range d.users {
		if strings.EqualFold(u.Email, email) {
			return u, nil
		}
	}

	return domain.User{}, domain.ErrUserNotFound
}

func (r *fakeRepo) GetByEmail(_ context.Context, email string) (domain.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.err != nil {
		return domain.User{}, r.err
	}

	for _, u := range r.byID {
		if strings.EqualFold(u.Email, email) {
			return u, nil
		}
	}

	return domain.User{}, domain.ErrUserNotFound
}
