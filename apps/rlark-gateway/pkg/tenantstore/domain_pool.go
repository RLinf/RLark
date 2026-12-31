package tenantstore

import (
	"context"
	"database/sql"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

var domainWriterIdentifier = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// ConfigureDomainPool provisions /24 slots and the default-domain controller's
// database access after schema creation. Existing reservations survive upgrades.
func ConfigureDomainPool(ctx context.Context, db *sql.DB, cidr, writer string) error {
	if cidr == "" && writer == "" {
		return nil
	}
	if writer != "" && (writer == "public" || writer == "postgres" || strings.HasPrefix(writer, "pg_") || !domainWriterIdentifier.MatchString(writer)) {
		return fmt.Errorf("invalid tenant domain writer role")
	}
	var slots int
	if cidr != "" {
		p, err := netip.ParsePrefix(cidr)
		if err != nil || !p.Addr().Is4() || p != p.Masked() || p.Bits() < 16 || p.Bits() > 24 {
			return fmt.Errorf("tenant domain pool must be a canonical IPv4 prefix between /16 and /24")
		}
		slots = 1 << (24 - p.Bits())
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext('rlark.domain-cidr-pool.v1'))"); err != nil {
		return err
	}
	if slots > 0 {
		_, err := tx.ExecContext(ctx, `INSERT INTO domain_cidr_pool(cidr)
			SELECT set_masklen($1::cidr::inet + n::bigint * 256, 24)::cidr
			FROM generate_series(0, $2::integer - 1) AS n
			ON CONFLICT DO NOTHING`, cidr, slots)
		if err != nil {
			return fmt.Errorf("initialize default domain subnets: %w", err)
		}
	}
	if writer != "" {
		// PostgreSQL does not bind identifiers. The role is validated above.
		for _, grant := range []string{
			"GRANT SELECT (id, status, settings, revision, domain_conditions), UPDATE (settings, revision, updated_at, domain_conditions) ON tenants",
			"GRANT SELECT, UPDATE (assigned_tenant_id, assigned_at) ON domain_cidr_pool",
		} {
			if _, err := tx.ExecContext(ctx, grant+` TO "`+writer+`"`); err != nil {
				return fmt.Errorf("grant tenant domain controller access: %w", err)
			}
		}
	}
	return tx.Commit()
}
