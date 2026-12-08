package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
)

// UserSync periodically refreshes all locally known users from the directory.
// Users missing from the directory are disabled; returning users are
// re-enabled.
type UserSync struct {
	users      UserRepository
	dir        UserDirectory
	interval   time.Duration
	onDisabled func()
	log        *slog.Logger
}

// NewUserSync creates a UserSync.
func NewUserSync(users UserRepository, dir UserDirectory, interval time.Duration, log *slog.Logger) *UserSync {
	return &UserSync{users: users, dir: dir, interval: interval, log: log}
}

// OnDisabled has f called after a sync that disabled users, e.g. to deliver
// their events at once (DisabledUserRelay.Wake). It must not block.
func (s *UserSync) OnDisabled(f func()) { s.onDisabled = f }

// Run refreshes users once right away and then every interval until ctx is
// cancelled.
func (s *UserSync) Run(ctx context.Context) {
	s.syncAndLog(ctx)

	t := time.NewTicker(s.interval)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.syncAndLog(ctx)
		}
	}
}

func (s *UserSync) syncAndLog(ctx context.Context) {
	if err := s.SyncOnce(ctx); err != nil {
		s.log.ErrorContext(ctx, "user sync failed", "error", err)
	}
}

// SyncOnce performs a single refresh of all known users. Per-user directory
// errors are logged and skipped; only a failure to list users is returned.
// Changes are attributed to domain.SystemActor.
func (s *UserSync) SyncOnce(ctx context.Context) error {
	ctx = domain.WithActor(ctx, domain.SystemActor)

	known, err := s.users.List(ctx)
	if err != nil {
		return fmt.Errorf("listing users: %w", err)
	}

	var updated, disabled, failed int

	for _, k := range known {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("user sync interrupted: %w", err)
		}

		u, err := s.dir.FindByID(ctx, k.DirectoryID)
		switch {
		case err == nil:
			u.Username = domain.NormalizeUsername(u.Username)
			if _, err := s.users.Upsert(ctx, u); err != nil {
				failed++

				s.log.ErrorContext(ctx, "user sync: storing user", "id", k.ID, "error", err)

				continue
			}

			updated++
		case errors.Is(err, domain.ErrUserNotFound):
			if k.Disabled {
				continue
			}

			if err := s.users.Disable(ctx, k.ID); err != nil {
				failed++

				s.log.ErrorContext(ctx, "user sync: disabling user", "id", k.ID, "error", err)

				continue
			}

			disabled++
		default:
			failed++

			s.log.ErrorContext(ctx, "user sync: directory lookup", "id", k.ID, "error", err)
		}
	}

	s.log.InfoContext(ctx, "user sync finished", "users", len(known), "updated", updated, "disabled", disabled, "failed", failed)

	if disabled > 0 && s.onDisabled != nil {
		s.onDisabled()
	}

	return nil
}
