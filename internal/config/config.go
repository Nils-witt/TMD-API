// Package config loads application configuration from environment variables
// and an optional .env file.
package config

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/joho/godotenv"
)

// Config is the application configuration.
type Config struct {
	HTTPAddr string `env:"HTTP_ADDR" envDefault:":8080"`
	HTTP     HTTP
	Limits   Limits
	// MetricsAddr is the internal address serving /metrics (Prometheus) and
	// /debug/pprof/. Empty disables them. It must not be publicly reachable.
	MetricsAddr string     `env:"METRICS_ADDR"`
	LogLevel    slog.Level `env:"LOG_LEVEL" envDefault:"info"`
	OIDC        OIDC
	CORS        CORS
	Database    Database
	LDAP        LDAP
	ProxyAuth   ProxyAuth
	Authz       Authz
	Blobs       Blobs
	Address     Address
	Tiles       Tiles
	Units       Units
	Reports     Reports
	Cluster     Cluster
	MCP         MCP
	Secrets     Secrets
	// TrustedProxies are the addresses or CIDRs of the reverse proxies (load
	// balancers) whose X-Forwarded-For is trusted for the client address.
	// Empty trusts none.
	TrustedProxies []string `env:"TRUSTED_PROXIES" envSeparator:","`
}

// Limits configures the per-caller limits of each instance. Callers are the
// authenticated principal (or the client address). Zero disables a limit.
type Limits struct {
	// WritesPerMinute limits requests changing state (bursts of a fifth).
	WritesPerMinute int `env:"RATE_LIMIT_WRITES_PER_MINUTE" envDefault:"300"`
	// ExpensivePerMinute additionally limits uploads, PDF exports and
	// downloads, and the mission search (bursts of a third).
	ExpensivePerMinute int `env:"RATE_LIMIT_EXPENSIVE_PER_MINUTE" envDefault:"30"`
	// EventStreamsPerUser caps the open /api/v1/events streams per principal.
	EventStreamsPerUser int `env:"MAX_EVENT_STREAMS_PER_USER" envDefault:"10"`
}

// HTTP configures the deadlines of the HTTP routes, counted from when a
// request's handler starts: reading the body and writing the response must
// finish within them.
type HTTP struct {
	// RequestTimeout bounds the JSON routes.
	RequestTimeout time.Duration `env:"HTTP_REQUEST_TIMEOUT" envDefault:"30s"`
	// TransferTimeout bounds the routes uploading or downloading files (log
	// entries with files, log file contents, signed reports, report PDFs).
	TransferTimeout time.Duration `env:"HTTP_TRANSFER_TIMEOUT" envDefault:"10m"`
	// ExportTimeout bounds the routes rendering a PDF with Gotenberg.
	ExportTimeout time.Duration `env:"HTTP_EXPORT_TIMEOUT" envDefault:"2m"`
	// ShutdownTimeout bounds the graceful shutdown of the HTTP server after
	// draining.
	ShutdownTimeout time.Duration `env:"HTTP_SHUTDOWN_TIMEOUT" envDefault:"15s"`
}

// Cluster configures how instances of the API running side by side, on the
// same database, coordinate through Redis.
type Cluster struct {
	// RedisURL is redis://[user:pass@]host:port[/db] or rediss://… for TLS.
	RedisURL string `env:"REDIS_URL,required,notEmpty"`
	// KeyPrefix starts every Redis key, so clusters can share a server.
	KeyPrefix string `env:"REDIS_KEY_PREFIX" envDefault:"universalgoapi:"`
	// InstanceID names this instance in the cluster. Defaults to the host
	// name and a random suffix.
	InstanceID string `env:"INSTANCE_ID"`
	// LeaseTTL is how long a lease of a cluster job (workflow engine, LDAP
	// sync) outlives an instance that stopped renewing it: the time until
	// another instance takes the job over.
	LeaseTTL time.Duration `env:"LEASE_TTL" envDefault:"15s"`
	// DrainDelay is how long a stopping instance answers /api/ready with 503
	// while still serving, so load balancers stop sending it requests.
	DrainDelay time.Duration `env:"SHUTDOWN_DRAIN_DELAY" envDefault:"5s"`
}

