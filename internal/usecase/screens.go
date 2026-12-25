package usecase

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"nilswitt.dev/tmd-kit/screentoken"

	"nilswitt.dev/tmd-api/internal/domain"
)

// DefaultScreenLinkMaxDuration is the longest link an operator may set.
const DefaultScreenLinkMaxDuration = 30 * 24 * time.Hour

const (
	// screenStaleAfter removes a screen that is not linked and no longer
	// asks: the browser was closed.
	screenStaleAfter = 15 * time.Minute
	// screenSweepInterval is how often expired links and stale screens are
	// removed. Neither gives access in between.
	screenSweepInterval = time.Minute
	// maxUnlinkedScreens bounds what callers without a sign-in can store.
	maxUnlinkedScreens = 200
	// screenNameTries is how many names are drawn until one is free.
	screenNameTries = 10

	maxScreenLayoutBytes  = 256 << 10
	maxScreenOverlays     = 50
	maxScreenUnitIDLength = 200
	maxScreenUserAgent    = 500
)

// screenNameLetters and screenNameDigits leave out what is easily mistaken
// for another on a screen across the room.
const (
	screenNameLetters = "ACDEFHJKLMNPRTUVWXY"
	screenNameDigits  = "2345679"
	screenNameGroup   = 3
)

// ScreenDeps are the dependencies of a ScreenService.
type ScreenDeps struct {
	Screens  ScreenRepository
	Access   ScreenAccess
	Missions ScreenMissions
	// Tokens is nil where no overlay tokens are issued.
	Tokens ScreenTokenIssuer
	// LinkMaxDuration is the longest link; zero is
	// DefaultScreenLinkMaxDuration.
	LinkMaxDuration time.Duration
	// NoPatients is set at an instance without patient data (a cache).
	NoPatients bool
	Log        *slog.Logger
}

// ScreenService registers screens and lets operators control those of their
// session's scope.
type ScreenService struct {
	d   ScreenDeps
	now func() time.Time
}

// NewScreenService creates a ScreenService.
func NewScreenService(d ScreenDeps) *ScreenService {
	if d.LinkMaxDuration <= 0 {
		d.LinkMaxDuration = DefaultScreenLinkMaxDuration
	}

	return &ScreenService{d: d, now: time.Now}
}

// LinkMaxDuration is the longest link an operator may set.
func (s *ScreenService) LinkMaxDuration() time.Duration { return s.d.LinkMaxDuration }

// Register adds a screen and returns it with its credential, which cannot be
// read again.
func (s *ScreenService) Register(ctx context.Context, userAgent string) (domain.Screen, string, error) {
	secret := make([]byte, sha256.Size)
	_, _ = rand.Read(secret) // never fails (crypto/rand)

	credential := domain.ScreenCredentialPrefix + base64.RawURLEncoding.EncodeToString(secret)
	r := ScreenRegistration{CredentialHash: sha256.Sum256([]byte(credential)), UserAgent: truncate(userAgent, maxScreenUserAgent)}

	for range screenNameTries {
		r.Name = newScreenName()

		sc, err := s.d.Screens.Register(ctx, r, maxUnlinkedScreens)
		if errors.Is(err, domain.ErrDuplicate) {
			continue
		}

		if err != nil {
			return domain.Screen{}, "", fmt.Errorf("registering screen: %w", err)
		}

		return sc, credential, nil
	}

	return domain.Screen{}, "", errors.New("registering screen: found no free name")
}

// newScreenName returns a random name such as "KXR-472".
func newScreenName() string {
	return randomText(screenNameLetters, screenNameGroup) + "-" + randomText(screenNameDigits, screenNameGroup)
}

func randomText(alphabet string, n int) string {
	out := make([]byte, 0, n)

	// Bytes above the last multiple of the alphabet's length are drawn again,
	// as they would favour its first characters.
	limit := byte(256 / len(alphabet) * len(alphabet)) //nolint:gosec // G115: at most 252 for these alphabets

	for b := make([]byte, 1); len(out) < n; {
		_, _ = rand.Read(b) // never fails (crypto/rand)

		if b[0] < limit {
			out = append(out, alphabet[int(b[0])%len(alphabet)])
		}
	}

	return string(out)
}

func truncate(s string, maxLen int) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")
	if utf8.RuneCountInString(s) <= maxLen {
		return s
	}

	return string([]rune(s)[:maxLen])
}

