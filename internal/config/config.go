// Package config loads application configuration from environment variables
// and an optional .env file.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/joho/godotenv"

	"nilswitt.dev/tmd-kit/logging"
	"nilswitt.dev/tmd-kit/oidcauth"
)

// Config is the application configuration.
type Config struct {
	HTTPAddr string `env:"HTTP_ADDR" envDefault:":8080"`
	HTTP     HTTP
	Limits   Limits
	// MetricsAddr is the internal address serving /metrics (Prometheus) and
	// /debug/pprof/. Empty disables them. It must not be publicly reachable.
	MetricsAddr string `env:"METRICS_ADDR"`
	// Log is LOG_LEVEL and LOG_FORMAT.
	Log         logging.Config
	OIDC        OIDC
	CORS        CORS
	Database    Database
	LDAP        LDAP
	ProxyAuth   ProxyAuth
	Authz       Authz
	Blobs       Blobs
	Units       Units
	Reports     Reports
	Cluster     Cluster
	MCP         MCP
	Logout      Logout
	Discovery   Discovery
	TaskActions TaskActions
	Instance    Instance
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
	// Required, except for a cache, which runs alone.
	RedisURL string `env:"REDIS_URL"`
	// KeyPrefix starts every Redis key, so clusters can share a server.
	KeyPrefix string `env:"REDIS_KEY_PREFIX" envDefault:"tmd-api:"`
	// InstanceID names this instance in the cluster. Defaults to the host
	// name and a random suffix.
	InstanceID string `env:"INSTANCE_ID"`
	// LeaseTTL is how long a lease of a cluster job (LDAP sync, due task
	// scanner) outlives an instance that stopped renewing it: the time until
	// another instance takes the job over.
	LeaseTTL time.Duration `env:"LEASE_TTL" envDefault:"15s"`
	// DrainDelay is how long a stopping instance answers /ready with 503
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

// Units configures the go-unit-mangement server whose units' FMS statuses
// the API follows over its event stream and serves at /api/v1/units. Both
// empty disables it.
type Units struct {
	// URL is https://host[:port] or http://host[:port] (the token then
	// travels in the clear, so only on a trusted network).
	URL string `env:"UNITS_URL"`
	// Token is an API token of the units server (issued on its Users page).
	// It is never sent to the browser.
	Token string `env:"UNITS_TOKEN"`
	// AllowHTTP accepts a units server that service discovery announces at
	// an http:// URL (the token then travels in the clear), e.g. on a
	// private container network.
	AllowHTTP bool `env:"UNITS_ALLOW_HTTP"`
	// Discover is set when URL and Token are empty and service discovery is
	// on: the units server and its token then come from the broker.
	Discover bool `env:"-"`
}

// discoverySecretMinLen is servicebus.MinSecretLen.
const discoverySecretMinLen = 32

// Discovery lets the API announce itself over the message broker
// (AMQP_URL) and find the units server there, with a token the units server
// hands out. An empty Secret turns it off.
type Discovery struct {
	// Secret is shared by every service; messages not signed with it are
	// ignored.
	Secret string `env:"SERVICE_DISCOVERY_SECRET"`
	// URL is where the other services reach the API, e.g. http://api:8080.
	URL              string        `env:"SERVICE_URL"`
	AnnounceInterval time.Duration `env:"SERVICE_ANNOUNCE_INTERVAL" envDefault:"1m"`
}

// Enabled reports whether the API takes part in service discovery.
func (d Discovery) Enabled() bool { return d.Secret != "" }

// MCP configures the Model Context Protocol endpoint POST /api/v1/mcp,
// which offers read-only tools to AI clients. It authenticates like the API.
type MCP struct {
	Enabled bool `env:"MCP_ENABLED" envDefault:"false"`
}

// TaskActions configures executing the actions of tasks (webhooks).
type TaskActions struct {
	// WebhookTimeout bounds a webhook request, including reading the
	// answer.
	WebhookTimeout time.Duration `env:"TASK_WEBHOOK_TIMEOUT" envDefault:"10s"`
	// WebhookAllowPrivate lets webhooks reach loopback, private and
	// link-local addresses, i.e. internal services. Off, such addresses are
	// refused (whatever a host name resolves to).
	WebhookAllowPrivate bool `env:"TASK_WEBHOOK_ALLOW_PRIVATE" envDefault:"false"`
	// WebhookAllowedHosts, if set, are the only hosts webhooks may reach
	// (exact names, or ".example.com" for its subdomains).
	WebhookAllowedHosts []string `env:"TASK_WEBHOOK_ALLOWED_HOSTS" envSeparator:","`
}

// Logout configures OpenID Connect back-channel logout
// (POST /auth/backchannel-logout) and sharing the logouts with the other
// services (tile server, address-serv) over RabbitMQ.
type Logout struct {
	// AMQPURL is amqp://user:pass@host:5672/vhost or amqps://… for TLS.
	// Empty keeps the logouts this service receives to itself and receives
	// none from the others.
	AMQPURL string `env:"AMQP_URL"`
	// Exchange is the fanout exchange every service publishes its logouts
	// to; the same in all of them.
	Exchange string `env:"AMQP_LOGOUT_EXCHANGE" envDefault:"oidc.logout"`
	// Queue is this service's queue on Exchange, shared by its instances.
	Queue string `env:"AMQP_LOGOUT_QUEUE" envDefault:"oidc.logout.api"`
	// Retention is how long a logout is remembered: it must outlast the
	// access tokens it revokes.
	Retention time.Duration `env:"OIDC_LOGOUT_RETENTION" envDefault:"24h"`
}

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

// LDAP configures the user directory (e.g. the Authentik LDAP outpost). The
// URL, bind DN and password and base DN are required, except for a cache,
// which gets its users from the cloud.
type LDAP struct {
	// URL is ldap://host:389 or ldaps://host:636.
	URL      string `env:"LDAP_URL"`
	StartTLS bool   `env:"LDAP_STARTTLS"`
	// TLSInsecureSkipVerify disables verification of the server certificate
	// (ldaps:// and StartTLS). Only for self-signed/untrusted test setups.
	TLSInsecureSkipVerify bool `env:"LDAP_TLS_INSECURE_SKIP_VERIFY"`
	// CACertFile is a PEM file with extra CA certificates trusted for the
	// LDAP server certificate (e.g. a private CA).
	CACertFile   string `env:"LDAP_CA_CERT_FILE"`
	BindDN       string `env:"LDAP_BIND_DN"`
	BindPassword string `env:"LDAP_BIND_PASSWORD"`
	BaseDN       string `env:"LDAP_BASE_DN"`
	UserFilter   string `env:"LDAP_USER_FILTER" envDefault:"(objectClass=user)"`
	IDAttr       string `env:"LDAP_ID_ATTR" envDefault:"entryUUID"`
	UsernameAttr string `env:"LDAP_USERNAME_ATTR" envDefault:"cn"`
	// SyncInterval is how often known users are refreshed from LDAP.
	SyncInterval time.Duration `env:"LDAP_SYNC_INTERVAL" envDefault:"15m"`
}

// ProxyAuth configures authentication via a header set by a reverse proxy.
type ProxyAuth struct {
	// Header carries the client certificate's common name (the CN alone, not
	// the subject DN). Empty disables proxy authentication. The header is
	// only accepted from TRUSTED_PROXIES, which must be set with it; the proxy
	// must still strip any client-supplied value of this header.
	Header string `env:"PROXY_AUTH_HEADER"`
	// Match is the field of a user the common name is compared with:
	// MatchUsername or MatchEmail.
	Match string `env:"PROXY_AUTH_MATCH" envDefault:"username"`
}

// The account field PROXY_AUTH_MATCH compares the common name with.
const (
	MatchUsername = "username"
	MatchEmail    = "email"
)

// OIDC configures access token validation against the OpenID provider: the
// variables every TMD service shares (oidcauth.Config, including
// OIDC_TRUSTED_ISSUERS and OIDC_READONLY_ISSUERS), plus the scopes the SPA
// asks for.
type OIDC struct {
	oidcauth.Config

	Scopes []string `env:"OIDC_SCOPES" envSeparator:" " envDefault:"openid profile email offline_access"`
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
	cfg, err := parse(envFile)
	if err != nil {
		return Config{}, err
	}

	for _, load := range []func(*Config) error{
		// First: the role decides what the others require.
		loadInstance, loadUnits, loadReports, loadOIDC, validateStorage, validateDurations, validateLimits,
		validateLDAP, loadCluster, func(c *Config) error { return loadLogout(&c.Logout) }, loadDiscovery, loadProxyAuth,
	} {
		if err := load(&cfg); err != nil {
			return Config{}, err
		}
	}

	return cfg, nil
}

// parse reads the environment, after loading envFile into it if it exists.
func parse(envFile string) (Config, error) {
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

	return cfg, nil
}

// loadUnits trims the units server settings, which are set together or not
// at all.
func loadUnits(cfg *Config) error { return trimUnits(&cfg.Units) }

func trimUnits(u *Units) error {
	u.URL = strings.TrimSpace(u.URL)

	u.Token = strings.TrimSpace(u.Token)
	if (u.URL == "") != (u.Token == "") {
		return errors.New("UNITS_URL and UNITS_TOKEN must be set together")
	}

	return nil
}

// loadReports trims the Gotenberg URL and loads the reports' time zone.
func loadReports(cfg *Config) error {
	cfg.Reports.GotenbergURL = strings.TrimSpace(cfg.Reports.GotenbergURL)

	loc, err := time.LoadLocation(strings.TrimSpace(cfg.Reports.TimeZone))
	if err != nil {
		return fmt.Errorf("REPORT_TIME_ZONE: %w", err)
	}

	cfg.Reports.Location = loc

	return nil
}

// loadOIDC defaults the audience to the client id and drops empty entries
// of the issuer lists.
func loadOIDC(cfg *Config) error {
	o := &cfg.OIDC
	if o.Audience == "" {
		o.Audience = o.ClientID
	}

	o.TrustedIssuers = trimList(o.TrustedIssuers)
	o.ReadOnlyIssuers = trimList(o.ReadOnlyIssuers)

	return nil
}

// validateStorage checks the user sync and blob storage settings.
func validateStorage(cfg *Config) error {
	switch {
	case cfg.LDAP.SyncInterval <= 0:
		return errors.New("LDAP_SYNC_INTERVAL must be positive")
	case cfg.Blobs.Dir == "":
		return errors.New("BLOB_DIR must not be empty")
	case cfg.Blobs.MaxUploadBytes <= 0:
		return errors.New("MAX_UPLOAD_BYTES must be positive")
	default:
		return nil
	}
}

// validateLDAP checks that the directory is configured where one is needed.
func validateLDAP(cfg *Config) error {
	if cfg.Instance.Role == RoleCache {
		return nil
	}

	for name, value := range map[string]string{
		"LDAP_URL": cfg.LDAP.URL, "LDAP_BIND_DN": cfg.LDAP.BindDN, "LDAP_BIND_PASSWORD": cfg.LDAP.BindPassword, "LDAP_BASE_DN": cfg.LDAP.BaseDN,
	} {
		if value == "" {
			return fmt.Errorf("%s is required", name)
		}
	}

	return nil
}

// validateDurations checks that the timeouts and retentions are positive.
func validateDurations(cfg *Config) error {
	for name, d := range map[string]time.Duration{
		"HTTP_REQUEST_TIMEOUT": cfg.HTTP.RequestTimeout, "HTTP_TRANSFER_TIMEOUT": cfg.HTTP.TransferTimeout,
		"HTTP_EXPORT_TIMEOUT": cfg.HTTP.ExportTimeout, "HTTP_SHUTDOWN_TIMEOUT": cfg.HTTP.ShutdownTimeout,
		"OIDC_DISCOVERY_TIMEOUT": cfg.OIDC.DiscoveryTimeout, "OIDC_LOGOUT_RETENTION": cfg.Logout.Retention,
		"TASK_WEBHOOK_TIMEOUT": cfg.TaskActions.WebhookTimeout,
	} {
		if d <= 0 {
			return fmt.Errorf("%s must be positive", name)
		}
	}

	return nil
}

// validateLimits checks that the rate and stream limits are not negative.
func validateLimits(cfg *Config) error {
	if l := cfg.Limits; l.WritesPerMinute < 0 || l.ExpensivePerMinute < 0 || l.EventStreamsPerUser < 0 {
		return errors.New("RATE_LIMIT_* and MAX_EVENT_STREAMS_PER_USER must not be negative")
	}

	return nil
}

// loadProxyAuth normalizes the proxy authentication settings. The header is
// only accepted from trusted proxies.
func loadProxyAuth(cfg *Config) error {
	cfg.ProxyAuth.Header = strings.TrimSpace(cfg.ProxyAuth.Header)
	if cfg.ProxyAuth.Header != "" && len(cfg.TrustedProxies) == 0 {
		return errors.New("PROXY_AUTH_HEADER requires TRUSTED_PROXIES: the header is only accepted from trusted proxies")
	}

	switch cfg.ProxyAuth.Match = strings.ToLower(strings.TrimSpace(cfg.ProxyAuth.Match)); cfg.ProxyAuth.Match {
	case MatchUsername, MatchEmail:
	case "":
		cfg.ProxyAuth.Match = MatchUsername
	default:
		return fmt.Errorf("PROXY_AUTH_MATCH %q must be %s or %s", cfg.ProxyAuth.Match, MatchUsername, MatchEmail)
	}

	return nil
}

// loadCluster validates the cluster settings and fills in the instance id.
func loadCluster(cfg *Config) error {
	if err := validateCluster(&cfg.Cluster, cfg.Instance.Role != RoleCache); err != nil {
		return err
	}

	cfg.TrustedProxies = trimList(cfg.TrustedProxies)

	return nil
}

// validateCluster validates the cluster settings c and fills in the
// instance id.
func validateCluster(c *Cluster, needRedis bool) error {
	c.RedisURL = strings.TrimSpace(c.RedisURL)
	if needRedis && !strings.HasPrefix(c.RedisURL, "redis://") && !strings.HasPrefix(c.RedisURL, "rediss://") {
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

	return nil
}

// loadLogout validates the logout settings.
func loadLogout(l *Logout) error {
	l.AMQPURL = strings.TrimSpace(l.AMQPURL)
	l.Exchange = strings.TrimSpace(l.Exchange)

	l.Queue = strings.TrimSpace(l.Queue)
	if l.AMQPURL == "" {
		return nil
	}

	if !strings.HasPrefix(l.AMQPURL, "amqp://") && !strings.HasPrefix(l.AMQPURL, "amqps://") {
		return errors.New("AMQP_URL must start with amqp:// or amqps://")
	}

	if l.Exchange == "" || l.Queue == "" {
		return errors.New("AMQP_LOGOUT_EXCHANGE and AMQP_LOGOUT_QUEUE must not be empty")
	}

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

// loadDiscovery validates the service discovery settings and decides
// whether the units server is found over the broker.
func loadDiscovery(cfg *Config) error {
	d := &cfg.Discovery

	d.Secret, d.URL = strings.TrimSpace(d.Secret), strings.TrimSpace(d.URL)
	if d.AnnounceInterval < time.Second {
		return errors.New("SERVICE_ANNOUNCE_INTERVAL must be at least 1s")
	}

	if d.Secret == "" {
		return nil
	}

	if len(d.Secret) < discoverySecretMinLen {
		return fmt.Errorf("SERVICE_DISCOVERY_SECRET must be at least %d bytes", discoverySecretMinLen)
	}

	if u, err := url.Parse(d.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("SERVICE_URL must be the http(s):// URL the other services reach the API at, e.g. http://api:8080")
	}

	cfg.Units.Discover = cfg.Units.URL == "" && cfg.Logout.AMQPURL != ""

	return nil
}