// Reports configures printing missions and mission reports.
type Reports struct {
	// GotenbergURL is the Gotenberg server (http(s)://host[:port]) whose
	// Chromium converts mission exports to PDF. Empty disables printing and
	// making reports (503).
	GotenbergURL string `env:"GOTENBERG_URL"`
	// TimeZone is the IANA time zone report times are shown in.
	TimeZone string `env:"REPORT_TIME_ZONE" envDefault:"Europe/Berlin"`
	// Location is TimeZone, loaded.
	Location *time.Location `env:"-"`
}

// Address configures the address directory (address-serv) that suggests
// streets, house numbers, cities and districts while an address is typed in.
// Both empty disables the suggestions.
type Address struct {
	// URL is https://host[:port]; plain http only for loopback hosts.
	URL string `env:"ADDRESS_URL"`
	// Token is the bearer token (an asv_… API token) for URL. It is never
	// sent to the browser.
	Token string `env:"ADDRESS_TOKEN"`
}

// Tiles configures the tileserve-go tile server whose maps the map widgets
// offer as overlays, proxied by /api/v1/overlays. Both empty disables the
// overlays.
type Tiles struct {
	// URL is https://host[:port]; plain http only for loopback hosts.
	URL string `env:"TILESERVER_URL"`
	// Token is the tile server's API token for URL. It is never sent to the
	// browser.
	Token string `env:"TILESERVER_TOKEN"`
}

// Units configures the go-unit-mangement server whose units' FMS statuses
// the API follows over its event stream and serves at /api/v1/units. Both
// empty disables it.
type Units struct {
	// URL is https://host[:port]; plain http only for loopback hosts.
	URL string `env:"UNITS_URL"`
	// Token is an API token of the units server (issued on its Users page).
	// It is never sent to the browser.
	Token string `env:"UNITS_TOKEN"`
}

// MCP configures the Model Context Protocol endpoint POST /api/v1/mcp,
// which offers read-only tools to AI clients. It authenticates like the API.
type MCP struct {
	Enabled bool `env:"MCP_ENABLED" envDefault:"false"`
}

// Secrets configures the encryption of the secrets kept in the database,
// such as the passwords of IMAP accounts.
type Secrets struct {
	// EncryptionKey is SECRET_ENCRYPTION_KEY, 32 bytes in standard base64
	// (e.g. openssl rand -base64 32). Empty disables storing secrets; the
	// server refuses to start if secrets are stored and the key is missing
	// or another.
	EncryptionKey []byte `env:"-"`
	// RawEncryptionKey is the variable as given.
	RawEncryptionKey string `env:"SECRET_ENCRYPTION_KEY"`
}

// secretKeySize is the size of SECRET_ENCRYPTION_KEY (AES-256).
const secretKeySize = 32

// Blobs configures the storage of log file contents.
type Blobs struct {
	// Dir is the directory holding the content-addressed blobs. It is
	// created if missing.
	Dir string `env:"BLOB_DIR" envDefault:"./data/blobs"`
	// MaxUploadBytes limits the request body when creating a log entry or sending a
	// message with files (all files together).
	MaxUploadBytes int64 `env:"MAX_UPLOAD_BYTES" envDefault:"52428800"`
}

// Authz configures authorization.
type Authz struct {
	// AdminGroup is the group name (as in Principal.Groups) whose members
	// manage the user functions and grant permissions, hold every personal
	// permission and may work as the All permissions function. Empty denies
	// that to everyone.
	AdminGroup string `env:"ADMIN_GROUP"`
	// SessionIdleTimeout ends a session (a user working as a user function)
	// not used for that long; an open event stream keeps it in use.
	SessionIdleTimeout time.Duration `env:"SESSION_IDLE_TIMEOUT" envDefault:"30m"`
}

// Database configures the PostgreSQL connection.
type Database struct {
	// URL is a pgx connection string, e.g.
	// postgres://user:pass@localhost:5432/app?sslmode=disable
	URL string `env:"DATABASE_URL,required,notEmpty"`
}

