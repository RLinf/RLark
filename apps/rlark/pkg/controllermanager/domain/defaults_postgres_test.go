package domain

import (
	"database/sql"
	"errors"
	"os"
	"testing"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/uptrace/bun/driver/pgdriver"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// Uses connection-local temporary tables so it can run against a shared test database.
func TestTenantDefaultDomainProvisioningPostgres(t *testing.T) {
	dsn := os.Getenv("RLARK_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set RLARK_TEST_POSTGRES_DSN to run the PostgreSQL reconciliation test")
	}
	ctx := t.Context()
	store := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	store.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = store.Close() })
	exec := func(q string) {
		t.Helper()
		if _, err := store.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TEMP TABLE tenants (id text PRIMARY KEY, status text, settings jsonb DEFAULT '{}', domain_conditions jsonb DEFAULT '[]', revision bigint DEFAULT 1, updated_at timestamptz)`)
	exec(`CREATE TEMP TABLE domain_cidr_pool(cidr cidr PRIMARY KEY, assigned_tenant_id text UNIQUE, assigned_at timestamptz)`)
	exec(`INSERT INTO tenants(id,status) VALUES ('default','Active'),('te-a','Active'),('te-b','Suspended')`)
	k := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(&api.Domain{
		ObjectMeta: metav1.ObjectMeta{Name: "lab"}, Spec: api.DomainSpec{CIDR: "10.241.0.0/24"},
	}).Build()
	controller := func() *Defaults {
		t.Helper()
		d, err := NewDefaults(k, k, "", "10.240.0.0/24")
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	check := func(id, reason, domainID string, revision int) {
		t.Helper()
		var gotReason, gotID string
		var gotRev int
		if err := store.QueryRowContext(ctx, `SELECT COALESCE(domain_conditions->0->>'reason',''),COALESCE(settings->>'defaultDomain',''),revision FROM tenants WHERE id=$1`, id).Scan(&gotReason, &gotID, &gotRev); err != nil || gotReason != reason || gotID != domainID || gotRev != revision {
			t.Fatalf("%s has %q %q rev %d: %v", id, gotReason, gotID, gotRev, err)
		}
	}
	d := controller()
	if err := d.sync(ctx, store); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("empty pool: %v", err)
	}
	check("te-a", "PoolExhausted", "", 2)
	check("default", "PoolExhausted", "", 2)
	exec(`INSERT INTO domain_cidr_pool(cidr) VALUES ('10.241.0.0/24'),('10.241.1.0/24'),('10.241.2.0/24'),('10.241.3.0/24')`)
	if err := d.sync(ctx, store); err != nil {
		t.Fatal(err)
	}
	check("te-a", "Provisioned", "dm-default-te-a", 3)
	check("default", "Provisioned", "dm-default-default", 3)
	check("te-b", "", "", 1)
	exec(`INSERT INTO tenants(id,status) VALUES ('te-new','Active')`)
	if err := controller().sync(ctx, store); err != nil {
		t.Fatal(err)
	}
	check("te-a", "Provisioned", "dm-default-te-a", 3)
	check("default", "Provisioned", "dm-default-default", 3)
	check("te-new", "Provisioned", "dm-default-te-new", 2)
	for id, want := range map[string]string{"default": "10.241.1.0/24", "te-a": "10.241.2.0/24", "te-new": "10.241.3.0/24"} {
		var obj api.Domain
		name := "dm-default-" + id
		if err := k.Get(ctx, client.ObjectKey{Name: name}, &obj); err != nil || obj.Spec.CIDR != want || obj.Spec.ID != name || obj.Labels[tenant.IDLabel] != id {
			t.Fatalf("domain for %s: %v %v", id, obj.Spec, err)
		}
	}

	// A malformed tenant domain still owns its reserved slot. An unrelated
	// malformed Domain can also retain an address from its previous generation.
	var broken api.Domain
	if err := k.Get(ctx, client.ObjectKey{Name: "dm-default-te-a"}, &broken); err != nil {
		t.Fatal(err)
	}
	broken.Spec.CIDR = "invalid"
	if err := k.Update(ctx, &broken); err != nil {
		t.Fatal(err)
	}
	legacy := &api.Domain{
		ObjectMeta: metav1.ObjectMeta{Name: "legacy", Generation: 2},
		Spec:       api.DomainSpec{CIDR: "invalid"},
		Status:     api.DomainStatus{ObservedGeneration: 1, IPAllocations: []api.DomainIPAllocation{{IP: "10.241.4.12"}}},
	}
	if err := k.Create(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO tenants(id,status) VALUES ('te-next','Active')`)
	exec(`INSERT INTO domain_cidr_pool(cidr) VALUES ('10.241.4.0/24'),('10.241.5.0/24')`)
	if err := controller().sync(ctx, store); !errors.Is(err, errDefaultCIDRConflict) {
		t.Fatalf("missing domain conflict: %v", err)
	}
	check("te-a", "DomainUnavailable", "dm-default-te-a", 4)
	check("te-next", "Provisioned", "dm-default-te-next", 2)
	var next api.Domain
	if err := k.Get(ctx, client.ObjectKey{Name: "dm-default-te-next"}, &next); err != nil || next.Spec.CIDR != "10.241.5.0/24" {
		t.Fatalf("expected free subnet, got %q: %v", next.Spec.CIDR, err)
	}
	broken.Spec.CIDR = "10.241.2.0/24"
	if err := k.Update(ctx, &broken); err != nil {
		t.Fatal(err)
	}
	if err := controller().sync(ctx, store); err != nil {
		t.Fatal(err)
	}
	check("te-a", "Provisioned", "dm-default-te-a", 5)
	check("te-next", "Provisioned", "dm-default-te-next", 2)

	// Even a conflict with the platform prefix must stay local to that
	// prefix. The platform reservation remains unavailable to the pool.
	legacy.Status.IPAllocations = append(legacy.Status.IPAllocations, api.DomainIPAllocation{IP: "10.240.0.8"})
	if err := k.Update(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO tenants(id,status) VALUES ('te-free','Active')`)
	exec(`INSERT INTO domain_cidr_pool(cidr) VALUES ('10.240.0.0/24'),('10.241.6.0/24')`)
	if err := controller().sync(ctx, store); !errors.Is(err, errDefaultCIDRConflict) {
		t.Fatalf("missing platform CIDR conflict: %v", err)
	}
	check("te-free", "Provisioned", "dm-default-te-free", 2)
	var free api.Domain
	if err := k.Get(ctx, client.ObjectKey{Name: "dm-default-te-free"}, &free); err != nil || free.Spec.CIDR != "10.241.6.0/24" {
		t.Fatalf("expected free subnet, got %q: %v", free.Spec.CIDR, err)
	}
}
