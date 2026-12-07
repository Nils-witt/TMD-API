// Package gotenberg is the outbound adapter to a Gotenberg 8 or 9 server, whose
// Chromium converts mission export pages to PDF documents.
package gotenberg

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/nils-witt/universal-go-api/internal/infrastructure/httpx"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

var (
	_ usecase.PDFConverter    = (*Client)(nil)
	_ usecase.HealthChecker   = (*Client)(nil)
	_ usecase.VersionReporter = (*Client)(nil)
)

const (
	// timeout bounds a conversion, including reading the PDF.
	timeout = 60 * time.Second
	// maxPDFBytes bounds the PDF documents read.
	maxPDFBytes = 256 << 20
	// maxMessageBytes bounds the error message read from a failed answer.
	maxMessageBytes = 1 << 10
)

const (
	// convertPath is the route converting an HTML page with Chromium.
	convertPath = "/forms/chromium/convert/html"
	// healthPath is Gotenberg's health check, which also checks Chromium.
	healthPath = "/health"
	// versionPath answers the version as plain text.
	versionPath = "/version"
)

// Client is a Gotenberg client.
type Client struct {
	base string
	http *http.Client
}

// New returns a client of the Gotenberg server at rawURL, e.g.
// http://127.0.0.1:3000.
func New(rawURL string) (*Client, error) {
	u, err := url.Parse(strings.TrimSuffix(rawURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("parse Gotenberg URL: %w", err)
	}

	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("gotenberg URL %q: want http(s)://host[:port]", rawURL)
	}

	return &Client{base: u.String(), http: &http.Client{Timeout: timeout}}, nil
}

// Convert returns the PDF document of the self-contained HTML page html,
// laid out by the page's @page rules with backgrounds printed.
func (c *Client) Convert(ctx context.Context, html string) ([]byte, error) {
	var body bytes.Buffer

	form := multipart.NewWriter(&body)

	file, err := form.CreateFormFile("files", "index.html")
	if err != nil {
		return nil, fmt.Errorf("build Gotenberg request: %w", err)
	}

	if _, err := io.WriteString(file, html); err != nil {
		return nil, fmt.Errorf("build Gotenberg request: %w", err)
	}

	for _, field := range [][2]string{{"preferCssPageSize", "true"}, {"printBackground", "true"}} {
		if err := form.WriteField(field[0], field[1]); err != nil {
			return nil, fmt.Errorf("build Gotenberg request: %w", err)
		}
	}

	if err := form.Close(); err != nil {
		return nil, fmt.Errorf("build Gotenberg request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+convertPath, &body)
	if err != nil {
		return nil, fmt.Errorf("build Gotenberg request: %w", err)
	}

	req.Header.Set("Content-Type", form.FormDataContentType())

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gotenberg: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gotenberg: %s: %s", resp.Status, httpx.Message(resp.Body, maxMessageBytes))
	}

	pdf, err := io.ReadAll(io.LimitReader(resp.Body, maxPDFBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read Gotenberg PDF: %w", err)
	}

	if len(pdf) > maxPDFBytes {
		return nil, fmt.Errorf("gotenberg PDF exceeds %d bytes", maxPDFBytes)
	}

	return pdf, nil
}

// Ping implements usecase.HealthChecker: GET /health.
func (c *Client) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+healthPath, nil)
	if err != nil {
		return fmt.Errorf("build Gotenberg request: %w", err)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("gotenberg health check: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	httpx.Drain(resp.Body, maxMessageBytes)

	if !httpx.IsSuccess(resp.StatusCode) {
		return &usecase.ServiceStatusError{Status: resp.StatusCode}
	}

	return nil
}

// Version implements usecase.VersionReporter: GET /version.
func (c *Client) Version(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+versionPath, nil)
	if err != nil {
		return "", fmt.Errorf("build Gotenberg request: %w", err)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("gotenberg version: %w", err)
	}

	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMessageBytes))
	if err != nil {
		return "", fmt.Errorf("read Gotenberg version: %w", err)
	}

	if !httpx.IsSuccess(resp.StatusCode) {
		return "", &usecase.ServiceStatusError{Status: resp.StatusCode}
	}

	return usecase.ReleaseVersion(string(body), ""), nil
}