// Authenticate returns the principal of the screen with the credential raw,
// with its link as it is now, and records that the screen was seen. An
// unknown credential yields an error wrapping domain.ErrUnauthenticated.
func (s *ScreenService) Authenticate(ctx context.Context, raw string) (domain.Principal, error) {
	if !domain.IsScreenCredential(raw) {
		return domain.Principal{}, fmt.Errorf("%w: not a screen credential", domain.ErrUnauthenticated)
	}

	sc, err := s.d.Screens.ByCredential(ctx, sha256.Sum256([]byte(raw)))
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Principal{}, fmt.Errorf("%w: unknown screen", domain.ErrUnauthenticated)
	}

	if err != nil {
		return domain.Principal{}, fmt.Errorf("loading screen: %w", err)
	}

	now := s.now()
	if err := s.d.Screens.Touch(ctx, sc.ID, now, sessionTouchInterval); err != nil {
		return domain.Principal{}, fmt.Errorf("recording screen use: %w", err)
	}

	sc = sc.Current(now)
	p := domain.Principal{Subject: "screen:" + sc.ID, Name: sc.Name, ReadOnly: true, Screen: &sc}

	if sc.Link != nil {
		p.ExpiresAt = sc.Link.ExpiresAt
	}

	return p, nil
}

// OverlayToken returns a token for the tile server that loads the overlays of
// the map view last sent to sc, as far as who sent it may see them. raw is
// empty while there is nothing to load. The IDs of WMTS layers among the
// overlays name no map of the tile server, which grants nothing for them.
func (s *ScreenService) OverlayToken(_ context.Context, sc domain.Screen) (raw string, expires time.Time, err error) {
	if s.d.Tokens == nil || sc.Link == nil || sc.Link.MapSenderSubject == "" {
		return "", time.Time{}, nil
	}

	maps := sc.Link.State.Map.OverlayIDs()
	if len(maps) == 0 {
		return "", time.Time{}, nil
	}

	raw, expires, err = s.d.Tokens.Issue(screentoken.Grant{Screen: sc.ID, User: sc.Link.MapSenderSubject, Maps: maps})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("issuing overlay token: %w", err)
	}

	return raw, expires, nil
}

// List returns the screens waiting to be linked and those linked to the scope
// of the caller's session.
func (s *ScreenService) List(ctx context.Context) ([]domain.Screen, error) {
	sess, err := s.operator(ctx)
	if err != nil {
		return nil, err
	}

	now := s.now()

	list, err := s.d.Screens.List(ctx, sess.ScopeID, now)
	if err != nil {
		return nil, fmt.Errorf("listing screens: %w", err)
	}

	for i := range list {
		list[i] = list[i].Current(now)
	}

	return list, nil
}

// operator returns the session of a caller that may control screens.
func (s *ScreenService) operator(ctx context.Context) (domain.Session, error) {
	if err := requirePermission(ctx, domain.PermissionScreensControl); err != nil {
		return domain.Session{}, err
	}

	sess, ok := domain.SessionFrom(ctx)
	if !ok {
		return domain.Session{}, fmt.Errorf("%w: %w", domain.ErrForbidden, domain.ErrSessionRequired)
	}

	return sess, nil
}

// ScreenLinkRequest is a new link.
type ScreenLinkRequest struct {
	ExpiresAt time.Time
	Patients  bool
	Messages  bool
}

// Link links the screen id, which must not be linked, to the scope of the
// caller's session.
func (s *ScreenService) Link(ctx context.Context, id string, r ScreenLinkRequest) (domain.Screen, error) {
	return s.change(ctx, "linked", id, func(sess domain.Session, l *domain.ScreenLink) (*domain.ScreenLink, error) {
		if l != nil {
			return nil, fmt.Errorf("%w: the screen is linked already", domain.ErrConflict)
		}

		actor, _ := domain.ActorFrom(ctx)
		l = &domain.ScreenLink{LinkedAt: s.now(), LinkedBy: actor, ScopeID: sess.ScopeID, ScopeName: sess.ScopeName}

		return l, s.applyLink(ctx, sess, l, ScreenLinkPatch{
			ExpiresAt: Set(r.ExpiresAt), Patients: Set(r.Patients), Messages: Set(r.Messages),
		})
	})
}

// ScreenLinkPatch are the changes of a link.
type ScreenLinkPatch struct {
	ExpiresAt Field[time.Time]
	Patients  Field[bool]
	Messages  Field[bool]
}

// UpdateLink renews the link of the screen id or switches what it shows.
func (s *ScreenService) UpdateLink(ctx context.Context, id string, p ScreenLinkPatch) (domain.Screen, error) {
	return s.change(ctx, "link changed", id, func(sess domain.Session, l *domain.ScreenLink) (*domain.ScreenLink, error) {
		if l == nil {
			return nil, errScreenNotLinked()
		}

		return l, s.applyLink(ctx, sess, l, p)
	})
}

