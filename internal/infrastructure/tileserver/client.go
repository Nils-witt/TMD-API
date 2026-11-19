// Package tileserver is the outbound adapter to a tileserve-go tile server,
// whose maps the map widgets offer as overlays. Every request carries the
// configured API token, so it never reaches the browser.
package tileserver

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

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

var _ usecase.OverlaySource = (*Client)(nil)

const (
	// jsonTimeout bounds a request for the map list or bounds.
	jsonTimeout = 10 * time.Second
	// tileTimeout bounds a tile request, including reading its image.
	tileTimeout = 30 * time.Second
	// maxJSONBytes bounds the JSON answers read.
	maxJSONBytes = 8 << 20
	// maxTileBytes bounds the tile images passed on.
	maxTileBytes = 16 << 20
	// maxMessageBytes bounds the error message read from a failed answer.
	maxMessageBytes = 1 << 10
)

// version is the map version shown: the map's current one.
const version = "current"

// Client is a tile server client.
type Client struct {
	base  *url.URL
	token string
	json  *http.Client
	tiles *http.Client
}

// New returns a client of the tile server at rawURL, e.g.
// https://tiles.example.org, authenticating with the API token token. Plain
// http is accepted for loopback hosts only, so the token never travels in the
// clear.
func New(rawURL, token string) (*Client, error) {
	u, err := url.Parse(strings.TrimSuffix(rawURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("parse tile server URL: %w", err)
	}
	switch {
	case u.Scheme == "https" && u.Host != "":
	case u.Scheme == "http" && isLoopback(u.Hostname()):
	default:
		return nil, fmt.Errorf("tile server URL %q: want https://host[:port] (http only for loopback hosts)", rawURL)
	}
	if token == "" {
		return nil, errors.New("tile server token is empty")
	}
	return &Client{
		base:  u,
		token: token,
		json:  &http.Client{Timeout: jsonTimeout},
		tiles: &http.Client{Timeout: tileTimeout},
	}, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// mapJSON is a map as the tile server answers it.
type mapJSON struct {
	UUID           string `json:"uuid"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	CurrentVersion string `json:"currentVersion"`
}

// boundsJSON is a map version's extent as the tile server answers it.
type boundsJSON struct {
	MinZoom int     `json:"minZoom"`
	MaxZoom int     `json:"maxZoom"`
	West    float64 `json:"west"`
	South   float64 `json:"south"`
	East    float64 `json:"east"`
	North   float64 `json:"north"`
}

// List implements usecase.OverlaySource. Maps without a current version have
// no tiles to show and are left out.
func (c *Client) List(ctx context.Context) ([]domain.Overlay, error) {
	var maps []mapJSON
	if err := c.getJSON(ctx, c.base.JoinPath("maps"), &maps); err != nil {
		return nil, err
	}
	out := make([]domain.Overlay, 0, len(maps))
	for _, m := range maps {
		if m.CurrentVersion == "" {
			continue
		}
		out = append(out, domain.Overlay{ID: m.UUID, Name: m.Name, Description: m.Description})
	}
	return out, nil
}

// Bounds implements usecase.OverlaySource.
func (c *Client) Bounds(ctx context.Context, id string) (domain.OverlayBounds, error) {
	var b boundsJSON
	if err := c.getJSON(ctx, c.base.JoinPath("maps", id, "version", version, "bounds"), &b); err != nil {
		return domain.OverlayBounds{}, err
	}
	return domain.OverlayBounds{
		West: b.West, South: b.South, East: b.East, North: b.North,
		MinZoom: b.MinZoom, MaxZoom: b.MaxZoom,
	}, nil
}

// Tile implements usecase.OverlaySource.
func (c *Client) Tile(ctx context.Context, id string, t domain.TileCoord, cond usecase.TileConditions) (usecase.Tile, error) {
	u := c.base.JoinPath("maps", id, "version", version,
		strconv.Itoa(t.Z), strconv.Itoa(t.X), strconv.Itoa(t.Y)+".png")
	req, err := c.newRequest(ctx, u, "image/*")
	if err != nil {
		return usecase.Tile{}, err
	}
	if cond.IfNoneMatch != "" {
		req.Header.Set("If-None-Match", cond.IfNoneMatch)
	}
	if cond.IfModifiedSince != "" {
		req.Header.Set("If-Modified-Since", cond.IfModifiedSince)
	}
	resp, err := c.tiles.Do(req)
	if err != nil {
		return usecase.Tile{}, fmt.Errorf("request tile: %w", err)
	}
	tile := usecase.Tile{
		ETag:         resp.Header.Get("ETag"),
		LastModified: resp.Header.Get("Last-Modified"),
		CacheControl: resp.Header.Get("Cache-Control"),
	}
	switch {
	case resp.StatusCode == http.StatusNotModified:
		_ = resp.Body.Close()
		tile.NotModified = true
		return tile, nil
	case resp.StatusCode/100 != 2:
		defer func() { _ = resp.Body.Close() }()
		return usecase.Tile{}, statusError(resp)
	}
	tile.ContentType = resp.Header.Get("Content-Type")
	tile.Body = limitedBody{Reader: io.LimitReader(resp.Body, maxTileBytes), Closer: resp.Body}
	return tile, nil
}

// limitedBody reads at most a bound of a response body and closes it.
type limitedBody struct {
	io.Reader
	io.Closer
}

// StatusError is a non-2xx answer of the tile server, other than 404.
type StatusError struct {
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("tile server answered %d", e.Status)
	}
	return fmt.Sprintf("tile server answered %d: %s", e.Status, e.Message)
}

// statusError returns the error of a failed answer: ErrOverlayNotFound for
// 404, else a StatusError with the server's message, a plain text body.
func statusError(resp *http.Response) error {
	if resp.StatusCode == http.StatusNotFound {
		return usecase.ErrOverlayNotFound
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, maxMessageBytes))
	return &StatusError{Status: resp.StatusCode, Message: strings.TrimSpace(string(msg))}
}

func (c *Client) newRequest(ctx context.Context, u *url.URL, accept string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", accept)
	return req, nil
}

func (c *Client) getJSON(ctx context.Context, u *url.URL, out any) error {
	req, err := c.newRequest(ctx, u, "application/json")
	if err != nil {
		return err
	}
	resp, err := c.json.Do(req)
	if err != nil {
		return fmt.Errorf("request %s: %w", u.Path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return statusError(resp)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONBytes)).Decode(out); err != nil {
		return fmt.Errorf("decode answer: %w", err)
	}
	return nil
}

var (
	_ usecase.HealthChecker   = (*Client)(nil)
	_ usecase.VersionReporter = (*Client)(nil)
)

// Ping implements usecase.HealthChecker: GET /healthz.
func (c *Client) Ping(ctx context.Context) error {
	req, err := c.newRequest(ctx, c.base.JoinPath("healthz"), "text/plain")
	if err != nil {
		return err
	}
	resp, err := c.json.Do(req)
	if err != nil {
		return fmt.Errorf("tile server health check: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxMessageBytes))
	if resp.StatusCode/100 != 2 {
		return &usecase.ServiceStatusError{Status: resp.StatusCode}
	}
	return nil
}

// Version implements usecase.VersionReporter: GET /version.
func (c *Client) Version(ctx context.Context) (string, error) {
	var v struct {
		Version string `json:"version"`
		Commit  string `json:"commit"`
	}
	if err := c.getJSON(ctx, c.base.JoinPath("version"), &v); err != nil {
		return "", err
	}
	return usecase.ReleaseVersion(v.Version, v.Commit), nil
}
