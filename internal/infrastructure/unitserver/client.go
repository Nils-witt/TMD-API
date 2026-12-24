// Package unitserver is the outbound adapter to a go-unit-mangement server,
// whose units' FMS statuses the API follows. Every request carries the
// configured API token, so it never reaches the browser.
package unitserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/httpx"
	"nilswitt.dev/tmd-api/internal/usecase"
)

var (
	_ usecase.UnitSource      = (*Client)(nil)
	_ usecase.VersionReporter = (*Client)(nil)
)

const (
	// timeout bounds a list request and dialing the event stream.
	timeout = 15 * time.Second
	// maxJSONBytes bounds the unit list read.
	maxJSONBytes = 32 << 20
	// maxEventBytes bounds one event read; an event carries one unit.
	maxEventBytes = 1 << 20
	// maxMessageBytes bounds the error message read from a failed answer.
	maxMessageBytes = 1 << 10
)

// ErrNotConfigured is returned until a client made with NewUnconfigured
// is given its endpoint (SetEndpoint), e.g. by service discovery.
var ErrNotConfigured = usecase.ErrUnitsNotFound

// Client is a go-unit-mangement client. Its endpoint can change while it is
// in use (SetEndpoint), as service discovery finds the units server and
// renews its token.
type Client struct {
	http *http.Client
	// changed is poked (never blocking) when the endpoint changes.
	changed chan struct{}

	mu             sync.RWMutex
	base           *url.URL
	token          string
	onUnauthorized func(token string)
	// streams are the open event streams, closed when the endpoint changes.
	streams map[*stream]struct{}
}

// New returns a client of the units server at rawURL, e.g.
// https://units.example.org, authenticating with the API token token. Plain
// http is accepted too (e.g. http://units:8080 on a private container
// network), where the token travels in the clear: use https across networks
// that aren't trusted.
func New(rawURL, token string) (*Client, error) {
	c := NewUnconfigured()
	if err := c.SetEndpoint(rawURL, token); err != nil {
		return nil, err
	}

	return c, nil
}

// NewUnconfigured returns a client without an endpoint: its requests fail
// with ErrNotConfigured until SetEndpoint is called.
func NewUnconfigured() *Client {
	return &Client{
		http:    &http.Client{Timeout: timeout},
		changed: make(chan struct{}, 1),
		streams: map[*stream]struct{}{},
	}
}

// ParseURL checks a units server base URL, https://host[:port] or
// http://host[:port], and returns it without a trailing slash.
func ParseURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSuffix(rawURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("parse units URL: %w", err)
	}

	if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("units URL %q: want https://host[:port] or http://host[:port]", rawURL)
	}

	return u, nil
}

// SetEndpoint points the client at the units server at rawURL with token.
// When either changes, the open event streams are closed, so their readers
// reconnect to the new endpoint.
func (c *Client) SetEndpoint(rawURL, token string) error {
	u, err := ParseURL(rawURL)
	if err != nil {
		return err
	}

	if token == "" {
		return errors.New("units token is empty")
	}

	c.mu.Lock()
	same := c.base != nil && c.base.String() == u.String() && c.token == token
	c.base, c.token = u, token

	var stale []*stream

	if !same {
		for s := range c.streams {
			stale = append(stale, s)
		}
	}
	c.mu.Unlock()

	if same {
		return nil
	}

	for _, s := range stale {
		_ = s.conn.Close(websocket.StatusGoingAway, "units server endpoint changed")
	}

	select {
	case c.changed <- struct{}{}:
	default:
	}

	return nil
}

// Endpoint returns the units server's base URL, empty until it is set.
func (c *Client) Endpoint() string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if c.base == nil {
		return ""
	}

	return c.base.String()
}

// Configured reports whether the client has an endpoint.
func (c *Client) Configured() bool { return c.Endpoint() != "" }

// Changed implements usecase.SourceChanges: it receives when the endpoint
// changes, so a reader waiting to reconnect can do so at once.
func (c *Client) Changed() <-chan struct{} { return c.changed }

// OnUnauthorized has f called with the token a request used when the units
// server answers it with 401, e.g. to get a new token.
func (c *Client) OnUnauthorized(f func(token string)) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.onUnauthorized = f
}

// endpoint returns the base URL and token for one request.
func (c *Client) endpoint() (*url.URL, string, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if c.base == nil {
		return nil, "", ErrNotConfigured
	}

	u := *c.base

	return &u, c.token, nil
}

// statusError builds the error of a non-2xx answer to a request made with
// token, telling the OnUnauthorized hook of a 401.
func (c *Client) statusError(token string, status int, body io.Reader) *StatusError {
	if status == http.StatusUnauthorized {
		c.mu.RLock()
		f := c.onUnauthorized
		c.mu.RUnlock()

		if f != nil {
			f(token)
		}
	}

	return &StatusError{Status: status, Message: httpx.Message(body, maxMessageBytes)}
}

