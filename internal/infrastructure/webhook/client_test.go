package webhook

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

func request(url string, headers ...domain.TaskActionHeader) usecase.TaskActionRequest {
	return usecase.TaskActionRequest{
		Task:    domain.Task{ID: "t1", Name: "Pump"},
		Mission: domain.Mission{ID: "m1"},
		Action:  &domain.WebhookTaskAction{URL: url, Method: http.MethodPost, Headers: headers, Body: "{{task.name}}"},
		Actor:   "jdoe",
		At:      time.Now(),
	}
}

func TestExecute(t *testing.T) {
	t.Parallel()

	var (
		got  *http.Request
		body string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		b, _ := io.ReadAll(r.Body)
		body = string(b)

		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/fail":
			http.Error(w, "broken", http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	t.Cleanup(srv.Close)

	c := New(Options{Timeout: 5 * time.Second, AllowPrivate: true, UserAgent: "test/1"})

	res, err := c.Execute(t.Context(), request(srv.URL+"/ok", domain.TaskActionHeader{Name: "Authorization", Value: "Bearer x", Secret: true}))
	if err != nil || res.HTTPStatus != http.StatusAccepted {
		t.Fatalf("Execute = %+v, %v", res, err)
	}

	if body != "Pump" || got.Header.Get("Authorization") != "Bearer x" || got.Header.Get("User-Agent") != "test/1" {
		t.Errorf("request %v %q", got.Header, body)
	}

	// Non-2xx answers fail, with the status and what the server said.
	res, err = c.Execute(t.Context(), request(srv.URL+"/fail"))

	ae, ok := domain.IsTaskActionError(err)
	if !ok || ae.HTTPStatus != http.StatusBadGateway || res.HTTPStatus != http.StatusBadGateway || !strings.Contains(err.Error(), "broken") {
		t.Errorf("failing Execute = %+v, %v", res, err)
	}

	// Redirects are not followed.
	if res, err := c.Execute(t.Context(), request(srv.URL+"/redirect")); err == nil || res.HTTPStatus != http.StatusFound {
		t.Errorf("redirect Execute = %+v, %v", res, err)
	}
}

func TestExecuteBlocksPrivateAddresses(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(srv.Close)

	c := New(Options{Timeout: 5 * time.Second})

	_, err := c.Execute(t.Context(), request(srv.URL))
	if !errors.Is(err, errBlockedAddress) {
		t.Errorf("loopback: %v, want blocked", err)
	}

	if strings.Contains(err.Error(), srv.URL) {
		t.Errorf("error %v contains the URL", err)
	}

	allowList := New(Options{Timeout: 5 * time.Second, AllowPrivate: true, AllowedHosts: []string{".example.com"}})
	if _, err := allowList.Execute(t.Context(), request(srv.URL)); !errors.Is(err, errBlockedAddress) {
		t.Errorf("host outside the list: %v, want blocked", err)
	}
}

func TestCheckAddress(t *testing.T) {
	t.Parallel()

	for addr, ok := range map[string]bool{
		"8.8.8.8:443":           true,
		"[2001:4860::8888]:443": true,
		"127.0.0.1:80":          false,
		"10.1.2.3:80":           false,
		"192.168.0.1:80":        false,
		"169.254.169.254:80":    false,
		"100.64.0.1:80":         false,
		"0.0.0.0:80":            false,
		"[::1]:80":              false,
		"[fe80::1]:80":          false,
		"[::ffff:10.0.0.1]:80":  false,
		"224.0.0.1:80":          false,
	} {
		if err := checkAddress(addr); (err == nil) != ok {
			t.Errorf("checkAddress(%s) = %v, want allowed %v", addr, err, ok)
		}
	}
}
