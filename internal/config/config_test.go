package config_test

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nilswitt.dev/tmd-kit/logging"
	"nilswitt.dev/tmd-kit/proxyauth"

	"nilswitt.dev/tmd-api/internal/config"
)

// Tests in this file use t.Setenv and therefore cannot run in parallel.

func clearEnv(t *testing.T) {
	t.Helper()

	for _, k := range []string{
		"HTTP_ADDR", "HTTP_REQUEST_TIMEOUT", "HTTP_TRANSFER_TIMEOUT", "HTTP_EXPORT_TIMEOUT", "HTTP_SHUTDOWN_TIMEOUT", "OIDC_DISCOVERY_TIMEOUT", "RATE_LIMIT_WRITES_PER_MINUTE", "RATE_LIMIT_EXPENSIVE_PER_MINUTE", "MAX_EVENT_STREAMS_PER_USER", "LOG_LEVEL", "LOG_FORMAT", "OIDC_ISSUER", "OIDC_CLIENT_ID", "OIDC_AUDIENCE",
		"OIDC_SCOPES", "OIDC_GROUPS_CLAIM", "OIDC_TRUSTED_ISSUERS", "OIDC_READONLY_ISSUERS", "CORS_ALLOWED_ORIGINS",
		"DATABASE_URL", "PROXY_AUTH_HEADER", "LDAP_URL", "LDAP_STARTTLS", "LDAP_TLS_INSECURE_SKIP_VERIFY", "LDAP_CA_CERT_FILE", "LDAP_BIND_DN",
		"LDAP_BIND_PASSWORD", "LDAP_BASE_DN", "LDAP_USER_FILTER", "LDAP_ID_ATTR",
		"LDAP_USERNAME_ATTR", "LDAP_SYNC_INTERVAL", "ADMIN_GROUP", "ADDRESS_URL", "ADDRESS_TOKEN",
		envRedisURL, "REDIS_KEY_PREFIX", "INSTANCE_ID", "LEASE_TTL", "SHUTDOWN_DRAIN_DELAY", "TRUSTED_PROXIES",
		envAMQPURL, "AMQP_LOGOUT_EXCHANGE", "AMQP_LOGOUT_QUEUE", "OIDC_LOGOUT_RETENTION",
		"UNITS_URL", "UNITS_TOKEN", "UNITS_ALLOW_HTTP", envDiscoverySecret, envServiceURL, "SERVICE_ANNOUNCE_INTERVAL",
		"SCREEN_LINK_MAX_DURATION", "INSTANCE_ROLE", "KEYS_DIR", "OFFLINE_PASS_TTL", "OIDC_CACHE_DIR", "CLOUD_URL", "CLOUD_SERVER_ID", "CLOUD_PUBLIC_KEY_FILE",
		"REPLICA_ALLOW_HTTP",
	} {
		t.Setenv(k, "")

		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
}

// setBackends sets the required database, Redis and LDAP variables.
func setBackends(t *testing.T) {
	t.Helper()
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/app")
	t.Setenv(envRedisURL, "redis://localhost:6379/0")
	t.Setenv("LDAP_URL", "ldap://ldap.example.com:389")
	t.Setenv("LDAP_BIND_DN", "cn=svc,ou=users,dc=ldap,dc=goauthentik,dc=io")
	t.Setenv("LDAP_BIND_PASSWORD", "secret")
	t.Setenv("LDAP_BASE_DN", "dc=ldap,dc=goauthentik,dc=io")
}

func TestLoad_Defaults(t *testing.T) {
	clearEnv(t)
	setBackends(t)
	t.Setenv("OIDC_ISSUER", "https://auth.example.com/application/o/app/")
	t.Setenv("OIDC_CLIENT_ID", "client")

	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}

	if cfg.HTTPAddr != ":8080" || cfg.Log.Level != slog.LevelInfo || cfg.Log.Format != logging.FormatJSON {
		t.Errorf("defaults: %+v", cfg)
	}

	if h := cfg.HTTP; h.RequestTimeout != 30*time.Second || h.TransferTimeout != 10*time.Minute ||
		h.ExportTimeout != 2*time.Minute || h.ShutdownTimeout != 15*time.Second || cfg.OIDC.DiscoveryTimeout != 15*time.Second {
		t.Errorf("http defaults: %+v", h)
	}

	if l := cfg.Limits; l.WritesPerMinute != 300 || l.ExpensivePerMinute != 30 || l.EventStreamsPerUser != 10 {
		t.Errorf("limit defaults: %+v", l)
	}

	if cfg.OIDC.Audience != "client" {
		t.Errorf("audience should default to client id, got %q", cfg.OIDC.Audience)
	}

	if !slices.Equal(cfg.OIDC.Scopes, []string{"openid", "profile", "email", "offline_access"}) || cfg.OIDC.GroupsClaim != "groups" ||
		cfg.OIDC.TrustedIssuers != nil || cfg.OIDC.ReadOnlyIssuers != nil {
		t.Errorf("oidc defaults: %+v", cfg.OIDC)
	}

	if cfg.Authz.AdminGroup != "" {
		t.Errorf("admin group should default to empty, got %q", cfg.Authz.AdminGroup)
	}

	if len(cfg.CORS.AllowedOrigins) != 0 {
		t.Errorf("cors: %v", cfg.CORS.AllowedOrigins)
	}

	if cfg.MCP.Enabled {
		t.Error("MCP must be disabled by default")
	}

	if cfg.ProxyAuth.Header != "" {
		t.Errorf("proxy auth must be disabled by default, got %q", cfg.ProxyAuth.Header)
	}

	l := cfg.LDAP
	if l.SyncInterval != 15*time.Minute || l.IDAttr != "entryUUID" || l.UsernameAttr != "cn" ||
		l.UserFilter != "(objectClass=user)" || l.StartTLS || l.TLSInsecureSkipVerify || l.CACertFile != "" {
		t.Errorf("ldap defaults: %+v", l)
	}
}

