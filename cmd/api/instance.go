package main

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"time"

	"github.com/google/uuid"

	"nilswitt.dev/tmd-kit/offlinepass"
	"nilswitt.dev/tmd-kit/replica"
	"nilswitt.dev/tmd-kit/serverid"
	"nilswitt.dev/tmd-kit/serverkey"

	"nilswitt.dev/tmd-api/internal/config"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// identityLoadTimeout covers waiting for another instance that creates the
// identity.
const identityLoadTimeout = 30 * time.Second

// identity is how the other instances of the stack know this one.
type identity struct {
	// id is empty without a role.
	id string
	// key also signs the overlay tokens of screens.
	key *rsa.PrivateKey
}

// loadIdentity reads the identity in KEYS_DIR, creating it on the first
// start, and with a role logs what an admin registers it with.
//
// It holds a database lock: instances that share KEYS_DIR and start for the
// first time together would each go on with a key of their own.
func (w *wiring) loadIdentity() (identity, error) {
	ctx, cancel := context.WithTimeout(context.Background(), identityLoadTimeout)
	defer cancel()

	var self identity

	err := postgres.WithKeysLock(ctx, w.pool, func() error {
		var err error

		self, err = w.readIdentity()

		return err
	})

	return self, err
}

func (w *wiring) readIdentity() (identity, error) {
	dir := w.cfg.Instance.KeysDir

	key, err := serverkey.EnsureLoadPrivateKey(dir)
	if err != nil {
		return identity{}, fmt.Errorf("KEYS_DIR: %w", err)
	}

	if w.cfg.Instance.Role == config.RoleNone {
		return identity{key: key}, nil
	}

	id, replaced, err := serverid.EnsureServerUUID(dir)
	if err != nil {
		return identity{}, fmt.Errorf("KEYS_DIR: %w", err)
	}

	if replaced != uuid.Nil {
		w.log.Warn("the server id was replaced: register the new one in the list of instances", "old", replaced, "new", id)
	}

	public, err := serverkey.PublicKeyPEM(key)
	if err != nil {
		return identity{}, err
	}

	w.log.Info("instance identity", "role", w.cfg.Instance.Role, "server_id", id, "public_key", public)

	return identity{id: id.String(), key: key}, nil
}

// addInstance adds what an instance with a role serves to the others and
// the SPA, and for the cloud starts writing the change log.
func (w *wiring) addInstance(self identity, d *instanceDeps) error {
	if w.cfg.Instance.Role == config.RoleNone {
		return nil
	}

	d.status = w.instanceStatus(self)

	var err error
	if d.replica, err = w.newReplicaHandler(self); err != nil {
		return err
	}

	// A cache serves what it has to the other caches. It issues no passes and
	// signs no change log.
	if w.cfg.Instance.Role != config.RoleCloud {
		return nil
	}

	src, err := replica.NewSource(w.replica, replica.SourceOptions{Key: self.key, Log: w.log})
	if err != nil {
		return fmt.Errorf("change log: %w", err)
	}

	w.start(src.Run)

	if d.offlinePass, err = offlinepass.NewIssuer(self.key, w.cfg.Instance.OfflinePassTTL); err != nil {
		return fmt.Errorf("offline passes: %w", err)
	}

	return nil
}

// instanceDeps are the router dependencies of an instance with a role.
type instanceDeps struct {
	status      func(context.Context) (domain.InstanceStatus, error)
	replica     http.Handler
	offlinePass *offlinepass.Issuer
}

func (w *wiring) instanceStatus(self identity) func(context.Context) (domain.InstanceStatus, error) {
	return func(ctx context.Context) (domain.InstanceStatus, error) {
		st, err := w.replica.Status(ctx)
		if err != nil {
			return domain.InstanceStatus{}, fmt.Errorf("instance status: %w", err)
		}

		return domain.InstanceStatus{
			Kind: domain.InstanceKind(w.cfg.Instance.Role), ServerID: self.id,
			Epoch: st.Epoch, Position: st.Position, SyncedAt: st.SyncedAt,
		}, nil
	}
}

// newReplicaHandler serves the enabled instances of the list the change log
// and the files its rows refer to.
func (w *wiring) newReplicaHandler(self identity) (http.Handler, error) {
	instances := usecase.NewInstanceService(w.repos.instances)

	h, err := replica.NewHandler(w.replica, replica.HandlerOptions{
		ID: self.id,
		PublicKey: func(ctx context.Context, id string) (*rsa.PublicKey, error) {
			public, err := instances.PublicKey(ctx, id)
			if err != nil || public == "" {
				return nil, err
			}

			return replica.ParsePublicKey(public)
		},
		Files: func(ctx context.Context, digest string) (io.ReadSeekCloser, error) {
			f, err := w.blobs.Open(ctx, digest)
			if errors.Is(err, domain.ErrNotFound) {
				return nil, fmt.Errorf("%w: blob %s", fs.ErrNotExist, digest)
			}

			return f, err
		},
		Directory: &replica.Directory{Key: self.key, Instances: func(ctx context.Context) ([]replica.Instance, error) {
			return listCaches(ctx, instances)
		}},
		OnRequest: w.caches.Seen,
		Log:       w.log,
	})
	if err != nil {
		return nil, fmt.Errorf("change log: %w", err)
	}

	return h, nil
}

// listCaches returns the instances that may get the data, for the other
// services of this stack.
func listCaches(ctx context.Context, instances *usecase.InstanceService) ([]replica.Instance, error) {
	all, err := instances.List(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the service says what failed
	}

	out := []replica.Instance{}

	for i := range all {
		in := &all[i]
		if in.Kind != domain.InstanceCache || !in.Enabled || in.ServerID == "" {
			continue
		}

		out = append(out, replica.Instance{
			Name: in.Name, ServerID: in.ServerID, PublicKey: in.PublicKey,
			APIURL: in.APIURL, AddressURL: in.AddressURL, TilesURL: in.TilesURL, UnitsURL: in.UnitsURL,
		})
	}

	return out, nil
}
