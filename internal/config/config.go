// Package config loads application configuration from environment variables
// and an optional .env file.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/caarlos0/env/v11"
	"github.com/joho/godotenv"
)

// Config is the application configuration.
type Config struct {
	HTTPAddr string     `env:"HTTP_ADDR" envDefault:":8080"`
	LogLevel slog.Level `env:"LOG_LEVEL" envDefault:"info"`
	OIDC     OIDC
	CORS     CORS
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
	if cfg.OIDC.Audience == "" {
		cfg.OIDC.Audience = cfg.OIDC.ClientID
	}
	return cfg, nil
}