// StatusError is a units server answer other than 2xx.
type StatusError struct {
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("units server answered %d", e.Status)
	}

	return fmt.Sprintf("units server answered %d: %s", e.Status, e.Message)
}

// unitJSON is the part of a unit, as the units server serves it, the API
// uses.
type unitJSON struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status *struct {
		Code      *int       `json:"code"`
		Timestamp *time.Time `json:"timestamp"`
	} `json:"status"`
	TacticalName *tacticalNameJSON `json:"tacticalName"`
	// Symbol is null when the unit has none; a server from before symbols
	// existed leaves it out.
	Symbol map[string]string `json:"symbol"`
	// Requests are absent from servers from before requests existed.
	Requests []requestJSON `json:"requests"`
	// Position is null when unknown.
	Position  *positionJSON `json:"position"`
	UpdatedAt time.Time     `json:"updatedAt"`
}

type positionJSON struct {
	Lat       float64    `json:"lat"`
	Lon       float64    `json:"lon"`
	Accuracy  *float64   `json:"accuracy"`
	Course    *float64   `json:"course"`
	Timestamp *time.Time `json:"timestamp"`
}

type requestJSON struct {
	Code           int        `json:"code"`
	Timestamp      time.Time  `json:"timestamp"`
	AcknowledgedAt *time.Time `json:"acknowledgedAt"`
	AcknowledgedBy *string    `json:"acknowledgedBy"`
}

type tacticalNameJSON struct {
	Organisation        string `json:"organisation"`
	RegionalAssociation string `json:"regionalAssociation"`
	LocalAssociation    string `json:"localAssociation"`
	Function            string `json:"function"`
	Number              string `json:"number"`
}

// callSign formats the tactical name as spoken, e.g. "Rotkreuz Musterstadt
// 12/83-1", as the units server's UI does: separators next to missing parts
// are left out.
func (n *tacticalNameJSON) callSign() string {
	if n == nil {
		return ""
	}

	localFunction := joinNonEmpty("/", n.LocalAssociation, n.Function)
	code := joinNonEmpty("-", localFunction, n.Number)

	return joinNonEmpty(" ", n.Organisation, n.RegionalAssociation, code)
}

func joinNonEmpty(sep string, parts ...string) string {
	kept := parts[:0:0]
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			kept = append(kept, p)
		}
	}

	return strings.Join(kept, sep)
}

func (u *unitJSON) domain() domain.Unit {
	out := domain.Unit{ID: u.ID, Name: u.Name, CallSign: u.TacticalName.callSign(), UpdatedAt: u.UpdatedAt}
	if n := u.TacticalName; n != nil {
		out.Function = strings.TrimSpace(n.Function)
		out.TacticalName = &domain.UnitTacticalName{
			Organisation:        strings.TrimSpace(n.Organisation),
			RegionalAssociation: strings.TrimSpace(n.RegionalAssociation),
			LocalAssociation:    strings.TrimSpace(n.LocalAssociation),
			Function:            out.Function,
			Number:              strings.TrimSpace(n.Number),
		}
	}
	// Components the units server leaves empty are left out.
	for k, v := range u.Symbol {
		if v = strings.TrimSpace(v); v != "" {
			if out.Symbol == nil {
				out.Symbol = map[string]string{}
			}

			out.Symbol[k] = v
		}
	}
	// A server from before statuses existed sends none.
	if st := u.Status; st != nil && st.Code != nil && st.Timestamp != nil {
		out.Status = &domain.UnitStatus{Code: *st.Code, At: *st.Timestamp}
	}

	for _, r := range u.Requests {
		req := domain.UnitStatusRequest{Code: r.Code, At: r.Timestamp, AcknowledgedAt: r.AcknowledgedAt}
		if r.AcknowledgedBy != nil {
			req.AcknowledgedBy = *r.AcknowledgedBy
		}

		out.Requests = append(out.Requests, req)
	}

	if p := u.Position; p != nil {
		out.Position = &domain.UnitPosition{Lat: p.Lat, Lon: p.Lon, Accuracy: p.Accuracy, Course: p.Course, At: p.Timestamp}
	}

	return out
}

// List implements usecase.UnitSource.
func (c *Client) List(ctx context.Context) ([]domain.Unit, error) {
	base, token, err := c.endpoint()
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.JoinPath("api", "units").String(), nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list units: %w", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if !httpx.IsSuccess(resp.StatusCode) {
		return nil, c.statusError(token, resp.StatusCode, resp.Body)
	}

	var units []unitJSON
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONBytes)).Decode(&units); err != nil {
		return nil, fmt.Errorf("decode units: %w", err)
	}

	out := make([]domain.Unit, len(units))
	for i := range units {
		out[i] = units[i].domain()
	}

	return out, nil
}

