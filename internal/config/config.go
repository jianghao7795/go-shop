// Package config loads the application's runtime configuration from YAML.
//
// Environment variables remain supported as overrides so existing deployments
// can migrate without changing their startup commands.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
)

type Config struct {
	Server    ServerConfig    `yaml:"server"`
	MySQL     MySQLConfig     `yaml:"mysql"`
	Redis     RedisConfig     `yaml:"redis"`
	JWT       JWTConfig       `yaml:"jwt"`
	SMS       SMSConfig       `yaml:"sms"`
	CORS      CORSConfig      `yaml:"cors"`
	Alipay    AlipayConfig    `yaml:"alipay"`
	Simulator SimulatorConfig `yaml:"simulator"`
}

type ServerConfig struct {
	Port string `yaml:"port"`
}

type MySQLConfig struct {
	Host     string `yaml:"host"`
	Port     string `yaml:"port"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	Database string `yaml:"database"`
}

type RedisConfig struct {
	Addr     string `yaml:"addr"`
	Password string `yaml:"password"`
	DB       int    `yaml:"db"`
}

type JWTConfig struct {
	Secret string `yaml:"secret"`
}

type SMSConfig struct {
	GatewayURL string `yaml:"gateway_url"`
	Token      string `yaml:"token"`
	CodeSecret string `yaml:"code_secret"`
}

type CORSConfig struct {
	AllowedOrigins string `yaml:"allowed_origins"`
}

type AlipayConfig struct {
	AppID      string `yaml:"app_id"`
	PrivateKey string `yaml:"private_key"`
	PublicKey  string `yaml:"public_key"`
	Production bool   `yaml:"production"`
	NotifyURL  string `yaml:"notify_url"`
}

type SimulatorConfig struct {
	Enabled bool `yaml:"enabled"`
}

// Defaults returns the development-safe defaults used when no YAML file is
// present. Production deployments should provide a config file or overrides.
func Defaults() Config {
	return Config{
		Server: ServerConfig{Port: "8080"},
		MySQL: MySQLConfig{
			Host: "192.168.57.47", Port: "3306", User: "root",
			Password: "123456", Database: "shop",
		},
		Redis: RedisConfig{Addr: "192.168.57.47:6379"},
	}
}

// Load reads the optional YAML configuration and applies environment overrides.
// SHOP_CONFIG_FILE can point to an explicit file. The default search order is
// config/config.yaml, config/config.yml, and the same paths beside the binary.
func Load() (Config, error) {
	cfg := Defaults()
	path, required, err := configFile()
	if err != nil {
		return cfg, err
	}
	if required {
		data, err := os.ReadFile(path)
		if err != nil {
			return cfg, fmt.Errorf("read YAML config %q: %w", path, err)
		}
		data = []byte(strings.TrimPrefix(strings.TrimSpace(string(data)), "\ufeff"))
		if len(data) > 0 {
			if err := yaml.UnmarshalWithOptions(data, &cfg, yaml.Strict()); err != nil {
				return cfg, fmt.Errorf("parse YAML config %q: %w", path, err)
			}
		}
	}

	applyEnvironment(&cfg)
	return cfg, nil
}

// Current returns the loaded configuration and falls back to defaults if the
// optional file is malformed. Callers that need startup validation should use
// Load directly and handle its error.
func Current() Config {
	cfg, err := Load()
	if err != nil {
		return Defaults()
	}
	return cfg
}

func configFile() (string, bool, error) {
	if path := strings.TrimSpace(os.Getenv("SHOP_CONFIG_FILE")); path != "" {
		return path, true, nil
	}
	candidates := []string{
		filepath.Join("config", "config.yaml"),
		filepath.Join("config", "config.yml"),
	}
	if executable, err := os.Executable(); err == nil {
		dir := filepath.Dir(executable)
		candidates = append(candidates,
			filepath.Join(dir, "config", "config.yaml"),
			filepath.Join(dir, "config", "config.yml"),
		)
	}
	for _, path := range candidates {
		if _, err := os.Stat(path); err == nil {
			return path, true, nil
		} else if !os.IsNotExist(err) {
			return "", false, fmt.Errorf("stat YAML config %q: %w", path, err)
		}
	}
	return "", false, nil
}

func applyEnvironment(cfg *Config) {
	setString := func(value *string, key string) {
		if v, ok := os.LookupEnv(key); ok && v != "" {
			*value = v
		}
	}
	setString(&cfg.MySQL.Host, "MYSQL_HOST")
	setString(&cfg.MySQL.Port, "MYSQL_PORT")
	setString(&cfg.MySQL.User, "MYSQL_USER")
	setString(&cfg.MySQL.Password, "MYSQL_PASSWORD")
	setString(&cfg.MySQL.Database, "MYSQL_DATABASE")
	setString(&cfg.Redis.Addr, "REDIS_ADDR")
	if v, ok := os.LookupEnv("REDIS_PASSWORD"); ok {
		cfg.Redis.Password = v
	}
	if v, ok := os.LookupEnv("REDIS_DB"); ok && v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.Redis.DB = n
		}
	}
	setString(&cfg.Server.Port, "API_PORT")
	setString(&cfg.JWT.Secret, "JWT_SECRET")
	setString(&cfg.SMS.GatewayURL, "SMS_GATEWAY_URL")
	setString(&cfg.SMS.Token, "SMS_GATEWAY_TOKEN")
	setString(&cfg.SMS.CodeSecret, "SMS_CODE_SECRET")
	if v, ok := os.LookupEnv("CORS_ALLOWED_ORIGINS"); ok {
		cfg.CORS.AllowedOrigins = v
	}
	if v, ok := os.LookupEnv("ENABLE_SIMULATORS"); ok {
		cfg.Simulator.Enabled = v == "true"
	}

	setString(&cfg.Alipay.AppID, "ALIPAY_APP_ID")
	setString(&cfg.Alipay.PrivateKey, "ALIPAY_PRIVATE_KEY")
	setString(&cfg.Alipay.PublicKey, "ALIPAY_PUBLIC_KEY")
	if v, ok := os.LookupEnv("ALIPAY_PRODUCTION"); ok {
		cfg.Alipay.Production = v == "true"
	}
	if v, ok := os.LookupEnv("ALIPAY_NOTIFY_URL"); ok {
		cfg.Alipay.NotifyURL = v
	}
}
