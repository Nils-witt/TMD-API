package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-kit/auth"
	"nilswitt.dev/tmd-kit/proxyauth"

	"nilswitt.dev/tmd-api/internal/delivery/http/middleware"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

const (
	// eventsAuthTimeout is how long a client may take to send its token.
	eventsAuthTimeout  = 10 * time.Second
	eventsWriteTimeout = 10 * time.Second
	// eventsPingInterval keeps proxies from closing an idle connection and
	// detects clients that went away.
	eventsPingInterval = 30 * time.Second
	// eventsReadLimit fits an access token with many group claims.
	eventsReadLimit = 64 << 10
)

// Close codes in the private range (4000-4999), so the SPA tells them apart.
const (
	// statusUnauthenticated: no valid token arrived in time or the token
	// expired. The client connects again with a fresh one.
	statusUnauthenticated websocket.StatusCode = 4401
	// statusTooManyStreams: the principal has too many streams open. The
	// client should not reconnect at once. Also: its address tried too many
	// tokens.
	statusTooManyStreams websocket.StatusCode = 4429
	// statusSessionEnded: the stream's session ended (the reason says why).
	// The client lets the user choose a user function again. A screen gets it
	// with reasonScreenUnlinked and forgets what it shows.
	statusSessionEnded websocket.StatusCode = 4403
)

const reasonScreenUnlinked = "screen_unlinked"

// SessionKeeper keeps a principal's session alive while its event stream is
// open (usecase.IdentityService.KeepAlive), failing with a
// domain.SessionEndedError once it can no longer be used.
type SessionKeeper interface {
	KeepAlive(ctx context.Context, p domain.Principal, sessionID string) error
}

// event is a message the server sends.
type event struct {
	Type string `json:"type"`
	// Types are the entity types (table names) changed, for "changed".
	Types []string `json:"types,omitempty"`
}

// clientMessage is a message the client sends.
type clientMessage struct {
	Type  string `json:"type"`
	Token string `json:"token"`
	// Session is the session the stream keeps alive (also accepted as the
	// session query parameter).
	Session string `json:"session"`
}

// EventsHandler serves GET /api/v1/events.
type EventsHandler struct {
	auth     middleware.Authenticator
	proxy    proxyauth.Authenticator
	screens  middleware.ScreenAuthenticator
	sessions SessionKeeper
	feed     *usecase.ChangeFeed
	origins  []string
	failures *auth.FailureLimiter
	shutdown context.Context //nolint:containedctx // ends open streams on shutdown
	log      *slog.Logger
	streams  *streamCounter
	// revoked, if set, tells which access tokens a provider logout revoked.
	revoked TokenRevocations
}

// TokenRevocations tells which access tokens a sign-out at the provider
// revoked (usecase.NewTokenRevocations).
type TokenRevocations interface {
	Revoked(p domain.Principal) bool
}

// EventsDeps are the dependencies of an EventsHandler.
type EventsDeps struct {
	// Auth and Proxy authenticate the clients.
	Auth  middleware.Authenticator
	Proxy proxyauth.Authenticator
	// Screens authenticates screens; nil accepts none.
	Screens middleware.ScreenAuthenticator
	// Sessions keeps the sessions of the streams alive.
	Sessions SessionKeeper
	// Feed announces the changes the streams send.
	Feed *usecase.ChangeFeed
	// Origins are the browser origins allowed to connect besides the API's
	// own.
	Origins []string
	// Failures limits the tokens each client address can try; nil does not.
	Failures *auth.FailureLimiter
	Log      *slog.Logger
}

// NewEventsHandler creates an EventsHandler whose streams end when shutdown
// is done.
func NewEventsHandler(shutdown context.Context, d EventsDeps) *EventsHandler {
	return &EventsHandler{
		auth: d.Auth, proxy: d.Proxy, screens: d.Screens, sessions: d.Sessions, feed: d.Feed,
		origins: d.Origins, failures: d.Failures, shutdown: shutdown, log: d.Log,
		streams: &streamCounter{open: map[string]int{}},
	}
}

// LimitStreams caps the streams each principal may have open on this
// instance at n; a stream over the cap is closed with code 4429 once its
// principal is known. Zero or less leaves them unlimited.
func (h *EventsHandler) LimitStreams(n int) *EventsHandler {
	h.streams.max = n
	return h
}