// Acknowledge implements usecase.UnitSource: POST
// /api/units/{id}/status-requests/{code}/acknowledge, recorded at the units
// server under the API's own account. 202 means it forwarded it to the
// instance it mirrors the unit from.
func (c *Client) Acknowledge(ctx context.Context, id string, code int) error {
	unitID, ok := unitPathID(id)
	if !ok {
		return fmt.Errorf("%w: invalid unit id %q", domain.ErrNotFound, id)
	}

	base, token, err := c.endpoint()
	if err != nil {
		return err
	}

	u := base.JoinPath("api", "units", url.PathEscape(unitID), "status-requests", url.PathEscape(strconv.Itoa(code)), "acknowledge")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("acknowledge status request: %w", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if httpx.IsSuccess(resp.StatusCode) {
		httpx.Drain(resp.Body, maxJSONBytes)
		return nil
	}

	statusErr := c.statusError(token, resp.StatusCode, resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: %w", domain.ErrNotFound, statusErr)
	}

	return statusErr
}

// positionAtJSON is an entry of GET /api/units/positions.
type positionAtJSON struct {
	UnitID string `json:"unitId"`
	positionJSON
}

// PositionsAt implements usecase.UnitSource: GET /api/units/positions?at=.
// A units server from before that route answers 400 or 404.
func (c *Client) PositionsAt(ctx context.Context, at time.Time) ([]domain.UnitPositionAt, error) {
	base, token, err := c.endpoint()
	if err != nil {
		return nil, err
	}

	u := base.JoinPath("api", "units", "positions")
	u.RawQuery = url.Values{"at": {at.UTC().Format(time.RFC3339)}}.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list unit positions: %w", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if !httpx.IsSuccess(resp.StatusCode) {
		return nil, c.statusError(token, resp.StatusCode, resp.Body)
	}

	var positions []positionAtJSON
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONBytes)).Decode(&positions); err != nil {
		return nil, fmt.Errorf("decode unit positions: %w", err)
	}

	out := make([]domain.UnitPositionAt, len(positions))
	for i, p := range positions {
		out[i] = domain.UnitPositionAt{
			UnitID: p.UnitID, Lat: p.Lat, Lon: p.Lon, Accuracy: p.Accuracy, Course: p.Course, At: p.Timestamp,
		}
	}

	return out, nil
}

// unitPathID returns id as a path segment of the units server's API. Unit
// IDs there are UUIDs, so anything that doesn't parse as one, such as ".." or
// a value with a slash, can't name a unit and must not reach the upstream URL.
func unitPathID(id string) (string, bool) {
	u, err := uuid.Parse(id)
	if err != nil {
		return "", false
	}

	return u.String(), true
}

// notificationJSON is a notification as the units server takes and serves
// it.
type notificationJSON struct {
	ID          string                         `json:"id,omitempty"`
	Kind        domain.UnitNotificationKind    `json:"kind"`
	UnitID      string                         `json:"unitId,omitempty"`
	Lat         *float64                       `json:"lat,omitempty"`
	Lon         *float64                       `json:"lon,omitempty"`
	Title       *string                        `json:"title,omitempty"`
	Address     *string                        `json:"address,omitempty"`
	Details     *string                        `json:"details,omitempty"`
	ReferenceID *string                        `json:"referenceId,omitempty"`
	Changed     []domain.UnitNotificationField `json:"changed,omitempty"`
	Timestamp   time.Time                      `json:"timestamp"`
}

