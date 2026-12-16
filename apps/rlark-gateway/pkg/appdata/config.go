// Package appdata owns Gateway application persistence, independently of core resource storage.
package appdata

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"time"

	"go.yaml.in/yaml/v2"
)

// Config accepts the existing PostgreSQL connection file format.
// This package neither uses core migrations nor creates core resource tables.
type Config struct {
	Host            string        `yaml:"host"`
	Port            int           `yaml:"port"`
	Database        string        `yaml:"database"`
	User            string        `yaml:"user"`
	Password        string        `yaml:"password"`
	SSLMode         string        `yaml:"sslMode"`
	MaxOpenConns    int           `yaml:"maxOpenConns"`
	MaxIdleConns    int           `yaml:"maxIdleConns"`
	ConnMaxLifetime time.Duration `yaml:"connMaxLifetime"`
	ConnMaxIdleTime time.Duration `yaml:"connMaxIdleTime"`
	// Debug is accepted for legacy configuration compatibility. Application data
	// queries are never logged because they contain credentials.
	Debug bool `yaml:"debug"`
}

// DefaultConfig returns connection defaults compatible with the core's legacy file.
func DefaultConfig() Config {
	return Config{Host: "localhost", Port: 5432, Database: "rlark", User: "rlark", Password: "rlark", SSLMode: "disable", MaxOpenConns: 25, MaxIdleConns: 5, ConnMaxLifetime: 30 * time.Minute, ConnMaxIdleTime: 5 * time.Minute}
}

// LoadConfig loads YAML or JSON without including configuration contents in errors.
func LoadConfig(path string) (Config, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read application database config: %w", err)
	}
	if err := yaml.UnmarshalStrict(data, &cfg); err != nil {
		return cfg, &invalidConfigError{cause: err}
	}
	return cfg, cfg.Validate()
}

// Parsing errors may quote Secret values. Keep the cause for typed inspection
// while ensuring ordinary startup logging does not expose file contents.
type invalidConfigError struct{ cause error }

func (e *invalidConfigError) Error() string { return "invalid application database config" }
func (e *invalidConfigError) Unwrap() error { return e.cause }

// Validate rejects invalid connection and pool settings before external work.
func (c Config) Validate() error {
	if c.Host == "" || c.Database == "" || c.User == "" || c.Password == "" {
		return fmt.Errorf("application database host, database, user and password are required")
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("application database port must be between 1 and 65535")
	}
	if c.MaxOpenConns < 1 || c.MaxIdleConns < 0 || c.MaxIdleConns > c.MaxOpenConns || c.ConnMaxLifetime < 0 || c.ConnMaxIdleTime < 0 {
		return fmt.Errorf("invalid application database pool settings")
	}
	switch c.SSLMode {
	case "disable", "require", "verify-ca", "verify-full":
	default:
		return fmt.Errorf("unsupported application database sslMode")
	}
	return nil
}

func (c Config) dsn() string {
	u := url.URL{Scheme: "postgres", User: url.UserPassword(c.User, c.Password), Host: net.JoinHostPort(c.Host, strconv.Itoa(c.Port)), Path: "/" + c.Database}
	q := url.Values{"sslmode": {c.SSLMode}}
	u.RawQuery = q.Encode()
	return u.String()
}