func TestLoad_BackendsRequired(t *testing.T) {
	for _, missing := range []string{"DATABASE_URL", envRedisURL, "LDAP_URL", "LDAP_BIND_DN", "LDAP_BIND_PASSWORD", "LDAP_BASE_DN"} {
		t.Run(missing, func(t *testing.T) {
			clearEnv(t)
			setBackends(t)
			t.Setenv("OIDC_ISSUER", "https://auth.example.com/")
			t.Setenv("OIDC_CLIENT_ID", "client")
			t.Setenv(missing, "")

			if _, err := config.Load(""); err == nil {
				t.Fatalf("expected error without %s", missing)
			}
		})
	}
}

func TestLoad_InvalidSyncInterval(t *testing.T) {
	clearEnv(t)
	setBackends(t)
	t.Setenv("OIDC_ISSUER", "https://auth.example.com/")
	t.Setenv("OIDC_CLIENT_ID", "client")
	t.Setenv("LDAP_SYNC_INTERVAL", "0s")

	if _, err := config.Load(""); err == nil {
		t.Fatal("expected error for zero sync interval")
	}
}

func TestLoad_LDAPInsecureSkipVerify(t *testing.T) {
	clearEnv(t)
	setBackends(t)
	t.Setenv("OIDC_ISSUER", "https://auth.example.com/")
	t.Setenv("OIDC_CLIENT_ID", "client")
	t.Setenv("LDAP_TLS_INSECURE_SKIP_VERIFY", "true")

	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}

	if !cfg.LDAP.TLSInsecureSkipVerify {
		t.Error("expected TLSInsecureSkipVerify to be true")
	}
}

//nolint:paralleltest // clearEnv changes the process environment with t.Setenv.
func TestLoad_Required(t *testing.T) {
	clearEnv(t)

	if _, err := config.Load(""); err == nil {
		t.Fatal("expected error for missing OIDC_ISSUER/OIDC_CLIENT_ID")
	}
}

