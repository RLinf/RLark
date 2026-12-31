package rlarkframework

import shared "github.com/rlinf/rlark/test/e2e/framework"

// PostgreSQLImage is loaded into disposable Kind clusters alongside the application images.
func PostgreSQLImage() string { return shared.EnvOrDefault("RLARK_E2E_POSTGRES_IMAGE", "postgres:15") }

// DisposableStorageYAML is only for scenario-owned ephemeral control planes.
// These credentials must not be used outside the disposable test environment.
func DisposableStorageYAML() string {
	return `db:
  host: postgresql
  port: 5432
  database: rlark_core
  user: core_runtime
  password: core-runtime-test-only
gateway-db:
  host: postgresql
  port: 5432
  database: rlark_gateway
  user: gateway_runtime
  password: gateway-runtime-test-only
db-migration:
  host: postgresql
  port: 5432
  database: rlark_core
  user: core_migration
  password: core-migration-test-only
node-allocation-db:
  host: postgresql
  port: 5432
  database: rlark_gateway
  user: rlark_node_reader
  password: node-reader-test-only
gateway-db-migration:
  host: postgresql
  port: 5432
  database: rlark_gateway
  user: gateway_migration
  password: gateway-migration-test-only
postgresql:
  enabled: true
  user: postgres
  password: postgres-bootstrap-test-only
`
}
