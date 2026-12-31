package component

import (
	"fmt"
	"strings"

	"github.com/rlinf/rlark/apps/rlarkadm/pkg/component/types"
)

// PostgreSQLBootstrapSQL provisions independent databases and accounts on a fresh instance.
// It never migrates an existing core database or copies snapshots between databases.
func PostgreSQLBootstrapSQL(cfg *types.DeployConfig) (string, error) {
	if cfg.Plane != types.PlaneControl {
		return "", fmt.Errorf("PostgreSQL bootstrap requires a control-plane configuration")
	}
	if err := cfg.ValidateDatabases(); err != nil {
		return "", err
	}
	identifier := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
	literal := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	var sql strings.Builder
	sql.WriteString("\\set ON_ERROR_STOP on\nSET standard_conforming_strings = on;\n")
	for _, pair := range [][2]*types.DBConfig{{cfg.DB, cfg.DBMigration}, {cfg.GatewayDB, cfg.GatewayDBMigration}} {
		runtime, migration := pair[0], pair[1]
		fmt.Fprintf(&sql, "CREATE ROLE %s LOGIN PASSWORD %s NOSUPERUSER NOCREATEDB NOCREATEROLE;\n", identifier(runtime.User), literal(runtime.Password))
		fmt.Fprintf(&sql, "CREATE ROLE %s LOGIN PASSWORD %s NOSUPERUSER NOCREATEDB NOCREATEROLE;\n", identifier(migration.User), literal(migration.Password))
		fmt.Fprintf(&sql, "CREATE DATABASE %s OWNER %s;\nREVOKE ALL ON DATABASE %s FROM PUBLIC;\nGRANT CONNECT ON DATABASE %s TO %s;\n", identifier(runtime.Database), identifier(migration.User), identifier(runtime.Database), identifier(runtime.Database), identifier(runtime.User))
		fmt.Fprintf(&sql, "\\connect %s\nSET standard_conforming_strings = on;\nALTER SCHEMA public OWNER TO %s;\nREVOKE ALL ON SCHEMA public FROM PUBLIC;\nGRANT USAGE ON SCHEMA public TO %s;\n", identifier(runtime.Database), identifier(migration.User), identifier(runtime.User))
		fmt.Fprintf(&sql, "ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO %s;\n", identifier(migration.User), identifier(runtime.User))
		fmt.Fprintf(&sql, "ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO %s;\n", identifier(migration.User), identifier(runtime.User))
		sql.WriteString("\\connect postgres\n")
	}
	if reader := cfg.NodeAllocationDB; reader != nil {
		role := identifier(reader.User)
		fmt.Fprintf(&sql, "SET standard_conforming_strings = on;\nCREATE ROLE %s LOGIN PASSWORD %s NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE;\n", role, literal(reader.Password))
		fmt.Fprintf(&sql, "ALTER ROLE %s SET default_transaction_read_only = on;\nGRANT CONNECT ON DATABASE %s TO %s;\n", role, identifier(reader.Database), role)
		fmt.Fprintf(&sql, "\\connect %s\nGRANT USAGE ON SCHEMA public TO %s;\n\\connect postgres\n", identifier(reader.Database), role)
	}
	if n := cfg.TenantNetwork; n != nil {
		w := n.Database
		role, database := identifier(w.User), identifier(w.Database)
		fmt.Fprintf(&sql, "CREATE ROLE %s LOGIN PASSWORD %s NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE;\n", role, literal(w.Password))
		fmt.Fprintf(&sql, "GRANT CONNECT ON DATABASE %s TO %s;\n\\connect %s\nGRANT USAGE ON SCHEMA public TO %s;\n", database, role, database, role)
	}
	return sql.String(), nil
}