func TestLoad_EnvFileAndOverrides(t *testing.T) {
	clearEnv(t)
	setBackends(t)
	file := filepath.Join(t.TempDir(), ".env")

	content := "OIDC_ISSUER=https://file.example.com/\nOIDC_CLIENT_ID=from-file\n" +
		"CORS_ALLOWED_ORIGINS=http://localhost:5173,https://app.example.com\nLOG_LEVEL=debug\nLOG_FORMAT=text\n" +
		"PROXY_AUTH_HEADER=X-SSL-Client-CN\nTRUSTED_PROXIES=10.0.0.1\nLDAP_SYNC_INTERVAL=2m\n"
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("OIDC_CLIENT_ID", "from-env")

	cfg, err := config.Load(file)
	if err != nil {
		t.Fatal(err)
	}

	if cfg.OIDC.Issuer != "https://file.example.com/" || cfg.OIDC.ClientID != "from-env" {
		t.Errorf("oidc: %+v", cfg.OIDC)
	}

	if !slices.Equal(cfg.CORS.AllowedOrigins, []string{"http://localhost:5173", "https://app.example.com"}) {
		t.Errorf("cors: %v", cfg.CORS.AllowedOrigins)
	}

	if cfg.Log.Level != slog.LevelDebug || cfg.Log.Format != logging.FormatText {
		t.Errorf("log: %+v", cfg.Log)
	}

	if cfg.ProxyAuth.Header != "X-SSL-Client-CN" || cfg.LDAP.SyncInterval != 2*time.Minute {
		t.Errorf("proxy/ldap: %q %v", cfg.ProxyAuth.Header, cfg.LDAP.SyncInterval)
	}
}

func TestLoad_CORSOriginsAreTrimmed(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{" http://localhost:5173 , https://app.example.com\t", []string{"http://localhost:5173", "https://app.example.com"}},
		{"https://a.example.com,, ,https://b.example.com,", []string{"https://a.example.com", "https://b.example.com"}},
		{"  ", nil},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			clearEnv(t)
			setBackends(t)
			t.Setenv("OIDC_ISSUER", "https://auth.example.com/")
			t.Setenv("OIDC_CLIENT_ID", "client")
			t.Setenv("CORS_ALLOWED_ORIGINS", tc.in)

			cfg, err := config.Load("")
			if err != nil {
				t.Fatal(err)
			}

			if !slices.Equal(cfg.CORS.AllowedOrigins, tc.want) {
				t.Errorf("origins = %q, want %q", cfg.CORS.AllowedOrigins, tc.want)
			}
		})
	}
}

func TestLoad_ExtraIssuers(t *testing.T) {
	clearEnv(t)
	setBackends(t)
	t.Setenv("OIDC_ISSUER", "https://auth.example.com/application/o/api/")
	t.Setenv("OIDC_CLIENT_ID", "client")
	t.Setenv("OIDC_TRUSTED_ISSUERS", " https://auth.example.com/application/o/a/ ,,https://auth.example.com/application/o/b/")
	t.Setenv("OIDC_READONLY_ISSUERS", "https://auth.example.com/application/o/c/, ")

	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}

	opts := cfg.OIDC.Options()

	wantTrusted := []string{"https://auth.example.com/application/o/a/", "https://auth.example.com/application/o/b/"}
	if !slices.Equal(opts.TrustedIssuers, wantTrusted) {
		t.Errorf("trusted issuers = %q, want %q", opts.TrustedIssuers, wantTrusted)
	}

	if !slices.Equal(opts.ReadOnlyIssuers, []string{"https://auth.example.com/application/o/c/"}) {
		t.Errorf("read-only issuers = %q", opts.ReadOnlyIssuers)
	}

	if opts.Issuer != "https://auth.example.com/application/o/api/" || opts.Audience != "client" || opts.ClientID != "client" {
		t.Errorf("options: %+v", opts)
	}
}

func TestLoad_MissingEnvFileIsOK(t *testing.T) {
	clearEnv(t)
	setBackends(t)
	t.Setenv("OIDC_ISSUER", "https://auth.example.com/")
	t.Setenv("OIDC_CLIENT_ID", "client")

	if _, err := config.Load(filepath.Join(t.TempDir(), "missing.env")); err != nil {
		t.Fatal(err)
	}
}

// The SPA calls address-serv itself now; a leftover setting from an older
// release is ignored (main warns about it) rather than refusing to start.
func TestLoad_IgnoresRetiredAddressSettings(t *testing.T) {
	clearEnv(t)
	setBackends(t)
	t.Setenv("OIDC_ISSUER", "https://auth.example.com/")
	t.Setenv("OIDC_CLIENT_ID", "client")
	t.Setenv("ADDRESS_URL", "https://address.example.org")

	if _, err := config.Load(""); err != nil {
		t.Fatalf("Load() with only the retired ADDRESS_URL: %v", err)
	}
}

