package http_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nilswitt.dev/tmd-kit/offlinepass"
	"nilswitt.dev/tmd-kit/oidcauth"
	"nilswitt.dev/tmd-kit/serverkey"

	httpdelivery "nilswitt.dev/tmd-api/internal/delivery/http"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/testutil"
)

const (
	pathInstances   = "/api/v1/instances"
	pathOfflinePass = "/auth/offline-pass" //nolint:gosec // G101: a path
	fieldKind       = "kind"
	kindCache       = "cache"
	fieldServerID   = "server_id"
	fieldAPIURL     = "api_url"
	fieldPublicKey  = "public_key"
	urlX            = "https://x.example"
	testServerID    = "0196f3a0-0000-7000-8000-00000000c0de"
)

func newKey(t *testing.T) (key *rsa.PrivateKey, public string) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	public, err = serverkey.PublicKeyPEM(key)
	if err != nil {
		t.Fatal(err)
	}

	return key, public
}

func newPassIssuer(t *testing.T) *offlinepass.Issuer {
	t.Helper()

	key, _ := newKey(t)

	issuer, err := offlinepass.NewIssuer(key, 0)
	if err != nil {
		t.Fatal(err)
	}

	return issuer
}

func TestInstancesEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	_, public := newKey(t)

	object := func(v map[string]any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}

		return string(b)
	}

	vehicle := map[string]any{
		fieldName: " ELW 1 ", fieldKind: kindCache, fieldAPIURL: "https://elw1.example/", "tiles_url": "https://tiles.elw1.example",
		fieldServerID: testServerID, fieldPublicKey: public,
	}
	e.json(false, http.MethodPost, pathInstances, object(vehicle), 403)

	for name, bad := range map[string]map[string]any{
		"no API URL":          {fieldName: "x", fieldKind: kindCache},
		"unknown kind":        {fieldName: "x", fieldKind: "boat", fieldAPIURL: urlX},
		"plain http":          {fieldName: "x", fieldKind: kindCache, fieldAPIURL: "http://x.example"},
		"ID without a key":    {fieldName: "x", fieldKind: kindCache, fieldAPIURL: urlX, fieldServerID: testServerID},
		"key without an ID":   {fieldName: "x", fieldKind: kindCache, fieldAPIURL: urlX, fieldPublicKey: public},
		"key that is no key":  {fieldName: "x", fieldKind: kindCache, fieldAPIURL: urlX, fieldServerID: testServerID, fieldPublicKey: "key"},
		"ID that is no UUID":  {fieldName: "x", fieldKind: kindCache, fieldAPIURL: urlX, fieldServerID: "elw", fieldPublicKey: public},
		"more than one key":   {fieldName: "x", fieldKind: kindCache, fieldAPIURL: urlX, fieldServerID: testServerID, fieldPublicKey: public + public},
		"blank name":          {fieldName: " ", fieldKind: kindCache, fieldAPIURL: urlX},
		"credentials in URLs": {fieldName: "x", fieldKind: kindCache, fieldAPIURL: "https://u:p@x.example"}, //nolint:gosec // G101: made up
	} {
		if rec := e.do(true, http.MethodPost, pathInstances, "application/json", strings.NewReader(object(bad))); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d: %s", name, rec.Code, rec.Body)
		}
	}

	created := e.json(true, http.MethodPost, pathInstances, object(vehicle), 201)
	if created[fieldName] != "ELW 1" || created[fieldAPIURL] != "https://elw1.example" || created["enabled"] != true {
		t.Errorf("created %v", created)
	}

	// The same server twice would make its requests ambiguous.
	vehicle[fieldName] = "ELW 2"
	e.json(true, http.MethodPost, pathInstances, object(vehicle), 409)

	e.json(true, http.MethodPost, pathInstances, `{"name":"Zentrale","kind":"cloud","api_url":"https://cloud.example"}`, 201)

	list := testutil.As[[]any](t, e.json(false, http.MethodGet, pathInstances, "", 200)["instances"])
	if len(list) != 2 || testutil.As[map[string]any](t, list[0])[fieldKind] != "cloud" {
		t.Errorf("listed %v, want the cloud first", list)
	}

	path := pathInstances + "/" + testutil.As[string](t, created["id"])
	e.json(false, http.MethodPatch, path, `{"enabled":false}`, 403)

	if got := e.json(true, http.MethodPatch, path, `{"enabled":false}`, 200); got["enabled"] != false || got[fieldPublicKey] == "" {
		t.Errorf("patched %v", got)
	}

	e.json(true, http.MethodPatch, path, `{"public_key":""}`, 400)
	expect(t, e.do(true, http.MethodDelete, path, "", nil), http.StatusNoContent)
	e.json(false, http.MethodGet, path, "", 404)
}

