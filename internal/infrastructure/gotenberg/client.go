// Package gotenberg is the outbound adapter to a Gotenberg 8 or 9 server, whose
// Chromium converts mission export pages to PDF documents. Embedding files in
// the documents needs Gotenberg 9.
package gotenberg

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	"nilswitt.dev/tmd-api/internal/infrastructure/httpx"
	"nilswitt.dev/tmd-api/internal/usecase"
)

var (
	_ usecase.PDFConverter    = (*Client)(nil)
	_ usecase.HealthChecker   = (*Client)(nil)
	_ usecase.VersionReporter = (*Client)(nil)
)

const (
	// timeout bounds a conversion, including sending the attachments and
	// reading the PDF.
	timeout = 120 * time.Second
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
// laid out by the page's @page rules with backgrounds printed, with
// attachments embedded. The attachments are streamed to Gotenberg, which needs
// version 9 to attach them; without attachments any version 8 or 9 converts.
func (c *Client) Convert(ctx context.Context, html string, attachments []usecase.Attachment) ([]byte, error) {
	body, w := io.Pipe()
	form := multipart.NewWriter(w)

	written := make(chan error, 1)

	go func() {
		err := writeForm(ctx, form, html, attachments)

		_ = w.CloseWithError(err)
		written <- err
	}()

	pdf, err := c.convert(ctx, body, form.FormDataContentType())

	// The transport closes body when it is done, failing a form still being
	// written, so the writer ends.
	_ = body.Close()

	if formErr := <-written; formErr != nil && !errors.Is(formErr, io.ErrClosedPipe) {
		return nil, fmt.Errorf("build Gotenberg request: %w", formErr)
	}

	return pdf, err
}

// writeForm writes the conversion's form: the page as index.html, each
// attachment as another file, and the stages attaching them.
func writeForm(ctx context.Context, form *multipart.Writer, html string, attachments []usecase.Attachment) error {
	file, err := form.CreateFormFile("files", "index.html")
	if err != nil {
		return err
	}

	if _, err := io.WriteString(file, html); err != nil {
		return err
	}

	fields := [][2]string{{"preferCssPageSize", "true"}, {"printBackground", "true"}}

	if len(attachments) > 0 {
		stages := make([]attachStage, 0, len(attachments))
		for _, a := range attachments {
			stages = append(stages, attachStage{Op: "attach", File: a.Name})
		}

		raw, err := json.Marshal(stages)
		if err != nil {
			return err
		}

		fields = append(fields, [2]string{"stages", string(raw)})
	}

	for _, field := range fields {
		if err := form.WriteField(field[0], field[1]); err != nil {
			return err
		}
	}

	for _, a := range attachments {
		if err := writeAttachment(ctx, form, a); err != nil {
			return err
		}
	}

	return form.Close()
}

// attachStage is a stage of Gotenberg 9's post-processing that embeds an
// uploaded file in the PDF document.
type attachStage struct {
	Op   string `json:"op"`
	File string `json:"file"`
}

func writeAttachment(ctx context.Context, form *multipart.Writer, a usecase.Attachment) error {
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "files", "filename": a.Name}))
	h.Set("Content-Type", cmp.Or(a.MediaType, "application/octet-stream"))

	part, err := form.CreatePart(h)
	if err != nil {
		return err
	}

	content, err := a.Open(ctx)
	if err != nil {
		return fmt.Errorf("attachment %q: %w", a.Name, err)
	}
	defer func() { _ = content.Close() }()

	if _, err := io.Copy(part, content); err != nil {
		return fmt.Errorf("attachment %q: %w", a.Name, err)
	}

	return nil
}

// convert posts the form read from body and returns the PDF document
// answered.
func (c *Client) convert(ctx context.Context, body io.Reader, contentType string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+convertPath, body)
	if err != nil {
		return nil, fmt.Errorf("build Gotenberg request: %w", err)
	}

	req.Header.Set("Content-Type", contentType)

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
