// Package config loads application configuration from environment variables
// and an optional .env file.
package config

import (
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
	HTTPAddr  string     `env:"HTTP_ADDR" envDefault:":8080"`
	LogLevel  slog.Level `env:"LOG_LEVEL" envDefault:"info"`
	OIDC      OIDC
	CORS      CORS
	Database  Database
	LDAP      LDAP
	ProxyAuth ProxyAuth
	Authz     Authz
	Blobs     Blobs
	Address   Address
	Tiles     Tiles
	Backup    Backup
	Reports   Reports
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

// Backup configures the go-backup-tool instance whose job and target states
// the SPA's menu bar shows, proxied by /api/v1/backup-status. URL and Token
// empty disables it.
type Backup struct {
	// URL is https://host[:port]; plain http only for loopback hosts.
	URL string `env:"BACKUP_STATUS_URL"`
	// Token is a go-backup-tool dashboard API token (with the view
	// permission) for URL. It is never sent to the browser.
	Token string `env:"BACKUP_STATUS_TOKEN"`
	// Jobs are the names of the jobs shown, in this order. Empty shows every
	// job.
	Jobs []string `env:"BACKUP_STATUS_JOBS" envSeparator:","`
}

// Blobs configures the storage of log file contents.
type Blobs struct {
	// Dir is the directory holding the content-addressed blobs. It is
	// created if missing.
	Dir string `env:"BLOB_DIR" envDefault:"./data/blobs"`
	// MaxUploadBytes limits the request body when creating a log entry with
	// files (all files together).
	MaxUploadBytes int64 `env:"MAX_UPLOAD_BYTES" envDefault:"52428800"`
}

// Authz configures authorization.
type Authz struct {
	// AdminGroup is the group name (as in Principal.Groups) whose members may
	// use the admin endpoints (/api/v1/groups,
	// /api/v1/audit-log) and change the catalogs. Empty denies them to
	// everyone.
	AdminGroup string `env:"ADMIN_GROUP"`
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
	// $ssl_client_s_dn). Empty disables proxy authentication. The proxy must
	// strip any client-supplied value of this header.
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
	cfg.Backup.URL = strings.TrimSpace(cfg.Backup.URL)
	cfg.Backup.Token = strings.TrimSpace(cfg.Backup.Token)
	cfg.Backup.Jobs = trimList(cfg.Backup.Jobs)
	if (cfg.Backup.URL == "") != (cfg.Backup.Token == "") {
		return Config{}, errors.New("BACKUP_STATUS_URL and BACKUP_STATUS_TOKEN must be set together")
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
	return cfg, nil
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