// CloseRevoked closes a stream (4401) at its next ping once r reports its
// access token revoked.
func (h *EventsHandler) CloseRevoked(r TokenRevocations) *EventsHandler {
	h.revoked = r
	return h
}

// streamCounter counts the open streams per principal.
type streamCounter struct {
	mu   sync.Mutex
	max  int
	open map[string]int
}

// acquire counts a stream of subject, or reports false if it has the
// maximum open already.
func (c *streamCounter) acquire(subject string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.max > 0 && c.open[subject] >= c.max {
		return false
	}

	c.open[subject]++

	return true
}

func (c *streamCounter) release(subject string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.open[subject]--; c.open[subject] <= 0 {
		delete(c.open, subject)
	}
}

// Serve upgrades to a WebSocket on which the server announces the entity
// types that changed. Browsers cannot set the Authorization header on a
// WebSocket, so a bearer client sends {"type":"auth","token":"..."} first,
// and again after each token renewal; a client authenticated by the reverse
// proxy's client certificate header needs none. The server answers
// {"type":"ready"} once authenticated, then {"type":"changed","types":[...]}
// or {"type":"resync"} (changes may have been missed: reload everything).
func (h *EventsHandler) Serve(c *gin.Context) {
	principal, ok := h.proxyPrincipal(c)
	if !ok {
		return
	}

	// Before the upgrade, so nothing changed after the client connected is
	// missed.
	sub := h.feed.Subscribe()
	defer sub.Close()

	// The server's read and write timeouts would end the hijacked connection.
	rc := http.NewResponseController(c.Writer)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	conn, err := websocket.Accept(c.Writer, c.Request, &websocket.AcceptOptions{OriginPatterns: h.origins})
	if err != nil {
		return // Accept has answered the request
	}
	defer func() { _ = conn.CloseNow() }()

	conn.SetReadLimit(eventsReadLimit)

	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()

	stop := context.AfterFunc(h.shutdown, cancel)
	defer stop()

	s := &eventStream{
		h: h, conn: conn, sub: sub, principal: principal, auths: make(chan authResult),
		session: c.Query("session"), request: c.Request,
	}
	go s.read(ctx, cancel)

	err = s.run(ctx)
	if s.counted != "" {
		h.streams.release(s.counted)
	}

	h.closeStream(ctx, conn, err)
}

// proxyPrincipal returns the principal of a client authenticated by the
// reverse proxy's client certificate header, nil for any other. ok is false
// if the header names no usable principal; the error is written then.
func (h *EventsHandler) proxyPrincipal(c *gin.Context) (p *domain.Principal, ok bool) {
	// websocket.Accept checks the Origin.
	commonName, isProxied := h.proxy.CommonNameForWebSocket(c.Request)
	if !isProxied {
		return nil, true
	}

	principal, err := middleware.ProxyPrincipal(c.Request.Context(), h.auth, commonName)
	if err != nil {
		middleware.WriteProxyError(c, err)
		return nil, false
	}

	return &principal, true
}

// closeStream closes conn after its stream ended with err, telling the
// client why.
func (h *EventsHandler) closeStream(ctx context.Context, conn *websocket.Conn, err error) {
	var closeErr closeError
	switch {
	case h.shutdown.Err() != nil:
		_ = conn.Close(websocket.StatusGoingAway, "server shutting down")
	case errors.As(err, &closeErr):
		_ = conn.Close(closeErr.code, closeErr.reason)
	case ctx.Err() != nil, websocket.CloseStatus(err) != -1:
		// The client went away.
	default:
		h.log.WarnContext(ctx, "event stream", "error", err)

		_ = conn.Close(websocket.StatusInternalError, "")
	}
}

type authResult struct {
	principal domain.Principal
	session   string
	// screen is the credential of a screen, empty for a user.
	screen string
	err    error
}

// closeError ends a stream with a close frame.
type closeError struct {
	code   websocket.StatusCode
	reason string
}

func (e closeError) Error() string { return e.reason }

// eventStream writes events to one client.
type eventStream struct {
	h    *EventsHandler
	conn *websocket.Conn
	// request is the handshake.
	request *http.Request
	sub     *usecase.ChangeSubscription
	// principal is nil until the client authenticated.
	principal *domain.Principal
	// ready: the client was told it is authenticated.
	ready bool
	// counted is the subject the stream is counted for (streamCounter).
	counted string
	auths   chan authResult
	// session is the session the stream keeps alive, empty for none.
	session string
	// screen is the credential of the screen the stream is of, empty for a
	// user's.
	screen string
}

