package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// LogoutOrigin names this service in the logouts it announces.
const LogoutOrigin = "api"

// DefaultLogoutRetention is how long a logout is remembered: longer than any
// access token it revokes lives.
const DefaultLogoutRetention = 24 * time.Hour

// logoutSyncInterval is how often the logouts other instances stored are
// loaded, and the unannounced ones announced again.
const logoutSyncInterval = 5 * time.Second

// LogoutTokenVerifier verifies OpenID Connect back-channel logout tokens.
// Errors wrap domain.ErrInvalid for a token that is not accepted.
type LogoutTokenVerifier interface {
	VerifyLogoutToken(ctx context.Context, rawToken string) (domain.ProviderLogout, error)
}

// LogoutRepository stores the logouts, which outlive a restart and reach the
// other instances, and is the outbox of those to announce.
type LogoutRepository interface {
	// Add stores l unless its ID is known; announce marks it to be
	// announced. It reports whether l was new.
	Add(ctx context.Context, l domain.ProviderLogout, announce bool) (bool, error)
	// Since returns the logouts issued after t.
	Since(ctx context.Context, t time.Time) ([]domain.ProviderLogout, error)
	// Unannounced returns the logouts still to announce.
	Unannounced(ctx context.Context) ([]domain.ProviderLogout, error)
	// MarkAnnounced records that the logout id was announced.
	MarkAnnounced(ctx context.Context, id string) error
	// DeleteBefore forgets the logouts issued before t.
	DeleteBefore(ctx context.Context, t time.Time) error
}

// LogoutSessionEnder ends the sessions a logout revokes.
type LogoutSessionEnder interface {
	// EndForLogout ends the active sessions l revokes (see
	// domain.ProviderLogout.RevokesSession) and returns how many.
	EndForLogout(ctx context.Context, l domain.ProviderLogout, now time.Time) (int, error)
}

// LogoutBroadcaster announces logouts to the other services. Publish
// returns once the broker accepted l.
type LogoutBroadcaster interface {
	Publish(ctx context.Context, l domain.ProviderLogout) error
}

// LogoutService applies sign-outs at the OpenID provider: those announced to
// this service by back-channel logout tokens, and those other services
// received, which arrive through the LogoutBroadcaster's broker. Each
// revokes the access tokens issued before it and ends the sessions started
// before it. It is safe for concurrent use.
type LogoutService struct {
	verifier  LogoutTokenVerifier
	repo      LogoutRepository
	sessions  LogoutSessionEnder
	broadcast LogoutBroadcaster
	retention time.Duration
	log       *slog.Logger
	now       func() time.Time
	// announce wakes the announcer when a logout is to be announced.
	announce chan struct{}

	mu      sync.RWMutex
	logouts map[string]domain.ProviderLogout
}

// LogoutDeps are the dependencies of a LogoutService.
type LogoutDeps struct {
	Verifier LogoutTokenVerifier
	Repo     LogoutRepository
	Sessions LogoutSessionEnder
	// Broadcast is nil when the logouts are not shared with other services.
	Broadcast LogoutBroadcaster
	// Retention is how long logouts are kept; zero is
	// DefaultLogoutRetention.
	Retention time.Duration
	Log       *slog.Logger
}

// NewLogoutService creates a LogoutService. Call Load before serving
// requests, and Run to keep it in sync.
func NewLogoutService(d LogoutDeps) *LogoutService {
	if d.Retention <= 0 {
		d.Retention = DefaultLogoutRetention
	}

	return &LogoutService{
		verifier: d.Verifier, repo: d.Repo, sessions: d.Sessions, broadcast: d.Broadcast,
		retention: d.Retention, log: d.Log, now: time.Now,
		announce: make(chan struct{}, 1), logouts: map[string]domain.ProviderLogout{},
	}
}

// BackchannelLogout applies the logout rawToken announces and queues it for
// the other services. A token that is not accepted wraps domain.ErrInvalid.
func (s *LogoutService) BackchannelLogout(ctx context.Context, rawToken string) error {
	l, err := s.verifier.VerifyLogoutToken(ctx, rawToken)
	if err != nil {
		return err
	}

	l.Origin = LogoutOrigin
	if err := s.apply(ctx, l, s.broadcast != nil); err != nil {
		return err
	}

	if s.broadcast != nil {
		select {
		case s.announce <- struct{}{}:
		default:
		}
	}

	return nil
}