func (s *ScreenService) applyLink(ctx context.Context, sess domain.Session, l *domain.ScreenLink, p ScreenLinkPatch) error {
	if p.ExpiresAt.Set {
		if err := s.checkLinkEnd(p.ExpiresAt.Value); err != nil {
			return err
		}

		l.ExpiresAt = p.ExpiresAt.Value
	}

	// Only switching on needs the permission: whoever renews a link need not
	// be allowed to see what another operator let it show.
	if p.Patients.Set && p.Patients.Value && !l.Patients {
		if s.d.NoPatients {
			return fmt.Errorf("%w: this instance has no patients to show", domain.ErrInvalid)
		}

		if err := requirePermission(ctx, domain.PermissionPatientsView); err != nil {
			return err
		}

		l.UHSID = sess.UHSID
	}

	if p.Messages.Set && p.Messages.Value && !l.Messages {
		if err := requirePermission(ctx, domain.PermissionMessagesViewAll); err != nil {
			return err
		}
	}

	p.Patients.apply(&l.Patients)
	p.Messages.apply(&l.Messages)

	if !l.Patients {
		l.UHSID = ""
	}

	return nil
}

func (s *ScreenService) checkLinkEnd(end time.Time) error {
	now := s.now()
	if !end.After(now) {
		return fmt.Errorf("%w: expires_at must be in the future", domain.ErrInvalid)
	}

	if end.After(now.Add(s.d.LinkMaxDuration)) {
		return fmt.Errorf("%w: expires_at may be at most %s ahead", domain.ErrInvalid, s.d.LinkMaxDuration)
	}

	return nil
}

// Unlink ends the link of the screen id. What it showed is forgotten.
func (s *ScreenService) Unlink(ctx context.Context, id string) error {
	_, err := s.change(ctx, "unlinked", id, func(_ domain.Session, l *domain.ScreenLink) (*domain.ScreenLink, error) {
		if l == nil {
			return nil, errScreenNotLinked()
		}

		return nil, nil
	})

	return err
}

// ScreenStatePatch is what an operator sends. A field that is not set stays
// as it is; an empty one is cleared.
type ScreenStatePatch struct {
	Layout    Field[json.RawMessage]
	Selection Field[*domain.ScreenSelection]
	Map       Field[*domain.ScreenMap]
}

// stamp sets when the parts were sent, whatever the operator claims.
func (p *ScreenStatePatch) stamp(now time.Time) {
	now = now.UTC().Truncate(time.Millisecond)

	if p.Selection.Value != nil {
		p.Selection.Value.SentAt = now
	}

	if p.Map.Value != nil {
		p.Map.Value.SentAt = now
	}
}

// Send changes what the screen id shows.
func (s *ScreenService) Send(ctx context.Context, id string, p ScreenStatePatch) (domain.Screen, error) {
	if err := validateScreenState(&p); err != nil {
		return domain.Screen{}, err
	}

	p.stamp(s.now())

	return s.change(ctx, "sent to", id, func(_ domain.Session, l *domain.ScreenLink) (*domain.ScreenLink, error) {
		if l == nil {
			return nil, errScreenNotLinked()
		}

		if err := s.checkSelection(ctx, *l, p.Selection.Value); err != nil {
			return nil, err
		}

		p.Layout.apply(&l.State.Layout)
		p.Selection.apply(&l.State.Selection)
		p.Map.apply(&l.State.Map)

		if p.Map.Set {
			l.MapSender = ""
			if p.Map.Value != nil {
				l.MapSender, _ = domain.ActorFrom(ctx)
			}
		}

		return l, nil
	})
}

// checkSelection requires the mission to be one the screen can load itself:
// the operator may see more, e.g. missions closed long ago.
func (s *ScreenService) checkSelection(ctx context.Context, l domain.ScreenLink, sel *domain.ScreenSelection) error {
	if sel == nil {
		return nil
	}

	perms, sess, err := s.d.Access.Resolve(ctx, domain.Principal{ReadOnly: true, Screen: &domain.Screen{Link: &l}}, "")
	if err != nil {
		return fmt.Errorf("resolving the access of the screen: %w", err)
	}

	ctx = domain.WithPermissions(ctx, perms)
	if sess != nil {
		ctx = domain.WithSession(ctx, *sess)
	}

	_, err = s.d.Missions.Get(ctx, sel.MissionID)
	if errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrForbidden) {
		return fmt.Errorf("%w: mission_id %q is no mission the screen can show", domain.ErrInvalidReference, sel.MissionID)
	}

	if err != nil {
		return fmt.Errorf("checking the mission: %w", err)
	}

	return nil
}

func errScreenNotLinked() error {
	return fmt.Errorf("%w: the screen is not linked", domain.ErrConflict)
}

