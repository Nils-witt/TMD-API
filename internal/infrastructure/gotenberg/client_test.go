package gotenberg_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nilswitt.dev/tmd-api/internal/infrastructure/gotenberg"
	"nilswitt.dev/tmd-api/internal/usecase"
)

func TestNew_URLs(t *testing.T) {
	t.Parallel()

	for raw, ok := range map[string]bool{
		"http://127.0.0.1:3000":   true,
		"http://gotenberg:3000/":  true,
		"https://pdf.example.org": true,
		"ftp://gotenberg":         false,
		"gotenberg:3000":          false,
		"http://":                 false,
	} {
		if _, err := gotenberg.New(raw); ok != (err == nil) {
			t.Errorf("New(%q) error = %v, want ok=%t", raw, err, ok)
		}
	}
}

func TestClient_Convert(t *testing.T) {
	t.Parallel()

	const page = "<!doctype html><p>Report</p>"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/forms/chromium/convert/html" {
			http.Error(w, "wrong route "+r.Method+" "+r.URL.Path, http.StatusNotFound)

			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := r.ParseMultipartForm(1 << 20); err != nil { //nolint:gosec // G120: the body is bounded above
			http.Error(w, err.Error(), http.StatusBadRequest)

			return
		}

		if r.FormValue("stages") != "" {
			http.Error(w, "stages without attachments", http.StatusBadRequest)

			return
		}

		if r.FormValue("preferCssPageSize") != "true" || r.FormValue("printBackground") != "true" {
			http.Error(w, "missing options", http.StatusBadRequest)

			return
		}

		f, h, err := r.FormFile("files")
		if err != nil || h.Filename != "index.html" {
			http.Error(w, "missing index.html", http.StatusBadRequest)

			return
		}

		html, _ := io.ReadAll(f)
		if string(html) != page {
			http.Error(w, "wrong page", http.StatusBadRequest)

			return
		}

		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF-1.7 fake"))
	}))
	t.Cleanup(srv.Close)

	c, err := gotenberg.New(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}

	pdf, err := c.Convert(t.Context(), page, nil)
	if err != nil || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatalf("Convert = %q, %v", pdf, err)
	}
}

func TestClient_Convert_Attachments(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := r.ParseMultipartForm(1 << 20); err != nil { //nolint:gosec // G120: the body is bounded above
			http.Error(w, err.Error(), http.StatusBadRequest)

			return
		}

		var stages []struct {
			Op   string `json:"op"`
			File string `json:"file"`
		}
		if err := json.Unmarshal([]byte(r.FormValue("stages")), &stages); err != nil ||
			len(stages) != 1 || stages[0].Op != "attach" || stages[0].File != "logbook.json" {
			http.Error(w, "wrong stages "+r.FormValue("stages"), http.StatusBadRequest)

			return
		}

		names := map[string]string{}

		for _, h := range r.MultipartForm.File["files"] {
			f, err := h.Open()
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)

				return
			}

			b, _ := io.ReadAll(f)
			_ = f.Close()
			names[h.Filename] = string(b)
		}

		if names["logbook.json"] != `[{"text":"x"}]` || names["index.html"] == "" {
			http.Error(w, "wrong files", http.StatusBadRequest)

			return
		}

		_, _ = w.Write([]byte("%PDF-1.7 fake"))
	}))
	t.Cleanup(srv.Close)

	c, err := gotenberg.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	att := usecase.Attachment{
		Name: "logbook.json", MediaType: "application/json",
		Open: func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(`[{"text":"x"}]`)), nil
		},
	}

	if _, err := c.Convert(t.Context(), "<p>x</p>", []usecase.Attachment{att}); err != nil {
		t.Fatalf("Convert: %v", err)
	}
}

func TestClient_Convert_AttachmentFails(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = w.Write([]byte("%PDF-1.7 fake"))
	}))
	t.Cleanup(srv.Close)

	c, err := gotenberg.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	att := usecase.Attachment{
		Name: "photo.jpg", MediaType: "image/jpeg",
		Open: func(context.Context) (io.ReadCloser, error) { return nil, errors.New("blob gone") },
	}

	if _, err := c.Convert(t.Context(), "<p>x</p>", []usecase.Attachment{att}); err == nil {
		t.Error("Convert succeeded although an attachment could not be read")
	}
}

func TestClient_ConvertFailure(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "chromium crashed", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	c, err := gotenberg.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.Convert(t.Context(), "<p>x</p>", nil); err == nil || !strings.Contains(err.Error(), "chromium crashed") {
		t.Errorf("Convert error = %v, want the server's message", err)
	}
}
