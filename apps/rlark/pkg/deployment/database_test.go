package deployment

import (
	"strings"
	"testing"
)

func setTestDatabases(c *DeployConfig) {
	c.DB = &DBConfig{Host: "postgresql", Port: 5432, Database: "rlark_core", User: "rlark_core", Password: "core-secret"}
	c.GatewayDB = &DBConfig{Host: "postgresql", Port: 5432, Database: "rlark_gateway", User: "rlark_gateway", Password: "gateway-secret"}
	core, gateway := *c.DB, *c.GatewayDB
	core.User, gateway.User = "core_migration", "gateway_migration"
	core.Password, gateway.Password = "core-migration-secret", "gateway-migration-secret"
	c.DBMigration, c.GatewayDBMigration = &core, &gateway
}

func TestControlPlaneDatabaseValidation(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*DeployConfig)
		want   string
	}{
		{"external", func(c *DeployConfig) { c.DB.Host, c.DBMigration.Host = "db.example", "db.example" }, ""},
		{"missing core", func(c *DeployConfig) { c.DB = nil }, "db requires"},
		{"missing gateway", func(c *DeployConfig) { c.GatewayDB = nil }, "gateway-db requires"},
		{"missing migration", func(c *DeployConfig) { c.DBMigration = nil }, "db-migration requires"},
		{"same database", func(c *DeployConfig) { c.GatewayDB.Database = c.DB.Database }, "distinct database"},
		{"same runtime", func(c *DeployConfig) { c.GatewayDB.User = c.DB.User }, "distinct database"},
		{"same migration", func(c *DeployConfig) { c.GatewayDBMigration.User = c.DBMigration.User }, "independent"},
		{"runtime owns schema", func(c *DeployConfig) { c.DBMigration.User = c.DB.User }, "distinct"},
		{"wrong target", func(c *DeployConfig) { c.DBMigration.Database = "wrong" }, "same PostgreSQL database"},
		{"invalid port", func(c *DeployConfig) { c.DB.Port = 0 }, "requires"},
		{"invalid TLS", func(c *DeployConfig) { c.DB.SSLMode = "typo" }, "ssl-mode"},
		{"unsafe identifier", func(c *DeployConfig) { c.DB.Database = "bad\n\\connect other" }, "identifiers"},
		{"managed", func(c *DeployConfig) {
			c.Postgresql = &PostgresqlConfig{Enabled: true, User: "bootstrap", Password: "bootstrap-secret"}
		}, ""},
		{"managed bootstrap missing", func(c *DeployConfig) { c.Postgresql = &PostgresqlConfig{Enabled: true} }, "bootstrap"},
		{"managed remote", func(c *DeployConfig) {
			c.Postgresql = &PostgresqlConfig{Enabled: true, User: "bootstrap", Password: "secret"}
			c.DB.Host = "remote"
		}, "same PostgreSQL database"},
		{"managed replica", func(c *DeployConfig) {
			c.Postgresql = &PostgresqlConfig{Enabled: true, User: "bootstrap", Password: "secret"}
			c.Kubernetes.Postgresql = &ComponentConfig{Replicas: 2}
		}, "one replica"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := DeployConfig{APIVersion: "rlark.io/v1alpha1", Kind: "DeployConfig", Plane: PlaneControl, Kubernetes: &KubernetesEnv{}}
			setTestDatabases(&c)
			tt.change(&c)
			for _, validate := range []func() error{c.Validate, c.ValidateForUpgrade} {
				err := validate()
				if tt.want == "" {
					if err != nil {
						t.Fatal(err)
					}
				} else if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("got %v, want %q", err, tt.want)
				}
			}
		})
	}
}
