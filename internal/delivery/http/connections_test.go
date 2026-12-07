package http_test

import (
	"testing"
	"time"

	httpdelivery "github.com/nils-witt/universal-go-api/internal/delivery/http"
	"github.com/nils-witt/universal-go-api/internal/domain"
)

type fakeConnections []domain.ServiceConnection

func (f fakeConnections) Connections() []domain.ServiceConnection { return f }

func TestConnections_None(t *testing.T) {
	t.Parallel()

	env := newEnv(t)
	if rec := getAs(env, "/api/v1/connections"); rec.Code != 200 || rec.Body.String() != `{"connections":[]}` {
		t.Errorf("connections = %d %s", rec.Code, rec.Body)
	}
}

func TestConnections(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	env := newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) {
		d.Connections = fakeConnections{
			{Service: domain.ServiceUnits, State: domain.ConnectionUp, Since: at, Version: "v2.0.0"},
			{Service: domain.ServicePDF, State: domain.ConnectionDown, Since: at, Error: "timed out"},
		}
	})

	want := `{"connections":[` +
		`{"service":"units","state":"connected","since":"2026-11-13T12:00:00.000Z","error":null,"version":"v2.0.0"},` +
		`{"service":"pdf","state":"disconnected","since":"2026-11-13T12:00:00.000Z","error":"timed out","version":null}]}`
	if rec := getAs(env, "/api/v1/connections"); rec.Code != 200 || rec.Body.String() != want {
		t.Errorf("connections = %d %s", rec.Code, rec.Body)
	}
}