func TestInstanceStatus(t *testing.T) {
	t.Parallel()

	rec := newEnv(t).get("/api/instance", "")
	if want := `{"kind":"","server_id":"","epoch":"","position":0,"synced_at":null}`; rec.Code != 200 || rec.Body.String() != want {
		t.Errorf("without a role: got %d %s, want %s", rec.Code, rec.Body, want)
	}

	env := newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) {
		d.InstanceStatus = func(context.Context) (domain.InstanceStatus, error) {
			return domain.InstanceStatus{
				Kind: domain.InstanceCloud, ServerID: testServerID, Epoch: "e1", Position: 42, SyncedAt: storedAt,
			}, nil
		}
	})

	want := `{"kind":"cloud","server_id":"` + testServerID + `","epoch":"e1","position":42,"synced_at":"` + storedAtJSON + `"}`
	if rec := env.get("/api/instance", ""); rec.Code != 200 || rec.Body.String() != want {
		t.Errorf("got %d %s, want %s", rec.Code, rec.Body, want)
	}
}

func TestOfflinePass(t *testing.T) {
	t.Parallel()

	key, public := newKey(t)

	issuer, err := offlinepass.NewIssuer(key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	env := newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) { d.OfflinePass = issuer })

	post := func(headers ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, pathOfflinePass, nil)
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}

		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)

		return rec
	}

	rec := post("Authorization", "Bearer "+env.provider.Token(t, env.provider.Claims()))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}

	var got struct {
		Pass      string    `json:"pass"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}

	verifier, err := offlinepass.NewVerifier(offlinepass.Options{
		PublicKeyPEM: public, Refuse: func(context.Context, *oidcauth.Principal) (bool, error) { return false, nil },
	})
	if err != nil {
		t.Fatal(err)
	}

	p, err := verifier.Verify(t.Context(), got.Pass)
	if err != nil || p.Username != userJDoe || !p.ReadOnly || time.Until(got.ExpiresAt) > time.Hour {
		t.Errorf("the pass is for %+v until %s (%v)", p, got.ExpiresAt, err)
	}

	// Neither a pass, nor anything but a full sign-in, gets a pass.
	for name, tt := range map[string]struct {
		headers []string
		want    int
	}{
		"no sign-in":         {nil, http.StatusUnauthorized},
		"a pass":             {[]string{"Authorization", "Bearer " + got.Pass}, http.StatusUnauthorized},
		"read-only issuer":   {[]string{"Authorization", "Bearer " + env.readOnly.Token(t, env.readOnly.Claims())}, http.StatusForbidden},
		"client certificate": {[]string{proxyHeader, "CN=" + userJDoe}, http.StatusForbidden},
	} {
		if rec := post(tt.headers...); rec.Code != tt.want {
			t.Errorf("%s: got %d, want %d", name, rec.Code, tt.want)
		}
	}
}

func TestReplicaIsMountedOnlyWithARole(t *testing.T) {
	t.Parallel()

	const path = httpdelivery.ReplicaPath + "/status"

	if rec := newEnv(t).get(path, ""); rec.Code != http.StatusNotFound {
		t.Errorf("without a role: got %d", rec.Code)
	}

	var got string

	env := newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) {
		d.Replica = http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.URL.Path })
	})
	if rec := env.get(path, ""); rec.Code != http.StatusOK || got != "/status" {
		t.Errorf("got %d for path %q", rec.Code, got)
	}
}
