package main

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"nilswitt.dev/tmd-kit/logout"
	"nilswitt.dev/tmd-kit/offlinepass"
	"nilswitt.dev/tmd-kit/oidcauth"
	"nilswitt.dev/tmd-kit/proxyauth"
	"nilswitt.dev/tmd-kit/replica"

	"nilswitt.dev/tmd-api/internal/config"
	httpdelivery "nilswitt.dev/tmd-api/internal/delivery/http"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/oidc"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// logoutReloadInterval is how often a cache reads the provider logouts it
// got from the cloud.
const logoutReloadInterval = 5 * time.Second

// buildCache wires a read-only cache. It runs alone and changes nothing but
// its sessions and screens, so it has no cluster, user directory, worker inbox, static
// tokens or logouts of its own.
func buildCache(in infra) (app, error) {
	w := &wiring{infra: in, repos: newRepositories(in.pool), changes: usecase.NewChangeFeed()}
	w.listener = postgres.NewChangeListener(in.pool, w.changes, in.log)
	in.start(w.listener.Run)
	logStartupNotes(in.cfg, in.log)

	cloudKey, err := os.ReadFile(in.cfg.Instance.Cloud.PublicKeyFile)
	if err != nil {
		return app{}, fmt.Errorf("CLOUD_PUBLIC_KEY_FILE: %w", err)
	}

	if w.integrations, err = newIntegrations(in, w.changes); err != nil {
		return app{}, err
	}

	if w.services, err = w.newServices(); err != nil {
		return app{}, err
	}

	if w.access, err = w.newCacheAccess(string(cloudKey)); err != nil {
		return app{}, err
	}

	self, err := w.loadIdentity()
	if err != nil {
		return app{}, err
	}

	if err := w.follow(self, string(cloudKey)); err != nil {
		return app{}, err
	}

	return w.newApp(self)
}

// noDirectory is the user directory of a cache: it knows the users the
// cloud knows, and imports none.
type noDirectory struct{}

func (noDirectory) FindByUsername(context.Context, string) (domain.User, error) {
	return domain.User{}, domain.ErrUserNotFound
}

func (noDirectory) FindByEmail(context.Context, string) (domain.User, error) {
	return domain.User{}, domain.ErrUserNotFound
}

func (noDirectory) FindByID(context.Context, string) (domain.User, error) {
	return domain.User{}, domain.ErrUserNotFound
}

// newCacheAccess accepts offline passes besides access tokens, and applies
// the provider logouts the cloud recorded.
func (w *wiring) newCacheAccess(cloudKey string) (access, error) {
	passes, err := offlinepass.NewVerifier(offlinepass.Options{PublicKeyPEM: cloudKey, Refuse: w.refuseUser})
	if err != nil {
		return access{}, fmt.Errorf("CLOUD_PUBLIC_KEY_FILE: %w", err)
	}

	logouts := logout.New(logout.Deps{
		Origin: discoveryServiceName, Verifier: w.verifier, Store: postgres.NewLogoutRepository(w.pool),
		Sessions: w.repos.sessions, Retention: w.cfg.Logout.Retention, Log: w.log,
	})

	if err := loadLogouts(logouts); err != nil {
		return access{}, err
	}

	// Not logouts.Run, which deletes the expired ones: they are the cloud's.
	w.start(func(ctx context.Context) {
		tick := time.NewTicker(logoutReloadInterval)
		defer tick.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := logouts.Load(ctx); err != nil && ctx.Err() == nil {
					w.log.WarnContext(ctx, "loading provider logouts failed", "error", err)
				}
			}
		}
	})

	auth := usecase.NewAuthService(oidc.NewCacheTokens(passes, w.verifier), w.repos.users, noDirectory{})
	revocations := usecase.NewTokenRevocations(logouts)
	auth.SetRevocations(revocations)
	auth.SetCertificateEmails(w.cfg.ProxyAuth.Match == proxyauth.MatchEmail)

	return access{auth: auth, identity: w.newIdentity(), revocations: revocations}, nil
}

// refuseUser refuses the pass of a user who is disabled or unknown.
func (w *wiring) refuseUser(ctx context.Context, p *oidcauth.Principal) (bool, error) {
	u, err := w.repos.users.GetByUsername(ctx, domain.NormalizeUsername(p.Username))
	if errors.Is(err, domain.ErrUserNotFound) {
		return true, nil
	}

	if err != nil {
		return false, fmt.Errorf("loading user %q: %w", p.Username, err)
	}

	return u.Disabled, nil
}

