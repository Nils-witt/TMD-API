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
		{role: "", keysDir: " ", wantErr: true},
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

// TestLoad_Cache starts without LDAP and Redis, which a vehicle has not.
func TestLoad_Cache(t *testing.T) { //nolint:paralleltest // uses t.Setenv
	for _, missing := range []string{"", "CLOUD_URL", "CLOUD_SERVER_ID", "CLOUD_PUBLIC_KEY_FILE"} {
		clearEnv(t)
		t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/app")
		t.Setenv("OIDC_ISSUER", "https://auth.example.com/application/o/app/")
		t.Setenv("OIDC_CLIENT_ID", "client")
		t.Setenv("INSTANCE_ROLE", "cache")
		t.Setenv("KEYS_DIR", "/data/keys")
		t.Setenv("CLOUD_URL", "https://api.example.com/")
		t.Setenv("CLOUD_SERVER_ID", "0196F3A0-0000-7000-8000-00000000C0DE")
		t.Setenv("CLOUD_PUBLIC_KEY_FILE", "/etc/cloud.pub")

		if missing != "" {
			t.Setenv(missing, " ")
		}

		cfg, err := config.Load("")
		if (err != nil) != (missing != "") {
			t.Errorf("without %q: %v", missing, err)
		}

		if err != nil {
			continue
		}

		if c := cfg.Instance.Cloud; c.URL != "https://api.example.com" || c.ServerID != "0196f3a0-0000-7000-8000-00000000c0de" ||
			cfg.OIDC.CacheDir != "/data/keys/oidc" {
			t.Errorf("loaded %+v, OIDC cache %q", c, cfg.OIDC.CacheDir)
		}
	}
}

func TestLoad_LogoutRetention(t *testing.T) {
	for _, tt := range []struct {
		name, retention, role, passTTL string
		wantErr                        bool
	}{
		{"default", "", "", "", false},
		{"forgets before tokens expire", "24h", "", "", true},
		{"passes unused", "48h", "", "72h", false},
		{"forgets before passes expire", "48h", string(config.RoleCloud), "72h", true},
		{"outlasts passes", "73h", string(config.RoleCloud), "72h", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearEnv(t)
			setBackends(t)
			t.Setenv("OIDC_ISSUER", "https://auth.example.com/")
			t.Setenv("OIDC_CLIENT_ID", "client")
			t.Setenv("KEYS_DIR", "/data/keys")
			t.Setenv("OIDC_LOGOUT_RETENTION", tt.retention)
			t.Setenv("INSTANCE_ROLE", tt.role)
			t.Setenv("OFFLINE_PASS_TTL", tt.passTTL)

			if _, err := config.Load(""); (err != nil) != tt.wantErr {
				t.Errorf("Load() = %v, want error %t", err, tt.wantErr)
			}
		})
	}
}
