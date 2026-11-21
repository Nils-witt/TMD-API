package http_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// failingDialer reaches no IMAP server.
type failingDialer struct{}

func (failingDialer) Dial(context.Context, usecase.ImapConfig) (usecase.ImapConn, error) {
	return nil, errors.New("connection refused")
}

func TestImapAccountEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	const body = `{"name":"Leitstelle","host":"IMAP.example.org","username":"ls","password":"geheim"}`
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/imap-accounts", body, 403), "imap.manage")
	e.json(false, http.MethodGet, "/api/v1/function-email-addresses", "", 403)
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/imap-accounts", `{"name":"x","host":"imap://h","username":"u"}`, 400), "host")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/imap-accounts", `{"name":"x","host":"h","username":"u","tls_mode":"ssl"}`, 400), "tls_mode")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/imap-accounts", `{"name":"x","host":"h","username":"u","poll_interval":1}`, 400), "poll_interval")

	a := e.json(true, http.MethodPost, "/api/v1/imap-accounts", body, 201)
	id, _ := a["id"].(string)
	state, _ := a["state"].(map[string]any)
	if a["host"] != "imap.example.org" || a["port"] != float64(993) || a["tls_mode"] != "tls" || a["folder"] != "INBOX" ||
		a["poll_interval"] != float64(60) || a["password_set"] != true || a["password"] != nil || a["enabled"] != false ||
		state["connected"] != false || state["baseline_at"] == nil {
		t.Fatalf("created %v", a)
	}
	e.json(true, http.MethodPost, "/api/v1/imap-accounts", body, 409)

	p := e.json(true, http.MethodPatch, "/api/v1/imap-accounts/"+id, `{"enabled":true,"tls_mode":"starttls","port":143}`, 200)
	if p["enabled"] != true || p["tls_mode"] != "starttls" || p["port"] != float64(143) {
		t.Fatalf("patched %v", p)
	}
	e.json(true, http.MethodPut, "/api/v1/imap-accounts/"+id+"/password", `{"password":""}`, 400)
	e.json(true, http.MethodPut, "/api/v1/imap-accounts/"+id+"/password", `{"password":"neu"}`, 200)
	test := e.json(true, http.MethodPost, "/api/v1/imap-accounts/"+id+"/test", "", 200)
	if test["ok"] != false || test["error"] != "connection refused" {
		t.Fatalf("test %v", test)
	}
	if list := e.json(true, http.MethodGet, "/api/v1/imap-accounts", "", 200); len(list["imap_accounts"].([]any)) != 1 {
		t.Fatalf("list %v", list)
	}
	emails := e.json(true, http.MethodGet, "/api/v1/imap-accounts/"+id+"/emails?status=failed", "", 200)
	if items, _ := emails["emails"].([]any); len(items) != 0 {
		t.Fatalf("emails %v", emails)
	}
	e.json(true, http.MethodGet, "/api/v1/imap-accounts/"+id+"/emails?status=nope", "", 400)
	e.json(true, http.MethodPost, "/api/v1/imap-accounts/"+id+"/emails/"+missingID+"/retry", "", 404)

	if fns := e.json(true, http.MethodGet, "/api/v1/function-email-addresses/functions", "", 200); fns["functions"] == nil {
		t.Fatalf("functions %v", fns)
	}
	// Addresses need an existing function.
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/function-email-addresses",
		`{"function":"`+missingID+`","address":"elw1@example.org"}`, 422), "function")
	e.json(true, http.MethodPost, "/api/v1/function-email-addresses", `{"function":"`+missingID+`","address":"not an address"}`, 400)

	e.json(true, http.MethodDelete, "/api/v1/imap-accounts/"+id, "", 204)
	e.json(true, http.MethodGet, "/api/v1/imap-accounts/"+id, "", 404)
}