// follow keeps the database and the files in sync with the cloud, or with
// other caches while it cannot be reached.
func (w *wiring) follow(self identity, cloudKey string) error {
	key, err := replica.ParsePublicKey(cloudKey)
	if err != nil {
		return fmt.Errorf("CLOUD_PUBLIC_KEY_FILE: %w", err)
	}

	r := remotes{self: self, cfg: w.cfg.Instance, instances: usecase.NewInstanceService(w.repos.instances)}

	if _, err := r.client(r.cfg.Cloud.URL, r.cfg.Cloud.ServerID); err != nil {
		return fmt.Errorf("CLOUD_URL: %w", err)
	}

	follower, err := w.newFollower(r, key)
	if err != nil {
		return err
	}

	w.start(follower.Run)
	w.start(w.newBlobSync(r).Run)

	return nil
}

func (w *wiring) newFollower(r remotes, key *rsa.PublicKey) (*replica.Follower, error) {
	f, err := replica.NewFollower(w.replica, replica.FollowerOptions{
		SourceKey: key, OnApplied: postgres.NotifyChanges, Log: w.log,
		Remotes: func(ctx context.Context) (replica.Remotes, error) {
			list, err := r.list(ctx)
			if err != nil {
				return replica.Remotes{}, err
			}

			out := replica.Remotes{Source: list[0].client, Peers: map[string]replica.Remote{}}
			for _, peer := range list[1:] {
				out.Peers[peer.name] = peer.client
			}

			return out, nil
		},
	})
	if err != nil {
		return nil, fmt.Errorf("following the cloud: %w", err)
	}

	return f, nil
}

func (w *wiring) newBlobSync(r remotes) *usecase.BlobSync {
	return usecase.NewBlobSync(usecase.BlobSyncDeps{
		Index: postgres.NewBlobIndex(w.pool), Blobs: w.blobs, Changes: w.changes, Log: w.log,
		Remotes: func(ctx context.Context) ([]usecase.BlobRemote, error) {
			list, err := r.list(ctx)
			if err != nil {
				return nil, err
			}

			out := make([]usecase.BlobRemote, 0, len(list))
			for _, remote := range list {
				out = append(out, usecase.BlobRemote{Name: remote.name, Download: remote.download})
			}

			return out, nil
		},
	})
}

// remotes are the instances a cache gets data from.
type remotes struct {
	self      identity
	cfg       config.Instance
	instances *usecase.InstanceService
}

type remote struct {
	name   string
	client *replica.Client
}

func (r remote) download(ctx context.Context, digest string, dst *os.File) error {
	err := r.client.Download(ctx, digest, dst)
	if errors.Is(err, replica.ErrGone) {
		return fmt.Errorf("%w: %w", domain.ErrNotFound, err)
	}

	return err //nolint:wrapcheck // the caller names the file and instance
}

// list returns the configured cloud, then the other enabled caches of the
// replicated list.
func (r remotes) list(ctx context.Context) ([]remote, error) {
	cloud, err := r.client(r.cfg.Cloud.URL, r.cfg.Cloud.ServerID)
	if err != nil {
		return nil, err
	}

	all, err := r.instances.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing the other caches: %w", err)
	}

	out := []remote{{name: "cloud", client: cloud}}

	for _, in := range all {
		if in.Kind != domain.InstanceCache || !in.Enabled || in.ServerID == "" || in.ServerID == r.self.id {
			continue
		}

		// One that cannot be asked, e.g. at an http:// URL, must not keep
		// the cache from the others.
		if c, err := r.client(in.APIURL, in.ServerID); err == nil {
			out = append(out, remote{name: in.Name, client: c})
		}
	}

	return slices.Clip(out), nil
}

func (r remotes) client(origin, serverID string) (*replica.Client, error) {
	c, err := replica.NewClient(replica.ClientOptions{
		BaseURL: strings.TrimRight(origin, "/") + httpdelivery.ReplicaPath, RemoteID: serverID,
		ID: r.self.id, Key: r.self.key, AllowHTTP: r.cfg.AllowHTTP,
	})
	if err != nil {
		return nil, fmt.Errorf("instance %s: %w", serverID, err)
	}

	return c, nil
}