func optional(s string) *string {
	if s == "" {
		return nil
	}

	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

// SendNotification implements usecase.UnitSource: POST
// /api/units/{id}/notifications, recorded at the units server under the
// API's own account. The units server answers 201 for a new notification,
// 200 when it replaced one.
func (c *Client) SendNotification(ctx context.Context, n domain.UnitNotification) (domain.UnitNotification, error) {
	unitID, ok := unitPathID(n.UnitID)
	if !ok {
		return domain.UnitNotification{}, fmt.Errorf("%w: invalid unit id %q", domain.ErrNotFound, n.UnitID)
	}

	base, token, err := c.endpoint()
	if err != nil {
		return domain.UnitNotification{}, err
	}

	in := notificationJSON{
		Kind: n.Kind, Title: optional(n.Title), Address: optional(n.Address), Details: optional(n.Details),
		ReferenceID: optional(n.ReferenceID), Changed: n.Changed, Timestamp: n.At.UTC(),
	}
	if n.Coordinates != nil {
		in.Lat, in.Lon = &n.Coordinates.Lat, &n.Coordinates.Lon
	}

	body, err := json.Marshal(in)
	if err != nil {
		return domain.UnitNotification{}, fmt.Errorf("encode notification: %w", err)
	}

	u := base.JoinPath("api", "units", url.PathEscape(unitID), "notifications")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return domain.UnitNotification{}, fmt.Errorf("build request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return domain.UnitNotification{}, fmt.Errorf("send notification: %w", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if !httpx.IsSuccess(resp.StatusCode) {
		statusErr := c.statusError(token, resp.StatusCode, resp.Body)
		if resp.StatusCode == http.StatusNotFound {
			return domain.UnitNotification{}, fmt.Errorf("%w: %w", domain.ErrNotFound, statusErr)
		}

		return domain.UnitNotification{}, statusErr
	}

	var got notificationJSON
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxEventBytes)).Decode(&got); err != nil {
		return domain.UnitNotification{}, fmt.Errorf("decode notification: %w", err)
	}

	sent := domain.UnitNotification{
		ID: got.ID, Kind: got.Kind, UnitID: got.UnitID, Title: deref(got.Title), Address: deref(got.Address),
		Details: deref(got.Details), ReferenceID: deref(got.ReferenceID), Changed: got.Changed, At: got.Timestamp,
	}
	if got.Lat != nil && got.Lon != nil {
		sent.Coordinates = &domain.Coordinates{Lat: *got.Lat, Lon: *got.Lon}
	}

	return sent, nil
}

// Subscribe implements usecase.UnitSource: it opens the units server's event
// stream, GET /api/units/events.
func (c *Client) Subscribe(ctx context.Context) (usecase.UnitStream, error) {
	base, token, err := c.endpoint()
	if err != nil {
		return nil, err
	}

	u := *base.JoinPath("api", "units", "events")
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}

	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	conn, resp, err := websocket.Dial(dialCtx, u.String(), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}

	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			return nil, c.statusError(token, resp.StatusCode, nil)
		}

		return nil, fmt.Errorf("open unit events: %w", err)
	}

	conn.SetReadLimit(maxEventBytes)
	s := &stream{conn: conn, client: c}
	c.mu.Lock()
	// SetEndpoint may have run while dialing; it closed the streams it saw,
	// not this one.
	current := c.base != nil && c.base.String() == base.String() && c.token == token
	if current {
		c.streams[s] = struct{}{}
	}
	c.mu.Unlock()

	if !current {
		_ = conn.Close(websocket.StatusGoingAway, "units server endpoint changed")
		return nil, errors.New("open unit events: the units server endpoint changed")
	}

	return s, nil
}

type stream struct {
	conn   *websocket.Conn
	client *Client
}

type eventJSON struct {
	Type string    `json:"type"`
	ID   string    `json:"id"`
	Unit *unitJSON `json:"unit"`
}

// Next implements usecase.UnitStream. Messages it does not understand are
// skipped, so a newer units server's additions do not break the stream.
func (s *stream) Next(ctx context.Context) (domain.UnitEvent, error) {
	for {
		typ, data, err := s.conn.Read(ctx)
		if err != nil {
			return domain.UnitEvent{}, fmt.Errorf("read unit event: %w", err)
		}

		var ev eventJSON
		if typ != websocket.MessageText || json.Unmarshal(data, &ev) != nil || ev.ID == "" {
			continue
		}

		out := domain.UnitEvent{Type: domain.UnitEventType(ev.Type), ID: ev.ID}
		switch out.Type {
		case domain.UnitCreated, domain.UnitUpdated:
			if ev.Unit == nil {
				continue
			}

			u := ev.Unit.domain()
			out.Unit = &u
		case domain.UnitDeleted:
		default:
			continue
		}

		return out, nil
	}
}

// Close implements usecase.UnitStream.
func (s *stream) Close() error {
	s.client.mu.Lock()
	delete(s.client.streams, s)
	s.client.mu.Unlock()

	if err := s.conn.Close(websocket.StatusNormalClosure, ""); err != nil {
		return fmt.Errorf("close unit events: %w", err)
	}

	return nil
}

// Version implements usecase.VersionReporter: GET /api/version.
func (c *Client) Version(ctx context.Context) (string, error) {
	base, token, err := c.endpoint()
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.JoinPath("api", "version").String(), nil)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("request version: %w", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if !httpx.IsSuccess(resp.StatusCode) {
		return "", c.statusError(token, resp.StatusCode, resp.Body)
	}

	var v struct {
		Version string `json:"version"`
		Commit  string `json:"commit"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxMessageBytes)).Decode(&v); err != nil {
		return "", fmt.Errorf("decode version: %w", err)
	}

	return usecase.ReleaseVersion(v.Version, v.Commit), nil
}
