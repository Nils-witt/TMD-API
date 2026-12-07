package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"time"
)

// defaultHTTPAddr matches the envDefault of config.Config.HTTPAddr.
const defaultHTTPAddr = ":8080"

// healthcheck asks the server listening on HTTP_ADDR for GET /api/health and
// returns nil on 200. The image is distroless, with no shell or HTTP client,
// so its HEALTHCHECK runs `server healthcheck`. It reads HTTP_ADDR directly
// instead of config.Load, which would demand the full configuration.
func healthcheck() error {
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = defaultHTTPAddr
	}

	url := "http://" + loopbackAddr(addr) + "/api/health"

	client := &http.Client{Timeout: 3 * time.Second}

	resp, err := client.Get(url) //nolint:noctx,gosec // one-shot probe of our own loopback port, bounded by the client timeout
	if err != nil {
		return fmt.Errorf("healthcheck: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck: %s returned %s", url, resp.Status)
	}

	return nil
}

// loopbackAddr turns a listen address into one to dial: an empty or
// unspecified host (":8080", "0.0.0.0:8080", "[::]:8080") becomes 127.0.0.1.
func loopbackAddr(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}

	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}

	return net.JoinHostPort(host, port)
}

func runHealthcheck() {
	if err := healthcheck(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