// LDAP configures the user directory (e.g. the Authentik LDAP outpost).
type LDAP struct {
	// URL is ldap://host:389 or ldaps://host:636.
	URL      string `env:"LDAP_URL,required,notEmpty"`
	StartTLS bool   `env:"LDAP_STARTTLS"`
	// TLSInsecureSkipVerify disables verification of the server certificate
	// (ldaps:// and StartTLS). Only for self-signed/untrusted test setups.
	TLSInsecureSkipVerify bool `env:"LDAP_TLS_INSECURE_SKIP_VERIFY"`
	// CACertFile is a PEM file with extra CA certificates trusted for the
	// LDAP server certificate (e.g. a private CA).
	CACertFile   string `env:"LDAP_CA_CERT_FILE"`
	BindDN       string `env:"LDAP_BIND_DN,required,notEmpty"`
	BindPassword string `env:"LDAP_BIND_PASSWORD,required,notEmpty"`
	BaseDN       string `env:"LDAP_BASE_DN,required,notEmpty"`
	UserFilter   string `env:"LDAP_USER_FILTER" envDefault:"(objectClass=user)"`
	IDAttr       string `env:"LDAP_ID_ATTR" envDefault:"entryUUID"`
	UsernameAttr string `env:"LDAP_USERNAME_ATTR" envDefault:"cn"`
	// SyncInterval is how often known users are refreshed from LDAP.
	SyncInterval time.Duration `env:"LDAP_SYNC_INTERVAL" envDefault:"15m"`
}

// ProxyAuth configures authentication via a header set by a reverse proxy.
type ProxyAuth struct {
	// Header carries the client certificate subject DN (e.g. nginx
	// $ssl_client_s_dn). Empty disables proxy authentication. The header is
	// only accepted from TRUSTED_PROXIES, which must be set with it; the proxy
	// must still strip any client-supplied value of this header.
	Header string `env:"PROXY_AUTH_HEADER"`
}

// OIDC configures access token validation against the OpenID provider.
type OIDC struct {
	// Issuer is the provider's issuer URL, e.g.
	// https://auth.example.com/application/o/my-app/
	Issuer   string `env:"OIDC_ISSUER,required,notEmpty"`
	ClientID string `env:"OIDC_CLIENT_ID,required,notEmpty"`
	// Audience the access token must contain. Defaults to ClientID.
	Audience    string   `env:"OIDC_AUDIENCE"`
	Scopes      []string `env:"OIDC_SCOPES" envSeparator:" " envDefault:"openid profile email"`
	GroupsClaim string   `env:"OIDC_GROUPS_CLAIM" envDefault:"groups"`
	// DiscoveryTimeout bounds fetching the provider's discovery document at
	// startup.
	DiscoveryTimeout time.Duration `env:"OIDC_DISCOVERY_TIMEOUT" envDefault:"15s"`
}

// CORS configures cross-origin access for the SPA.
type CORS struct {
	// AllowedOrigins is a comma-separated list. Whitespace around entries is
	// trimmed and empty entries are dropped.
	AllowedOrigins []string `env:"CORS_ALLOWED_ORIGINS" envSeparator:","`
}

