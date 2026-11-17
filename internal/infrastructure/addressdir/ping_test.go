package addressdir_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/infrastructure/addressdir"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

func TestClient_Ping(t *testing.T) {
	t.Parallel()
	var status atomic.Int32
	status.Store(http.StatusOK)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/healthz" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(int(status.Load()))
	}))
	t.Cleanup(srv.Close)
	c, err := addressdir.New(srv.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}

	if err := c.Ping(context.Background()); err != nil {
		t.Errorf("Ping = %v", err)
	}
	status.Store(http.StatusServiceUnavailable)
	var statusErr *usecase.ServiceStatusError
	if err := c.Ping(context.Background()); !errors.As(err, &statusErr) || statusErr.Status != http.StatusServiceUnavailable {
		t.Errorf("Ping = %v, want a 503 status error", err)
	}
	srv.Close()
	if err := c.Ping(context.Background()); err == nil || errors.As(err, &statusErr) {
		t.Errorf("Ping of a closed server = %v, want a transport error", err)
	}
}
