// Package backupstatus is the outbound adapter to a go-backup-tool instance,
// whose job and target states the SPA shows in its menu bar. Every request
// carries the configured API token, so it never reaches the browser.
package backupstatus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/httpx"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

var (
	_ usecase.BackupStatusSource = (*Client)(nil)
	_ usecase.VersionReporter    = (*Client)(nil)
)

const (
	// timeout bounds a status request.
	timeout = 10 * time.Second
	// maxJSONBytes bounds the status answer read.
	maxJSONBytes = 8 << 20
	// maxMessageBytes bounds the error message read from a failed answer.
	maxMessageBytes = 1 << 10
)

// Client is a go-backup-tool client.
type Client struct {
	base  *url.URL
	token string
	http  *http.Client
}

// New returns a client of the go-backup-tool instance at rawURL, e.g.
// https://backup.example.org, authenticating with the dashboard API token
// token. Plain http is accepted for loopback hosts only, so the token never
// travels in the clear.
func New(rawURL, token string) (*Client, error) {
	u, err := url.Parse(strings.TrimSuffix(rawURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("parse backup status URL: %w", err)
	}

	switch {
	case u.Scheme == "https" && u.Host != "":
	case u.Scheme == "http" && isLoopback(u.Hostname()):
	default:
		return nil, fmt.Errorf("backup status URL %q: want https://host[:port] (http only for loopback hosts)", rawURL)
	}

	if token == "" {
		return nil, errors.New("backup status token is empty")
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

// jobJSON is a JobSnapshot as go-backup-tool answers it.
type jobJSON struct {
	Name      string       `json:"name"`
	Kind      string       `json:"kind"`
	State     string       `json:"state"`
	Error     string       `json:"error"`
	Interval  string       `json:"interval"`
	Size      string       `json:"size"`
	LastStart time.Time    `json:"last_start"`
	LastEnd   time.Time    `json:"last_end"`
	NextRun   time.Time    `json:"next_run"`
	Targets   []targetJSON `json:"targets"`
}

// targetJSON is a TargetSnapshot as go-backup-tool answers it.
type targetJSON struct {
	Server string `json:"server"`
	Bucket string `json:"bucket"`
	Kind   string `json:"kind"`
	State  string `json:"state"`
	Error  string `json:"error"`
}

// Status implements usecase.BackupStatusSource.
func (c *Client) Status(ctx context.Context) ([]domain.BackupJob, error) {
	u := c.base.JoinPath("api", "status")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request status: %w", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if !httpx.IsSuccess(resp.StatusCode) {
		return nil, &StatusError{Status: resp.StatusCode, Message: httpx.Message(resp.Body, maxMessageBytes)}
	}

	var jobs []jobJSON
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONBytes)).Decode(&jobs); err != nil {
		return nil, fmt.Errorf("decode answer: %w", err)
	}

	out := make([]domain.BackupJob, len(jobs))
	for i, j := range jobs {
		targets := make([]domain.BackupTarget, len(j.Targets))
		for k, t := range j.Targets {
			targets[k] = domain.BackupTarget{
				Server: t.Server, Bucket: t.Bucket, Kind: t.Kind,
				State: domain.BackupState(t.State), Error: t.Error,
			}
		}

		out[i] = domain.BackupJob{
			Name: j.Name, Kind: j.Kind, State: domain.BackupState(j.State), Error: j.Error,
			Interval: j.Interval, Size: j.Size,
			LastStart: nonZero(j.LastStart), LastEnd: nonZero(j.LastEnd), NextRun: nonZero(j.NextRun),
			Targets: targets,
		}
	}

	return out, nil
}

// nonZero returns nil for the zero time, which go-backup-tool sends for a
// time that is unset.
func nonZero(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}

	return &t
}

// StatusError is a non-2xx answer of go-backup-tool.
type StatusError struct {
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("go-backup-tool answered %d", e.Status)
	}

	return fmt.Sprintf("go-backup-tool answered %d: %s", e.Status, e.Message)
}

// Version implements usecase.VersionReporter: GET /api/health, which is
// public and tells the version.
func (c *Client) Version(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base.JoinPath("api", "health").String(), nil)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}

	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("request health: %w", err)
	}

	defer func() { _ = resp.Body.Close() }()
	// A degraded instance answers 503 and still tells its version.
	var v struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxMessageBytes)).Decode(&v); err != nil {
		return "", &StatusError{Status: resp.StatusCode}
	}

	return usecase.ReleaseVersion(v.Version, ""), nil
}
