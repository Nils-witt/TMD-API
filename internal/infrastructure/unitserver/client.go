// Package unitserver is the outbound adapter to a go-unit-mangement server,
// whose units' FMS statuses the API follows. Every request carries the
// configured API token, so it never reaches the browser.
package unitserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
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

// Client is a go-unit-mangement client.
type Client struct {
	base  *url.URL
	token string
	http  *http.Client
}

// New returns a client of the units server at rawURL, e.g.
// https://units.example.org, authenticating with the API token token. Plain
// http is accepted for loopback hosts only, so the token never travels in
// the clear.
func New(rawURL, token string) (*Client, error) {
	u, err := url.Parse(strings.TrimSuffix(rawURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("parse units URL: %w", err)
	}
	switch {
	case u.Scheme == "https" && u.Host != "":
	case u.Scheme == "http" && isLoopback(u.Hostname()):
	default:
		return nil, fmt.Errorf("units URL %q: want https://host[:port] (http only for loopback hosts)", rawURL)
	}
	if token == "" {
		return nil, errors.New("units token is empty")
	}
	return &Client{base: u, token: token, http: &http.Client{Timeout: timeout}}, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base.JoinPath("api", "units").String(), nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list units: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, maxMessageBytes))
		return nil, &StatusError{Status: resp.StatusCode, Message: strings.TrimSpace(string(msg))}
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
	// The id is one path segment: JoinPath would resolve "/" and "..".
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) {
		return fmt.Errorf("%w: invalid unit id %q", domain.ErrNotFound, id)
	}
	u := c.base.JoinPath("api", "units", url.PathEscape(id), "status-requests", strconv.Itoa(code), "acknowledge")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("acknowledge status request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 == 2 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxJSONBytes))
		return nil
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, maxMessageBytes))
	statusErr := &StatusError{Status: resp.StatusCode, Message: strings.TrimSpace(string(msg))}
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: %w", domain.ErrNotFound, statusErr)
	}
	return statusErr
}

// Subscribe implements usecase.UnitSource: it opens the units server's event
// stream, GET /api/units/events.
func (c *Client) Subscribe(ctx context.Context) (usecase.UnitStream, error) {
	u := *c.base.JoinPath("api", "units", "events")
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, resp, err := websocket.Dial(dialCtx, u.String(), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + c.token}},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			return nil, &StatusError{Status: resp.StatusCode}
		}
		return nil, fmt.Errorf("open unit events: %w", err)
	}
	conn.SetReadLimit(maxEventBytes)
	return &stream{conn: conn}, nil
}

type stream struct {
	conn *websocket.Conn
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
	if err := s.conn.Close(websocket.StatusNormalClosure, ""); err != nil {
		return fmt.Errorf("close unit events: %w", err)
	}
	return nil
}

// Version implements usecase.VersionReporter: GET /api/version.
func (c *Client) Version(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base.JoinPath("api", "version").String(), nil)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("request version: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, maxMessageBytes))
		return "", &StatusError{Status: resp.StatusCode, Message: strings.TrimSpace(string(msg))}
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
