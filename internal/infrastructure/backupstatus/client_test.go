package backupstatus_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/backupstatus"
)

const token = "gbt-token"

func newClient(t *testing.T, h http.HandlerFunc) *backupstatus.Client {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		h(w, r)
	}))
	t.Cleanup(srv.Close)

	c, err := backupstatus.New(srv.URL+"/", token)
	if err != nil {
		t.Fatal(err)
	}

	return c
}

func TestNew_RejectsInsecureURLs(t *testing.T) {
	t.Parallel()

	for _, u := range []string{"http://backup.example.org", "ftp://backup.example.org", "https://"} {
		if _, err := backupstatus.New(u, token); err == nil {
			t.Errorf("New(%q) succeeded", u)
		}
	}

	if _, err := backupstatus.New("https://backup.example.org", ""); err == nil {
		t.Error("New without a token succeeded")
	}
}

func TestClient_Status(t *testing.T) {
	t.Parallel()
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/status" {
			http.NotFound(w, r)
			return
		}

		_, _ = io.WriteString(w, `[{"name":"db","kind":"backup","state":"incomplete","interval":"24h0m0s",`+
			`"last_start":"2026-11-10T02:00:00Z","last_end":"2026-11-10T02:01:00Z","next_run":"0001-01-01T00:00:00Z",`+
			`"targets":[{"server":"nas","bucket":"db","kind":"local","state":"ok"},`+
			`{"server":"offsite","bucket":"db","kind":"remote","state":"failed","error":"connection refused"}]}]`)
	})

	got, err := c.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 1 {
		t.Fatalf("jobs = %+v", got)
	}

	j := got[0]

	end := time.Date(2026, 11, 10, 2, 1, 0, 0, time.UTC)
	if j.Name != "db" || j.State != "incomplete" || j.Interval != "24h0m0s" || j.NextRun != nil ||
		j.LastEnd == nil || !j.LastEnd.Equal(end) || len(j.Targets) != 2 {
		t.Errorf("job = %+v", j)
	}

	if want := (domain.BackupTarget{Server: "offsite", Bucket: "db", Kind: "remote", State: "failed", Error: "connection refused"}); j.Targets[1] != want {
		t.Errorf("target = %+v, want %+v", j.Targets[1], want)
	}
}

func TestClient_StatusError(t *testing.T) {
	t.Parallel()
	c := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	})
	_, err := c.Status(t.Context())

	var se *backupstatus.StatusError
	if !errors.As(err, &se) || se.Status != http.StatusForbidden || se.Message != "forbidden" {
		t.Errorf("err = %v", err)
	}
}
