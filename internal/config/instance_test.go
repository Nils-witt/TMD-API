package config_test

import (
	"testing"

	"nilswitt.dev/tmd-api/internal/config"
)

// These tests use t.Setenv and therefore cannot run in parallel.

func TestLoad_InstanceRole(t *testing.T) { //nolint:paralleltest // uses t.Setenv
	for _, tt := range []struct {
		role, keysDir, ttl string
		wantErr            bool
	}{
		{role: ""},
		{role: " cloud "},
		{role: "boat", wantErr: true},
		{role: "cloud", keysDir: " ", wantErr: true},
		{role: "cloud", ttl: "0s", wantErr: true},
	} {
		clearEnv(t)
		setBackends(t)
		t.Setenv("OIDC_ISSUER", "https://auth.example.com/application/o/app/")
		t.Setenv("OIDC_CLIENT_ID", "client")
		t.Setenv("INSTANCE_ROLE", tt.role)

		if tt.keysDir != "" {
			t.Setenv("KEYS_DIR", tt.keysDir)
		}

		if tt.ttl != "" {
			t.Setenv("OFFLINE_PASS_TTL", tt.ttl)
		}

		cfg, err := config.Load("")
		if (err != nil) != tt.wantErr {
			t.Errorf("%+v: %v", tt, err)
		}

		if err == nil && tt.role != "" && cfg.Instance.Role != config.RoleCloud {
			t.Errorf("%+v: role %q", tt, cfg.Instance.Role)
		}
	}
}