// read handles the client's messages until the connection fails, then
// cancels ctx. It must run for the pings to be answered.
func (s *eventStream) read(ctx context.Context, cancel context.CancelFunc) {
	defer cancel()

	for {
		typ, data, err := s.conn.Read(ctx)
		if err != nil {
			return
		}

		var msg clientMessage
		if typ != websocket.MessageText || json.Unmarshal(data, &msg) != nil || msg.Type != "auth" {
			continue // unknown messages are ignored, for compatibility
		}

		select {
		case s.auths <- s.authenticate(ctx, msg):
		case <-ctx.Done():
			return
		}
	}
}

func (s *eventStream) authenticate(ctx context.Context, msg clientMessage) authResult {
	if _, ok := s.h.failures.Allow(s.request, msg.Token); !ok {
		return authResult{err: closeError{code: statusTooManyStreams, reason: "too many tokens were rejected, retry later"}}
	}

	r := s.verify(ctx, msg)
	// Any other error says nothing about the token.
	if r.err == nil || errors.Is(r.err, domain.ErrUnauthenticated) {
		s.h.failures.Record(s.request, msg.Token, r.err == nil)
	}

	return r
}

// verify authenticates the token of msg.
func (s *eventStream) verify(ctx context.Context, msg clientMessage) authResult {
	if s.h.screens != nil && domain.IsScreenCredential(msg.Token) {
		p, err := s.h.screens.Authenticate(ctx, msg.Token)
		return authResult{principal: p, screen: msg.Token, err: err}
	}

	p, err := s.h.auth.AuthenticateBearer(ctx, msg.Token)

	return authResult{principal: p, session: msg.Session, err: err}
}

// run sends events until ctx is done, a write fails or the client must be
// disconnected (closeError).
func (s *eventStream) run(ctx context.Context) error {
	ping := time.NewTicker(eventsPingInterval)
	defer ping.Stop()

	// expiry fires when the client must authenticate (again): soon after
	// connecting, then when its token expires.
	expiry := time.NewTimer(eventsAuthTimeout)
	defer expiry.Stop()

	if s.principal != nil {
		if err := s.authenticated(ctx, *s.principal, expiry); err != nil {
			return err
		}
	}

	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("event stream: %w", ctx.Err())
		case <-expiry.C:
			return s.expired()
		case r := <-s.auths:
			if err := s.reauthenticated(ctx, r, expiry); err != nil {
				return err
			}
		case <-s.sub.Ready():
			if !s.ready {
				continue // pending until the client authenticated
			}

			if err := s.sendChanges(ctx, expiry); err != nil {
				return err
			}
		case <-ping.C:
			if err := s.ping(ctx, expiry); err != nil {
				return err
			}
		}
	}
}

// expired ends a stream whose sign-in, or whose screen's link, ran out.
func (s *eventStream) expired() error {
	if s.screen != "" {
		return closeError{code: statusSessionEnded, reason: reasonScreenUnlinked}
	}

	return closeError{code: statusUnauthenticated, reason: "authentication required"}
}

// reauthenticated handles the outcome r of a client's auth message.
func (s *eventStream) reauthenticated(ctx context.Context, r authResult, expiry *time.Timer) error {
	if r.err != nil {
		if closeErr, ok := errors.AsType[closeError](r.err); ok {
			return closeErr
		}

		if errors.Is(r.err, domain.ErrUnauthenticated) {
			return closeError{code: statusUnauthenticated, reason: "invalid or expired access token"}
		}

		return closeError{code: websocket.StatusTryAgainLater, reason: "identity backend unavailable"}
	}

	if r.session != "" {
		s.session = r.session
	}

	s.screen = r.screen

	return s.authenticated(ctx, r.principal, expiry)
}

// recheckScreen loads the stream's screen again, whose link operators change
// while the stream is open, and ends the stream once it is unlinked. The
// screen then connects again, to wait for its next link.
func (s *eventStream) recheckScreen(ctx context.Context, expiry *time.Timer) error {
	p, err := s.h.screens.Authenticate(ctx, s.screen)
	if errors.Is(err, domain.ErrUnauthenticated) {
		return closeError{code: statusUnauthenticated, reason: "unknown screen"}
	}

	if err != nil {
		// Fails closed: whether the link still holds is not known.
		return closeError{code: websocket.StatusTryAgainLater, reason: "identity backend unavailable"}
	}

	if was := linkOf(s.principal); was != nil {
		// Linked anew at another time, it may be another scope's.
		if now := linkOf(&p); now == nil || !now.LinkedAt.Equal(was.LinkedAt) {
			return closeError{code: statusSessionEnded, reason: reasonScreenUnlinked}
		}
	}

	s.principal = &p
	resetExpiry(expiry, p)

	return nil
}