// change applies fn to the link of the screen id. A screen linked to another
// scope does not exist for the caller. The log names what was done, as a
// cache cannot write the audit log.
func (s *ScreenService) change(
	ctx context.Context,
	what, id string,
	fn func(domain.Session, *domain.ScreenLink) (*domain.ScreenLink, error),
) (domain.Screen, error) {
	sess, err := s.operator(ctx)
	if err != nil {
		return domain.Screen{}, err
	}

	if err := requireID(id); err != nil {
		return domain.Screen{}, err
	}

	sc, err := s.d.Screens.Update(ctx, id, s.now(), func(l *domain.ScreenLink) (*domain.ScreenLink, error) {
		if l != nil && l.ScopeID != sess.ScopeID {
			return nil, fmt.Errorf("%w: screen %q", domain.ErrNotFound, id)
		}

		return fn(sess, l)
	})
	if err != nil {
		return domain.Screen{}, fmt.Errorf("screen %q: %w", id, err)
	}

	s.log(ctx, sess, what, sc)

	return sc, nil
}

func (s *ScreenService) log(ctx context.Context, sess domain.Session, what string, sc domain.Screen) {
	actor, _ := domain.ActorFrom(ctx)
	attrs := []any{
		"action", what, "screen_id", sc.ID, "screen", sc.Name, "username", actor,
		"function", sess.FunctionName, "scope_id", sess.ScopeID, "scope", sess.ScopeName,
	}

	if l := sc.Link; l != nil {
		attrs = append(attrs, "expires_at", l.ExpiresAt, "patients", l.Patients, "messages", l.Messages,
			"layout_bytes", len(l.State.Layout), "overlays", l.State.Map.OverlayIDs())
		if sel := l.State.Selection; sel != nil {
			attrs = append(attrs, "mission_id", sel.MissionID, "unit_id", sel.UnitID)
		}
	}

	s.d.Log.InfoContext(ctx, "screen control", attrs...)
}

func validateScreenState(p *ScreenStatePatch) error {
	if len(p.Layout.Value) > 0 {
		layout, err := validateScreenLayout(p.Layout.Value)
		if err != nil {
			return err
		}

		p.Layout.Value = layout
	}

	if sel := p.Selection.Value; sel != nil {
		if err := checkRequiredRef("selection.mission_id", sel.MissionID); err != nil {
			return err
		}

		if err := checkMaxLen("selection.unit_id", sel.UnitID, maxScreenUnitIDLength); err != nil {
			return err
		}
	}

	if p.Map.Value != nil {
		return validateScreenMap(p.Map.Value)
	}

	return nil
}

func validateScreenLayout(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) > maxScreenLayoutBytes {
		return nil, fmt.Errorf("%w: layout is larger than %d bytes", domain.ErrInvalid, maxScreenLayoutBytes)
	}

	var monitor map[string]json.RawMessage
	if err := json.Unmarshal(raw, &monitor); err != nil || !isArray(monitor["widgets"]) {
		return nil, fmt.Errorf("%w: layout must be a monitor with a widgets array", domain.ErrInvalid)
	}

	return compact(raw)
}

func validateScreenMap(m *domain.ScreenMap) error {
	if err := validateMapView("map", domain.MapView{Latitude: m.Latitude, Longitude: m.Longitude, Zoom: m.Zoom}); err != nil {
		return err
	}

	if len(m.Overlays) > maxScreenOverlays {
		return fmt.Errorf("%w: map.overlays has more than %d entries", domain.ErrInvalid, maxScreenOverlays)
	}

	seen := map[string]bool{}

	for i := range m.Overlays {
		o := &m.Overlays[i]
		o.ID = strings.ToLower(o.ID)

		if !validID(o.ID) || seen[o.ID] {
			return fmt.Errorf("%w: map.overlays[%d].id must be a UUID named once", domain.ErrInvalid, i)
		}

		if o.Opacity < 0 || o.Opacity > 1 {
			return fmt.Errorf("%w: map.overlays[%d].opacity must be between 0 and 1", domain.ErrInvalid, i)
		}

		seen[o.ID] = true
	}

	return nil
}

// Run removes expired links and stale screens until ctx is done. Every
// instance may run it.
func (s *ScreenService) Run(ctx context.Context) {
	tick := time.NewTicker(screenSweepInterval)
	defer tick.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
				s.d.Log.WarnContext(ctx, "removing expired screen links failed", "error", err)
			}
		}
	}
}

// Sweep removes expired links and stale screens once.
func (s *ScreenService) Sweep(ctx context.Context) error {
	now := s.now()
	if err := s.d.Screens.Sweep(ctx, now, now.Add(-screenStaleAfter)); err != nil {
		return fmt.Errorf("sweeping screens: %w", err)
	}

	return nil
}
