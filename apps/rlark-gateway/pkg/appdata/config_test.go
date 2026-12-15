package appdata

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConnectionConfigCompatibility(t *testing.T) {
	for _, data := range []string{
		"host: localhost\nport: 5432\ndatabase: gateway\nuser: gateway\npassword: secret\nconnMaxLifetime: 30m\ndebug: true\n",
		`{"host":"localhost","port":5432,"database":"gateway","user":"gateway","password":"secret","debug":false}`,
	} {
		path := filepath.Join(t.TempDir(), "db.yaml")
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Database != "gateway" || cfg.MaxOpenConns != 25 || cfg.SSLMode != "disable" {
			t.Fatalf("legacy defaults changed: %#v", cfg)
		}
	}
}

func TestConnectionConfigValidationAndSecretSafeErrors(t *testing.T) {
	for _, data := range []string{"password: \"secret", "unknown-secret: do-not-print", "port: 0", "sslMode: insecure", "maxOpenConns: 0", "maxIdleConns: 26", "connMaxIdleTime: -1m"} {
		path := filepath.Join(t.TempDir(), "db.yaml")
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadConfig(path)
		if err == nil {
			t.Fatalf("invalid config accepted: %s", data)
		}
		if strings.Contains(err.Error(), "secret") {
			t.Fatalf("error contains configuration contents: %v", err)
		}
	}
	cfg := DefaultConfig()
	cfg.Host = "::1"
	cfg.User = "user@name"
	cfg.Password = "p:/?#@ss"
	u, err := url.Parse(cfg.dsn())
	if err != nil {
		t.Fatal(err)
	}
	password, _ := u.User.Password()
	if password != cfg.Password || u.User.Username() != cfg.User || u.Host != "[::1]:5432" {
		t.Fatal("connection credentials were not escaped")
	}
}