func linkOf(p *domain.Principal) *domain.ScreenLink {
	if p == nil || p.Screen == nil {
		return nil
	}

	return p.Screen.Link
}

// resetExpiry makes expiry fire when p must authenticate again.
func resetExpiry(expiry *time.Timer, p domain.Principal) {
	if p.ExpiresAt.IsZero() {
		expiry.Stop()
		return
	}

	expiry.Reset(time.Until(p.ExpiresAt))
}

// ping ends a stream whose sign-in was revoked, keeps the session alive and
// pings the client.
func (s *eventStream) ping(ctx context.Context, expiry *time.Timer) error {
	if s.screen != "" {
		if err := s.recheckScreen(ctx, expiry); err != nil {
			return err
		}
	}

	if s.principal != nil && s.h.revoked != nil && s.h.revoked.Revoked(*s.principal) {
		return closeError{code: statusUnauthenticated, reason: "signed out"}
	}

	if err := s.keepAlive(ctx); err != nil {
		return err
	}

	pctx, cancel := context.WithTimeout(ctx, eventsWriteTimeout)
	defer cancel()

	if err := s.conn.Ping(pctx); err != nil {
		return fmt.Errorf("ping: %w", err)
	}

	return nil
}

// authenticated accepts p as the client's identity until its token expires.
// The first time it tells the client it is ready and sends what changed
// while it authenticated.
func (s *eventStream) authenticated(ctx context.Context, p domain.Principal, expiry *time.Timer) error {
	s.principal = &p
	if err := s.keepAlive(ctx); err != nil {
		return err
	}

	resetExpiry(expiry, p)

	if s.ready {
		return nil
	}

	if !s.h.streams.acquire(p.Subject) {
		return closeError{code: statusTooManyStreams, reason: "too many event streams"}
	}

	s.counted = p.Subject

	s.ready = true
	if err := s.send(ctx, event{Type: "ready"}); err != nil {
		return err
	}

	return s.sendChanges(ctx, expiry)
}

// keepAlive records that the stream's session is in use, so an open stream
// keeps it from idling, and ends the stream once the session ended.
func (s *eventStream) keepAlive(ctx context.Context) error {
	if s.session == "" || s.principal == nil || s.h.sessions == nil {
		return nil
	}

	err := s.h.sessions.KeepAlive(ctx, *s.principal, s.session)

	var ended domain.SessionEndedError
	switch {
	case errors.As(err, &ended):
		return closeError{code: statusSessionEnded, reason: string(ended.Reason)}
	case err != nil:
		s.h.log.WarnContext(ctx, "keeping a session alive failed", "error", err)
	}

	return nil
}

func (s *eventStream) sendChanges(ctx context.Context, expiry *time.Timer) error {
	types, resync := s.sub.Take()

	if s.screen != "" {
		// Also on a resync: the unlinking may be what was missed.
		if resync || slices.Contains(types, string(domain.EntityScreens)) {
			if err := s.recheckScreen(ctx, expiry); err != nil {
				return err
			}
		}

		// Anyone can register a screen, so an unlinked one learns only that
		// screens changed.
		if linkOf(s.principal) == nil {
			types = slices.DeleteFunc(types, func(t string) bool { return t != string(domain.EntityScreens) })
		}
	}

	switch {
	case resync:
		return s.send(ctx, event{Type: "resync"})
	case len(types) > 0:
		return s.send(ctx, event{Type: "changed", Types: types})
	}

	return nil
}

func (s *eventStream) send(ctx context.Context, e event) error {
	data, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("encoding %s event: %w", e.Type, err)
	}

	ctx, cancel := context.WithTimeout(ctx, eventsWriteTimeout)
	defer cancel()

	if err := s.conn.Write(ctx, websocket.MessageText, data); err != nil {
		return fmt.Errorf("sending %s event: %w", e.Type, err)
	}

	return nil
}
