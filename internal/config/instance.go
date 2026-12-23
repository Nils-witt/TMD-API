package config

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Role is what the instance does in a stack with read-only caches.
type Role string

// The roles.
const (
	// RoleNone is an instance without caches.
	RoleNone Role = ""
	// RoleCloud is the writable instance the caches follow.
	RoleCloud Role = "cloud"
)

// Instance configures the instance's part in a stack with read-only caches,
// e.g. in vehicles.
type Instance struct {
	// Role is empty or cloud, which records every change for the caches.
	Role Role `env:"INSTANCE_ROLE"`
	// KeysDir holds the server UUID and key pair the instances know each
	// other by. It is created if missing, and used only with a Role.
	KeysDir string `env:"KEYS_DIR" envDefault:"./data/keys"`
	// OfflinePassTTL is how long a user can work at a cache without the
	// OpenID provider.
	OfflinePassTTL time.Duration `env:"OFFLINE_PASS_TTL" envDefault:"24h"`
}

// loadInstance validates the instance settings.
func loadInstance(cfg *Config) error {
	in := &cfg.Instance

	in.Role = Role(strings.TrimSpace(string(in.Role)))
	if in.Role != RoleNone && in.Role != RoleCloud {
		return fmt.Errorf("INSTANCE_ROLE must be empty or %s", RoleCloud)
	}

	if in.Role != RoleNone && strings.TrimSpace(in.KeysDir) == "" {
		return errors.New("KEYS_DIR must not be empty with INSTANCE_ROLE")
	}

	if in.OfflinePassTTL <= 0 {
		return errors.New("OFFLINE_PASS_TTL must be positive")
	}

	return nil
}
