package config_test

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/config"
)

// Tests in this file use t.Setenv and therefore cannot run in parallel.

func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"HTTP_ADDR", "LOG_LEVEL", "OIDC_ISSUER", "OIDC_CLIENT_ID", "OIDC_AUDIENCE",
		"OIDC_SCOPES", "OIDC_GROUPS_CLAIM", "CORS_ALLOWED_ORIGINS",
	} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
}

func TestLoad_Defaults(t *testing.T) {
	clearEnv(t)
	t.Setenv("OIDC_ISSUER", "https://auth.example.com/application/o/app/")
	t.Setenv("OIDC_CLIENT_ID", "client")

	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPAddr != ":8080" || cfg.LogLevel != slog.LevelInfo {
		t.Errorf("defaults: %+v", cfg)
	}
	if cfg.OIDC.Audience != "client" {
		t.Errorf("audience should default to client id, got %q", cfg.OIDC.Audience)
	}
	if !slices.Equal(cfg.OIDC.Scopes, []string{"openid", "profile", "email"}) || cfg.OIDC.GroupsClaim != "groups" {
		t.Errorf("oidc defaults: %+v", cfg.OIDC)
	}
	if len(cfg.CORS.AllowedOrigins) != 0 {
		t.Errorf("cors: %v", cfg.CORS.AllowedOrigins)
	}
}

func TestLoad_Required(t *testing.T) {
	clearEnv(t)
	if _, err := config.Load(""); err == nil {
		t.Fatal("expected error for missing OIDC_ISSUER/OIDC_CLIENT_ID")
	}
}

func TestLoad_EnvFileAndOverrides(t *testing.T) {
	clearEnv(t)
	file := filepath.Join(t.TempDir(), ".env")
	content := "OIDC_ISSUER=https://file.example.com/\nOIDC_CLIENT_ID=from-file\n" +
		"CORS_ALLOWED_ORIGINS=http://localhost:5173,https://app.example.com\nLOG_LEVEL=debug\n"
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
	if cfg.LogLevel != slog.LevelDebug {
		t.Errorf("log level: %v", cfg.LogLevel)
	}
}

func TestLoad_MissingEnvFileIsOK(t *testing.T) {
	clearEnv(t)
	t.Setenv("OIDC_ISSUER", "https://auth.example.com/")
	t.Setenv("OIDC_CLIENT_ID", "client")
	if _, err := config.Load(filepath.Join(t.TempDir(), "missing.env")); err != nil {
		t.Fatal(err)
	}
}
