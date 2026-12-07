package gotenberg_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/infrastructure/gotenberg"
)

func TestClient_Version(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/version" {
			http.NotFound(w, r)
			return
		}

		_, _ = w.Write([]byte("8.21.1\n"))
	}))
	defer srv.Close()

	c, err := gotenberg.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	got, err := c.Version(context.Background())
	if err != nil || got != "8.21.1" {
		t.Errorf("Version() = %q, %v; want %q", got, err, "8.21.1")
	}
}
