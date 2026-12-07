package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthcheck(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}

		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	t.Setenv("WORKER_HTTP_ADDR", ":"+port)

	if err := healthcheck(); err != nil {
		t.Fatal(err)
	}

	status = http.StatusServiceUnavailable

	if err := healthcheck(); err == nil {
		t.Fatal("healthy on 503")
	}
}

func TestLoopbackAddr(t *testing.T) {
	t.Parallel()

	for listen, want := range map[string]string{
		":8081": "127.0.0.1:8081", "[::]:8081": "127.0.0.1:8081", "10.0.0.1:9": "10.0.0.1:9", "bad": "bad",
	} {
		if got := loopbackAddr(listen); got != want {
			t.Errorf("loopbackAddr(%q) = %q, want %q", listen, got, want)
		}
	}
}

func TestNoBlobs(t *testing.T) {
	t.Parallel()

	if _, _, err := (noBlobs{}).Put(context.Background(), nil); !errors.Is(err, errNoBlobs) {
		t.Errorf("Put: %v", err)
	}

	if _, err := (noBlobs{}).Open(context.Background(), "x"); !errors.Is(err, errNoBlobs) {
		t.Errorf("Open: %v", err)
	}
}
