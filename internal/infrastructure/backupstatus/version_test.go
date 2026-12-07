package backupstatus_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/infrastructure/backupstatus"
)

func TestClient_Version(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/health" {
			http.NotFound(w, r)
			return
		}

		_, _ = w.Write([]byte(`{"status":"ok","version":"v0.9.2","database":"ok"}`))
	}))
	defer srv.Close()

	c, err := backupstatus.New(srv.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}

	got, err := c.Version(context.Background())
	if err != nil || got != "v0.9.2" {
		t.Errorf("Version() = %q, %v; want %q", got, err, "v0.9.2")
	}
}