// Receive applies a logout another service (or instance) announced.
func (s *LogoutService) Receive(ctx context.Context, l domain.ProviderLogout) error {
	if l.ID == "" || (l.Subject == "" && l.SID == "") || l.IssuedAt.IsZero() {
		return fmt.Errorf("%w: logout needs an id, a subject or sid, and its time", domain.ErrInvalid)
	}

	if l.IssuedAt.Before(s.now().Add(-s.retention)) {
		return nil // anything it revokes has expired
	}

	return s.apply(ctx, l, false)
}

func (s *LogoutService) apply(ctx context.Context, l domain.ProviderLogout, announce bool) error {
	added, err := s.repo.Add(ctx, l, announce)
	if err != nil {
		return fmt.Errorf("storing logout: %w", err)
	}

	s.remember(l)

	ended, err := s.sessions.EndForLogout(ctx, l, s.now())
	if err != nil {
		return fmt.Errorf("ending sessions of logout: %w", err)
	}

	if added || ended > 0 {
		s.log.InfoContext(ctx, "provider logout applied", "logout_id", l.ID, "origin", l.Origin,
			"by_sid", l.SID != "", "sessions_ended", ended)
	}

	return nil
}

func (s *LogoutService) remember(l domain.ProviderLogout) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.logouts[l.ID] = l
}

// Revoked reports whether a logout revoked p's access token. Callers
// without a token (proxy auth, MCP tokens) are never revoked by one.
func (s *LogoutService) Revoked(p domain.Principal) bool {
	if p.Subject == "" || p.Claims == nil {
		return false
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, l := range s.logouts {
		if l.RevokesToken(p.Subject, p.ProviderSID, p.IssuedAt) {
			return true
		}
	}

	return false
}

// Load reads the logouts still in effect from the repository.
func (s *LogoutService) Load(ctx context.Context) error {
	cutoff := s.now().Add(-s.retention)

	list, err := s.repo.Since(ctx, cutoff)
	if err != nil {
		return fmt.Errorf("loading logouts: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for id, l := range s.logouts {
		if l.IssuedAt.Before(cutoff) {
			delete(s.logouts, id)
		}
	}

	for _, l := range list {
		s.logouts[l.ID] = l
	}

	return nil
}

// Run keeps the logouts in sync until ctx is done: it loads those the other
// instances stored, forgets expired ones and announces the unannounced. It
// is meant to run in its own goroutine.
func (s *LogoutService) Run(ctx context.Context) {
	tick := time.NewTicker(logoutSyncInterval)
	defer tick.Stop()

	for {
		if err := s.Load(ctx); err != nil && ctx.Err() == nil {
			s.log.WarnContext(ctx, "loading provider logouts failed", "error", err)
		}

		s.announceAll(ctx)

		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.prune(ctx)
		case <-s.announce:
		}
	}
}

func (s *LogoutService) prune(ctx context.Context) {
	if err := s.repo.DeleteBefore(ctx, s.now().Add(-s.retention)); err != nil && ctx.Err() == nil {
		s.log.WarnContext(ctx, "deleting expired provider logouts failed", "error", err)
	}
}

// announceAll publishes the unannounced logouts. One that fails stays
// unannounced, to be tried again on the next run.
func (s *LogoutService) announceAll(ctx context.Context) {
	if s.broadcast == nil {
		return
	}

	list, err := s.repo.Unannounced(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.log.WarnContext(ctx, "loading unannounced provider logouts failed", "error", err)
		}

		return
	}

	for _, l := range list {
		if err := s.broadcast.Publish(ctx, l); err != nil {
			if ctx.Err() == nil && !errors.Is(err, ErrBrokerUnavailable) {
				s.log.WarnContext(ctx, "announcing a provider logout failed", "logout_id", l.ID, "error", err)
			}

			return
		}

		if err := s.repo.MarkAnnounced(ctx, l.ID); err != nil {
			s.log.WarnContext(ctx, "recording an announced provider logout failed", "logout_id", l.ID, "error", err)
			return
		}
	}
}

// ErrBrokerUnavailable is returned by a LogoutBroadcaster that is not
// connected to its broker.
var ErrBrokerUnavailable = errors.New("message broker unavailable")
