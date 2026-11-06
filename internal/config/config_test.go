package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadYAMLAndEnvironmentOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := []byte(`server:
  port: "9090"
mysql:
  host: yaml-db
  password: yaml-password
redis:
  addr: yaml-redis:6379
  db: 4
jwt:
  secret: yaml-secret
cors:
  allowed_origins: https://shop.example
simulator:
  enabled: true
`)
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHOP_CONFIG_FILE", path)
	t.Setenv("MYSQL_HOST", "env-db")
	t.Setenv("REDIS_DB", "7")
	t.Setenv("API_PORT", "9191")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Port != "9191" || cfg.MySQL.Host != "env-db" || cfg.MySQL.Password != "yaml-password" {
		t.Fatalf("unexpected YAML/env merge: %#v", cfg)
	}
	if cfg.Redis.Addr != "yaml-redis:6379" || cfg.Redis.DB != 7 || cfg.JWT.Secret != "yaml-secret" {
		t.Fatalf("unexpected service configuration: %#v", cfg)
	}
	if !cfg.Simulator.Enabled || cfg.CORS.AllowedOrigins != "https://shop.example" {
		t.Fatalf("unexpected optional configuration: %#v", cfg)
	}
}

func TestLoadMissingDefaultUsesDefaults(t *testing.T) {
	t.Setenv("SHOP_CONFIG_FILE", filepath.Join(t.TempDir(), "missing.yaml"))
	if _, err := Load(); err == nil {
		t.Fatal("explicit missing config should return an error")
	}
}
