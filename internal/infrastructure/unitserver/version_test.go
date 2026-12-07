package unitserver_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/infrastructure/unitserver"
)

func TestClient_Version(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/version" {
			http.NotFound(w, r)
			return
		}

		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		_, _ = w.Write([]byte(`{"version":"v1.4.0","commit":"0123456789abcdef"}`))
	}))
	defer srv.Close()

	c, err := unitserver.New(srv.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}

	got, err := c.Version(context.Background())
	if err != nil || got != "v1.4.0" {
		t.Errorf("Version() = %q, %v; want %q", got, err, "v1.4.0")
	}
}