func TestLoad_ClusterDefaults(t *testing.T) {
	clearEnv(t)
	setBackends(t)
	t.Setenv("OIDC_ISSUER", "https://auth.example.com/")
	t.Setenv("OIDC_CLIENT_ID", "client")

	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}

	c := cfg.Cluster
	if c.KeyPrefix != "tmd-api:" || c.LeaseTTL != 15*time.Second || c.DrainDelay != 5*time.Second || c.InstanceID == "" {
		t.Errorf("cluster defaults: %+v", c)
	}

	if len(cfg.ProxyAuth.TrustedProxies) != 0 {
		t.Errorf("trusted proxies: %v", cfg.ProxyAuth.TrustedProxies)
	}
}

func TestLoad_Cluster(t *testing.T) {
	clearEnv(t)
	setBackends(t)
	t.Setenv("OIDC_ISSUER", "https://auth.example.com/")
	t.Setenv("OIDC_CLIENT_ID", "client")
	t.Setenv("INSTANCE_ID", " api-1 ")
	t.Setenv("LEASE_TTL", "30s")
	t.Setenv("TRUSTED_PROXIES", " 10.0.0.0/8, ,172.16.0.1")

	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}

	if cfg.Cluster.InstanceID != "api-1" || cfg.Cluster.LeaseTTL != 30*time.Second {
		t.Errorf("cluster: %+v", cfg.Cluster)
	}

	if !slices.Equal(cfg.ProxyAuth.TrustedProxies.Strings(), []string{"10.0.0.0/8", "172.16.0.1/32"}) {
		t.Errorf("trusted proxies: %v", cfg.ProxyAuth.TrustedProxies)
	}
}

func TestLoad_ClusterInvalid(t *testing.T) {
	for name, kv := range map[string][2]string{
		"redis scheme": {envRedisURL, "http://localhost:6379"},
		"lease ttl":    {"LEASE_TTL", "1s"},
		"drain delay":  {"SHUTDOWN_DRAIN_DELAY", "-1s"},
	} {
		t.Run(name, func(t *testing.T) {
			clearEnv(t)
			setBackends(t)
			t.Setenv("OIDC_ISSUER", "https://auth.example.com/")
			t.Setenv("OIDC_CLIENT_ID", "client")
			t.Setenv(kv[0], kv[1])

			if _, err := config.Load(""); err == nil {
				t.Fatalf("%s=%s accepted", kv[0], kv[1])
			}
		})
	}
}

func TestLoad_ProxyAuthNeedsTrustedProxies(t *testing.T) {
	clearEnv(t)
	setBackends(t)
	t.Setenv("OIDC_ISSUER", "https://idp.example.com/")
	t.Setenv("OIDC_CLIENT_ID", "spa")
	t.Setenv("PROXY_AUTH_HEADER", "X-SSL-Client-CN")

	if _, err := config.Load(""); err == nil {
		t.Fatal("expected error for PROXY_AUTH_HEADER without TRUSTED_PROXIES")
	}

	t.Setenv("TRUSTED_PROXIES", "10.0.0.1")

	if _, err := config.Load(""); err != nil {
		t.Fatal(err)
	}
}

func TestLoad_HTTPTimeoutsMustBePositive(t *testing.T) {
	for _, k := range []string{
		"HTTP_REQUEST_TIMEOUT", "HTTP_TRANSFER_TIMEOUT", "HTTP_EXPORT_TIMEOUT", "HTTP_SHUTDOWN_TIMEOUT", "OIDC_DISCOVERY_TIMEOUT",
	} {
		t.Run(k, func(t *testing.T) {
			clearEnv(t)
			setBackends(t)
			t.Setenv("OIDC_ISSUER", "https://idp.example.com/")
			t.Setenv("OIDC_CLIENT_ID", "spa")
			t.Setenv(k, "0s")

			if _, err := config.Load(""); err == nil {
				t.Fatalf("expected error for %s=0s", k)
			}
		})
	}
}

func TestLoad_NegativeLimits(t *testing.T) {
	clearEnv(t)
	setBackends(t)
	t.Setenv("OIDC_ISSUER", "https://idp.example.com/")
	t.Setenv("OIDC_CLIENT_ID", "spa")
	t.Setenv("RATE_LIMIT_WRITES_PER_MINUTE", "-1")

	if _, err := config.Load(""); err == nil {
		t.Fatal("expected error for a negative limit")
	}
}

