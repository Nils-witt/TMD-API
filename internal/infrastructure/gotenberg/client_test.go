package gotenberg_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/infrastructure/gotenberg"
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

	pdf, err := c.Convert(t.Context(), page)
	if err != nil || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatalf("Convert = %q, %v", pdf, err)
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

	if _, err := c.Convert(t.Context(), "<p>x</p>"); err == nil || !strings.Contains(err.Error(), "chromium crashed") {
		t.Errorf("Convert error = %v, want the server's message", err)
	}
}