// Load reads configuration. Values from envFile (if it exists) are loaded
// first; real environment variables take precedence.
func Load(envFile string) (Config, error) {
	if envFile != "" {
		if err := godotenv.Load(envFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Config{}, fmt.Errorf("loading %s: %w", envFile, err)
		}
	}

	cfg, err := env.ParseAs[Config]()
	if err != nil {
		return Config{}, fmt.Errorf("parsing environment: %w", err)
	}
	cfg.CORS.AllowedOrigins = trimList(cfg.CORS.AllowedOrigins)
	cfg.Address.URL = strings.TrimSpace(cfg.Address.URL)
	cfg.Address.Token = strings.TrimSpace(cfg.Address.Token)
	if (cfg.Address.URL == "") != (cfg.Address.Token == "") {
		return Config{}, errors.New("ADDRESS_URL and ADDRESS_TOKEN must be set together")
	}
	cfg.Tiles.URL = strings.TrimSpace(cfg.Tiles.URL)
	cfg.Tiles.Token = strings.TrimSpace(cfg.Tiles.Token)
	if (cfg.Tiles.URL == "") != (cfg.Tiles.Token == "") {
		return Config{}, errors.New("TILESERVER_URL and TILESERVER_TOKEN must be set together")
	}
	cfg.Units.URL = strings.TrimSpace(cfg.Units.URL)
	cfg.Units.Token = strings.TrimSpace(cfg.Units.Token)
	if (cfg.Units.URL == "") != (cfg.Units.Token == "") {
		return Config{}, errors.New("UNITS_URL and UNITS_TOKEN must be set together")
	}
	cfg.Reports.GotenbergURL = strings.TrimSpace(cfg.Reports.GotenbergURL)
	if cfg.Reports.Location, err = time.LoadLocation(strings.TrimSpace(cfg.Reports.TimeZone)); err != nil {
		return Config{}, fmt.Errorf("REPORT_TIME_ZONE: %w", err)
	}
	if cfg.OIDC.Audience == "" {
		cfg.OIDC.Audience = cfg.OIDC.ClientID
	}
	if cfg.LDAP.SyncInterval <= 0 {
		return Config{}, errors.New("LDAP_SYNC_INTERVAL must be positive")
	}
	if cfg.Blobs.Dir == "" {
		return Config{}, errors.New("BLOB_DIR must not be empty")
	}
	if cfg.Blobs.MaxUploadBytes <= 0 {
		return Config{}, errors.New("MAX_UPLOAD_BYTES must be positive")
	}
	for name, d := range map[string]time.Duration{
		"HTTP_REQUEST_TIMEOUT": cfg.HTTP.RequestTimeout, "HTTP_TRANSFER_TIMEOUT": cfg.HTTP.TransferTimeout,
		"HTTP_EXPORT_TIMEOUT": cfg.HTTP.ExportTimeout, "HTTP_SHUTDOWN_TIMEOUT": cfg.HTTP.ShutdownTimeout,
		"OIDC_DISCOVERY_TIMEOUT": cfg.OIDC.DiscoveryTimeout,
	} {
		if d <= 0 {
			return Config{}, fmt.Errorf("%s must be positive", name)
		}
	}
	if l := cfg.Limits; l.WritesPerMinute < 0 || l.ExpensivePerMinute < 0 || l.EventStreamsPerUser < 0 {
		return Config{}, errors.New("RATE_LIMIT_* and MAX_EVENT_STREAMS_PER_USER must not be negative")
	}
	if raw := strings.TrimSpace(cfg.Secrets.RawEncryptionKey); raw != "" {
		key, err := base64.StdEncoding.DecodeString(raw)
		if err != nil || len(key) != secretKeySize {
			return Config{}, fmt.Errorf("SECRET_ENCRYPTION_KEY must be %d bytes in standard base64", secretKeySize)
		}
		cfg.Secrets.EncryptionKey = key
	}
	cfg.Secrets.RawEncryptionKey = ""
	if err := loadCluster(&cfg); err != nil {
		return Config{}, err
	}
	cfg.ProxyAuth.Header = strings.TrimSpace(cfg.ProxyAuth.Header)
	if cfg.ProxyAuth.Header != "" && len(cfg.TrustedProxies) == 0 {
		return Config{}, errors.New("PROXY_AUTH_HEADER requires TRUSTED_PROXIES: the header is only accepted from trusted proxies")
	}
	return cfg, nil
}

// loadCluster validates the cluster settings and fills in the instance id.
func loadCluster(cfg *Config) error {
	c := &cfg.Cluster
	c.RedisURL = strings.TrimSpace(c.RedisURL)
	if !strings.HasPrefix(c.RedisURL, "redis://") && !strings.HasPrefix(c.RedisURL, "rediss://") {
		return errors.New("REDIS_URL must start with redis:// or rediss://")
	}
	if c.LeaseTTL < 3*time.Second {
		return errors.New("LEASE_TTL must be at least 3s")
	}
	if c.DrainDelay < 0 {
		return errors.New("SHUTDOWN_DRAIN_DELAY must not be negative")
	}
	if c.InstanceID = strings.TrimSpace(c.InstanceID); c.InstanceID == "" {
		host, err := os.Hostname()
		if err != nil || host == "" {
			host = "instance"
		}
		suffix := make([]byte, 3)
		_, _ = rand.Read(suffix)
		c.InstanceID = host + "-" + hex.EncodeToString(suffix)
	}
	cfg.TrustedProxies = trimList(cfg.TrustedProxies)
	return nil
}

// trimList trims whitespace around each item and drops empty items.
func trimList(items []string) []string {
	var out []string
	for _, it := range items {
		if it = strings.TrimSpace(it); it != "" {
			out = append(out, it)
		}
	}
	return out
}