func TestLoad_Logout(t *testing.T) {
	clearEnv(t)
	setBackends(t)
	t.Setenv("OIDC_ISSUER", "https://auth.example.com/")
	t.Setenv("OIDC_CLIENT_ID", "client")

	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}

	if l := cfg.Logout; l.AMQPURL != "" || l.Exchange != "oidc.logout" || l.Queue != "oidc.logout.api" || l.Retention != 24*time.Hour {
		t.Errorf("logout defaults: %+v", l)
	}

	t.Setenv(envAMQPURL, " amqp://guest:guest@rabbitmq:5672/ ")

	if cfg, err = config.Load(""); err != nil || cfg.Logout.AMQPURL != "amqp://guest:guest@rabbitmq:5672/" { //nolint:gosec // G101: RabbitMQ's well-known default login, a fixture
		t.Errorf("AMQP_URL = %q, %v", cfg.Logout.AMQPURL, err)
	}

	for name, env := range map[string][2]string{
		"other scheme":   {envAMQPURL, "http://rabbitmq"},
		"empty queue":    {"AMQP_LOGOUT_QUEUE", " "},
		"empty exchange": {"AMQP_LOGOUT_EXCHANGE", " "},
		"zero retention": {"OIDC_LOGOUT_RETENTION", "0s"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(env[0], env[1])

			if _, err := config.Load(""); err == nil {
				t.Errorf("%s=%q accepted", env[0], env[1])
			}
		})
	}
}

func TestLoad_Discovery(t *testing.T) {
	secret := strings.Repeat("s", 32)
	broker := "amqp://guest:guest@rabbitmq:5672/" //nolint:gosec // G101: RabbitMQ's well-known default login, a fixture

	tests := []struct {
		name     string
		env      map[string]string
		wantErr  bool
		discover bool
	}{
		{"off", nil, false, false},
		{"finds the units server", map[string]string{envDiscoverySecret: secret, envServiceURL: apiServiceURL, envAMQPURL: broker}, false, true},
		{"static units server wins", map[string]string{
			envDiscoverySecret: secret, envServiceURL: apiServiceURL, envAMQPURL: broker,
			"UNITS_URL": "http://units:8080", "UNITS_TOKEN": "t",
		}, false, false},
		{"no broker", map[string]string{envDiscoverySecret: secret, envServiceURL: apiServiceURL}, false, false},
		{"short secret", map[string]string{envDiscoverySecret: "short", envServiceURL: apiServiceURL}, true, false},
		{"no URL", map[string]string{envDiscoverySecret: secret}, true, false},
		{"bad URL", map[string]string{envDiscoverySecret: secret, envServiceURL: "api:8080"}, true, false},
		{"short interval", map[string]string{"SERVICE_ANNOUNCE_INTERVAL": "10ms"}, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			setBackends(t)
			t.Setenv("OIDC_ISSUER", "https://auth.example.com/")
			t.Setenv("OIDC_CLIENT_ID", "client")

			for k, v := range tc.env {
				t.Setenv(k, v)
			}

			cfg, err := config.Load("")
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error %t", err, tc.wantErr)
			}

			if err == nil && cfg.Units.Discover != tc.discover {
				t.Errorf("Units.Discover = %t, want %t", cfg.Units.Discover, tc.discover)
			}
		})
	}
}

func TestLoad_ProxyAuthMatch(t *testing.T) {
	for value, want := range map[string]proxyauth.Match{
		"": proxyauth.MatchUsername, "username": proxyauth.MatchUsername, "Email": proxyauth.MatchEmail, "mail": "",
	} {
		t.Run(value, func(t *testing.T) {
			clearEnv(t)
			setBackends(t)
			t.Setenv("OIDC_ISSUER", "https://idp.example.com/")
			t.Setenv("OIDC_CLIENT_ID", "spa")
			t.Setenv("PROXY_AUTH_MATCH", value)

			cfg, err := config.Load("")
			if (err != nil) != (want == "") {
				t.Fatalf("Load: %v", err)
			}

			if cfg.ProxyAuth.Match != want {
				t.Errorf("Match = %q, want %q", cfg.ProxyAuth.Match, want)
			}
		})
	}
}
