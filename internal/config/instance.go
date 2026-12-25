package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Role is what the instance does in a stack with read-only caches.
type Role string

// The roles.
const (
	// RoleNone is an instance without caches.
	RoleNone Role = ""
	// RoleCloud is the writable instance the caches follow.
	RoleCloud Role = "cloud"
	// RoleCache is a read-only copy of the cloud.
	RoleCache Role = "cache"
)

// Instance configures the instance's part in a stack with read-only caches,
// e.g. in vehicles.
type Instance struct {
	// Role is empty, cloud, which records every change for the caches, or
	// cache.
	Role Role `env:"INSTANCE_ROLE"`
	// KeysDir holds the key pair that signs the overlay tokens of screens,
	// and with a Role also the server UUID: the instances know each other by
	// both. It is created if missing.
	KeysDir string `env:"KEYS_DIR" envDefault:"./data/keys"`
	// OfflinePassTTL is how long a user can work at a cache without the
	// OpenID provider.
	OfflinePassTTL time.Duration `env:"OFFLINE_PASS_TTL" envDefault:"24h"`
	Cloud          Cloud
	// AllowHTTP lets a cache follow the cloud and other caches at http://
	// URLs, for development: the data would cross the network readable.
	AllowHTTP bool `env:"REPLICA_ALLOW_HTTP" envDefault:"false"`
}

// Cloud is the instance a cache follows. It is configured rather than taken
// from the replicated list of instances, as the cache trusts whatever is
// signed with its key.
type Cloud struct {
	// URL is the origin of its API.
	URL string `env:"CLOUD_URL"`
	// ServerID and the public key in PublicKeyFile (PEM) are what its API
	// logs at startup.
	ServerID      string `env:"CLOUD_SERVER_ID"`
	PublicKeyFile string `env:"CLOUD_PUBLIC_KEY_FILE"`
}

// loadInstance validates the instance settings.
func loadInstance(cfg *Config) error {
	in := &cfg.Instance

	in.Role = Role(strings.TrimSpace(string(in.Role)))
	if in.Role != RoleNone && in.Role != RoleCloud && in.Role != RoleCache {
		return fmt.Errorf("INSTANCE_ROLE must be empty, %s or %s", RoleCloud, RoleCache)
	}

	if strings.TrimSpace(in.KeysDir) == "" {
		return errors.New("KEYS_DIR must not be empty")
	}

	if in.OfflinePassTTL <= 0 {
		return errors.New("OFFLINE_PASS_TTL must be positive")
	}

	if in.Role == RoleCache {
		return loadCache(cfg)
	}

	return nil
}

// loadCache validates what a cache needs.
func loadCache(cfg *Config) error {
	c := &cfg.Instance.Cloud

	c.URL = strings.TrimRight(strings.TrimSpace(c.URL), "/")
	c.ServerID = strings.ToLower(strings.TrimSpace(c.ServerID))
	c.PublicKeyFile = strings.TrimSpace(c.PublicKeyFile)

	if c.URL == "" || c.ServerID == "" || c.PublicKeyFile == "" {
		return errors.New("INSTANCE_ROLE=cache requires CLOUD_URL, CLOUD_SERVER_ID and CLOUD_PUBLIC_KEY_FILE")
	}

	if err := uuid.Validate(c.ServerID); err != nil {
		return errors.New("CLOUD_SERVER_ID must be a UUID")
	}

	// A cache must start without the provider. The keys directory is as
	// private as the cached documents need to be.
	if cfg.OIDC.CacheDir == "" {
		cfg.OIDC.CacheDir = filepath.Join(cfg.Instance.KeysDir, "oidc")
	}

	return nil
}
