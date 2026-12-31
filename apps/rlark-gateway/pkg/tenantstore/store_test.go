package tenantstore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/driver/pgdriver"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

// newTenancyStore starts a database initialized with the tenancy schema and
// returns the store under test.
func newTenancyStore(t *testing.T) *TenancyStore {
	t.Helper()
	sqlDB := startTenancyTestDB(t)
	if err := Initialize(context.Background(), sqlDB); err != nil {
		t.Fatalf("initialize tenancy schema: %v", err)
	}
	return NewTenancyStore(bun.NewDB(sqlDB, pgdialect.New()))
}

func mustCreateTenant(t *testing.T, s *TenancyStore, displayName, owner string) *tenant.Tenant {
	t.Helper()
	created, err := s.CreateTenant(context.Background(), tenant.Tenant{DisplayName: displayName}, owner)
	if err != nil {
		t.Fatalf("create tenant %s: %v", displayName, err)
	}
	return created
}

func TestTenancyStoreTenantCRUD(t *testing.T) {
	s := newTenancyStore(t)
	ctx := context.Background()

	created := mustCreateTenant(t, s, "Acme", "u-tenant-owner")
	if err := tenant.ValidateID(tenant.TenantIDPrefix, created.ID); err != nil {
		t.Errorf("created tenant ID %q invalid: %v", created.ID, err)
	}
	if created.Status != tenant.StatusActive || created.Revision != 1 {
		t.Errorf("created tenant = %+v, want Active revision 1", created)
	}

	// Creation includes the first Owner membership in the same transaction.
	members, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: created.ID})
	if err != nil {
		t.Fatalf("list memberships: %v", err)
	}
	if len(members) != 1 || members[0].SubjectID != "u-tenant-owner" ||
		members[0].Roles[0] != tenant.RoleTenantOwner {
		t.Errorf("first owner membership = %+v, want one TenantOwner for u-tenant-owner", members)
	}

	got, err := s.GetTenant(ctx, created.ID)
	if err != nil {
		t.Fatalf("get tenant: %v", err)
	}
	if got.DisplayName != "Acme" {
		t.Errorf("get tenant displayName = %q, want Acme", got.DisplayName)
	}
	if _, err := s.GetTenant(ctx, "te-0000000000000000"); !errors.Is(err, tenant.ErrNotFound) {
		t.Errorf("get missing tenant error = %v, want ErrNotFound", err)
	}

	// Update with the correct expected revision succeeds and bumps revision.
	updated, err := s.UpdateTenant(ctx, created.ID, func(tn *tenant.Tenant) error {
		tn.Description = "updated"
		tn.Settings = tenant.Settings{"suspendPolicy": tenant.SuspendPolicyStopRunning}
		return nil
	}, created.Revision)
	if err != nil {
		t.Fatalf("update tenant: %v", err)
	}
	if updated.Revision != created.Revision+1 || updated.Description != "updated" {
		t.Errorf("updated tenant = %+v, want revision %d and description 'updated'", updated, created.Revision+1)
	}
	if updated.Settings["suspendPolicy"] != tenant.SuspendPolicyStopRunning {
		t.Errorf("settings not persisted: %v", updated.Settings)
	}

	// A stale expected revision is rejected with ErrConflict.
	if _, err := s.UpdateTenant(ctx, created.ID, func(tn *tenant.Tenant) error {
		tn.Description = "stale"
		return nil
	}, created.Revision); !errors.Is(err, tenant.ErrConflict) {
		t.Errorf("stale-revision update error = %v, want ErrConflict", err)
	}

	// Invalid settings and invalid display names never reach the database.
	if _, err := s.UpdateTenant(ctx, created.ID, func(tn *tenant.Tenant) error {
		tn.Settings = tenant.Settings{"bogus": 1}
		return nil
	}, 0); !errors.Is(err, tenant.ErrInvalidArgument) {
		t.Errorf("invalid settings error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.CreateTenant(ctx, tenant.Tenant{DisplayName: "9bad"}, "u-tenant-owner"); !errors.Is(err, tenant.ErrInvalidArgument) {
		t.Errorf("invalid displayName error = %v, want ErrInvalidArgument", err)
	}

	// List supports status and case-insensitive substring filters.
	other := mustCreateTenant(t, s, "Beta", "u-tenant-owner")
	if _, err := s.TransitionStatus(ctx, other.ID, []tenant.Status{tenant.StatusActive}, tenant.StatusSuspended, "test", "u-admin"); err != nil {
		t.Fatalf("suspend tenant: %v", err)
	}
	active, err := s.ListTenants(ctx, tenant.ListTenantsOptions{Statuses: []tenant.Status{tenant.StatusActive}, Query: "acm"})
	if err != nil {
		t.Fatalf("list tenants: %v", err)
	}
	if len(active) != 1 || active[0].ID != created.ID {
		t.Errorf("filtered list = %+v, want only %s", active, created.ID)
	}

	// Transition from a disallowed current status fails.
	if _, err := s.TransitionStatus(ctx, other.ID, []tenant.Status{tenant.StatusActive}, tenant.StatusSuspended, "", "u-admin"); !errors.Is(err, tenant.ErrInvalidTransition) {
		t.Errorf("disallowed transition error = %v, want ErrInvalidTransition", err)
	}
}

func TestTenancyStoreDescriptionWrites(t *testing.T) {
	s := newTenancyStore(t)
	ctx := context.Background()
	limit := strings.Repeat("界", 200)
	long := limit + "🌿"
	input := tenant.Tenant{DisplayName: "Team", Description: long}
	if _, err := s.CreateTenant(ctx, input, "u-tenant-owner"); !errors.Is(err, tenant.ErrInvalidArgument) {
		t.Fatalf("create over the limit: %v", err)
	}
	input.Description = limit
	created, err := s.CreateTenant(ctx, input, "u-tenant-owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateTenant(ctx, created.ID, func(tn *tenant.Tenant) error {
		tn.Description = long
		return nil
	}, created.Revision); !errors.Is(err, tenant.ErrInvalidArgument) {
		t.Fatalf("edit over the limit: %v", err)
	}

	if _, err := s.db.ExecContext(ctx, "UPDATE tenants SET description = ? WHERE id = ?", long, created.ID); err != nil {
		t.Fatal(err)
	}
	updated, err := s.UpdateTenant(ctx, created.ID, func(tn *tenant.Tenant) error {
		tn.DisplayName = "Renamed"
		return nil
	}, created.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Description != long {
		t.Fatal("renaming the tenant changed its stored description")
	}
}

func TestTenancyStoreConcurrentRevisionUpdate(t *testing.T) {
	s := newTenancyStore(t)
	ctx := context.Background()
	created := mustCreateTenant(t, s, "Race", "u-tenant-owner")

	// Two concurrent updates with the same expected revision: exactly one
	// succeeds, the other observes ErrConflict.
	var wg sync.WaitGroup
	results := make([]error, 2)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.UpdateTenant(ctx, created.ID, func(tn *tenant.Tenant) error {
				tn.Description = "writer"
				return nil
			}, created.Revision)
			results[i] = err
		}(i)
	}
	wg.Wait()

	var ok, conflict int
	for _, err := range results {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, tenant.ErrConflict):
			conflict++
		default:
			t.Fatalf("unexpected concurrent update error: %v", err)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Errorf("concurrent updates: %d succeeded, %d conflicted; want exactly 1 and 1", ok, conflict)
	}
	got, err := s.GetTenant(ctx, created.ID)
	if err != nil {
		t.Fatalf("get tenant: %v", err)
	}
	if got.Revision != created.Revision+1 {
		t.Errorf("revision after race = %d, want %d", got.Revision, created.Revision+1)
	}
}

func TestTenancyStoreMemberships(t *testing.T) {
	s := newTenancyStore(t)
	ctx := context.Background()
	tn := mustCreateTenant(t, s, "Team", "u-tenant-owner")

	// Add a second member and list by tenant and by subject.
	member, err := s.UpsertMembership(ctx, tenant.Membership{
		TenantID: tn.ID, SubjectID: tenant.ReservedUserUserID, Roles: []string{tenant.RoleMember},
	}, tenant.ReservedAdminUserID)
	if err != nil {
		t.Fatalf("add member: %v", err)
	}
	bySubject, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{SubjectID: tenant.ReservedUserUserID})
	if err != nil {
		t.Fatalf("list by subject: %v", err)
	}
	// u-user is also seeded into the default tenant.
	if len(bySubject) != 2 {
		t.Errorf("memberships of u-user = %d, want 2", len(bySubject))
	}
	if _, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{}); !errors.Is(err, tenant.ErrInvalidArgument) {
		t.Errorf("unfiltered list error = %v, want ErrInvalidArgument", err)
	}

	// Upsert on an existing (tenant, subject) updates roles and bumps revision.
	promoted, err := s.UpsertMembership(ctx, tenant.Membership{
		TenantID: tn.ID, SubjectID: tenant.ReservedUserUserID, Roles: []string{tenant.RoleTenantOwner},
	}, tenant.ReservedAdminUserID)
	if err != nil {
		t.Fatalf("promote member: %v", err)
	}
	if promoted.ID != member.ID || promoted.Revision != member.Revision+1 || promoted.Roles[0] != tenant.RoleTenantOwner {
		t.Errorf("promoted membership = %+v, want same ID, revision+1, TenantOwner", promoted)
	}

	// With two owners, demoting one works; demoting the last fails.
	owners, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: tn.ID, SubjectID: "u-tenant-owner"})
	if err != nil || len(owners) != 1 {
		t.Fatalf("load owner membership: %v (%d)", err, len(owners))
	}
	if _, err := s.UpsertMembership(ctx, tenant.Membership{
		TenantID: tn.ID, SubjectID: "u-tenant-owner", Roles: []string{tenant.RoleViewer},
	}, "u-admin"); err != nil {
		t.Fatalf("demote first owner with another owner present: %v", err)
	}
	if _, err := s.UpsertMembership(ctx, tenant.Membership{
		TenantID: tn.ID, SubjectID: tenant.ReservedUserUserID, Roles: []string{tenant.RoleMember},
	}, "u-admin"); !errors.Is(err, tenant.ErrLastOwner) {
		t.Errorf("demote last owner error = %v, want ErrLastOwner", err)
	}

	// Removing the last owner fails; removing a non-owner physically deletes
	// the row.
	lastOwner, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: tn.ID, SubjectID: tenant.ReservedUserUserID})
	if err != nil || len(lastOwner) != 1 {
		t.Fatalf("load last owner membership: %v (%d)", err, len(lastOwner))
	}
	if err := s.DeleteMembership(ctx, tn.ID, lastOwner[0].ID, "u-admin"); !errors.Is(err, tenant.ErrLastOwner) {
		t.Errorf("remove last owner error = %v, want ErrLastOwner", err)
	}
	if err := s.DeleteMembership(ctx, tn.ID, owners[0].ID, "u-admin"); err != nil {
		t.Fatalf("remove non-owner member: %v", err)
	}
	remaining, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: tn.ID})
	if err != nil {
		t.Fatalf("list after delete: %v", err)
	}
	if len(remaining) != 1 || remaining[0].ID != lastOwner[0].ID {
		t.Errorf("memberships after delete = %+v, want only the last owner row", remaining)
	}
	if err := s.DeleteMembership(ctx, tn.ID, owners[0].ID, "u-admin"); !errors.Is(err, tenant.ErrNotFound) {
		t.Errorf("delete already-removed member error = %v, want ErrNotFound", err)
	}
}

func TestTenancyStoreUsageBindings(t *testing.T) {
	s := newTenancyStore(t)
	ctx := context.Background()
	tnA := mustCreateTenant(t, s, "TenantA", "u-tenant-owner")
	tnB := mustCreateTenant(t, s, "TenantB", "u-tenant-owner")

	// Two concurrent exclusive bindings on the same resource: exactly one
	// succeeds, the other observes ErrConflict from the partial unique index.
	var wg sync.WaitGroup
	results := make([]error, 2)
	ids := make([]string, 2)
	for i, tenantID := range []string{tnA.ID, tnB.ID} {
		wg.Add(1)
		go func(i int, tenantID string) {
			defer wg.Done()
			b, err := s.CreateUsageBinding(ctx, tenant.UsageBinding{
				ResourceKind: "Node", ResourceName: "node-1", TenantID: tenantID,
				BindingType: tenant.BindingTypeExclusive,
			})
			results[i] = err
			if b != nil {
				ids[i] = b.ID
			}
		}(i, tenantID)
	}
	wg.Wait()
	var ok, conflict int
	winner := ""
	for i, err := range results {
		switch {
		case err == nil:
			ok++
			winner = ids[i]
		case errors.Is(err, tenant.ErrConflict):
			conflict++
		default:
			t.Fatalf("unexpected concurrent binding error: %v", err)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("concurrent exclusive bindings: %d succeeded, %d conflicted; want exactly 1 and 1", ok, conflict)
	}

	// Releasing the exclusive binding makes the resource assignable again.
	// A cooperating dispatcher on another connection cannot acquire the shared
	// lock during the occupancy check. An inconclusive read preserves the binding.
	readFailure := errors.New("node observations unavailable")
	err := s.ReleaseNode(ctx, winner, func(ctx context.Context) error {
		var acquired bool
		if err := s.db.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock_shared(hashtext('rlark.node-scheduling.v1'))").Scan(&acquired); err != nil {
			return err
		}
		if acquired {
			t.Error("shared scheduling lock acquired during the occupancy check")
		}
		return readFailure
	})
	if !errors.Is(err, readFailure) {
		t.Fatalf("failed occupancy read: %v", err)
	}
	if err := s.ReleaseNode(ctx, winner, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("retry node release: %v", err)
	}
	reassigned, err := s.CreateUsageBinding(ctx, tenant.UsageBinding{
		ResourceKind: "Node", ResourceName: "node-1", TenantID: tnB.ID,
		BindingType: tenant.BindingTypeExclusive,
	})
	if err != nil {
		t.Fatalf("reassign after release: %v", err)
	}
	if reassigned.TenantID != tnB.ID {
		t.Errorf("reassigned binding tenant = %s, want %s", reassigned.TenantID, tnB.ID)
	}
	if err := s.DeleteUsageBinding(ctx, winner); !errors.Is(err, tenant.ErrNotFound) {
		t.Errorf("double release error = %v, want ErrNotFound", err)
	}

	// Shared bindings on one resource are allowed for multiple tenants, but a
	// duplicate (resource, tenant) pair conflicts.
	for _, tenantID := range []string{tnA.ID, tnB.ID} {
		if _, err := s.CreateUsageBinding(ctx, tenant.UsageBinding{
			ResourceKind: "Domain", ResourceName: "dom-1", TenantID: tenantID,
			BindingType: tenant.BindingTypeShared,
		}); err != nil {
			t.Fatalf("create shared binding for %s: %v", tenantID, err)
		}
	}
	if _, err := s.CreateUsageBinding(ctx, tenant.UsageBinding{
		ResourceKind: "Domain", ResourceName: "dom-1", TenantID: tnA.ID,
		BindingType: tenant.BindingTypeShared,
	}); !errors.Is(err, tenant.ErrConflict) {
		t.Errorf("duplicate shared binding error = %v, want ErrConflict", err)
	}

	listed, err := s.ListUsageBindings(ctx, tenant.ListUsageBindingsOptions{ResourceKind: "Domain", ResourceName: "dom-1"})
	if err != nil {
		t.Fatalf("list bindings: %v", err)
	}
	if len(listed) != 2 {
		t.Errorf("shared bindings on dom-1 = %d, want 2", len(listed))
	}
}

func TestNodeSchedulingGrants(t *testing.T) {
	s := newTenancyStore(t)
	ctx := t.Context()
	owner := tenant.DefaultID
	other := mustCreateTenant(t, s, "Other", "u-tenant-owner").ID
	create := func(name, id string, kind tenant.BindingType, op string, expiry *time.Time) string {
		t.Helper()
		b, err := s.CreateUsageBinding(ctx, tenant.UsageBinding{ResourceKind: "Node", ResourceName: name, TenantID: id, BindingType: kind, AllowedOperations: []string{op}, ExpiresAt: expiry})
		require.NoError(t, err)
		return b.ID
	}
	check := func(want map[string]bool) {
		t.Helper()
		got, err := s.NodeSchedulingGrants(ctx, owner)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	_, err := s.NodeSchedulingGrants(ctx, "")
	require.ErrorIs(t, err, tenant.ErrInvalidArgument)
	expired := time.Now().Add(-time.Hour)
	create("expired", owner, tenant.BindingTypeShared, tenant.BindingOperationSchedule, &expired)
	create("read", owner, tenant.BindingTypeShared, tenant.BindingOperationUse, nil)
	create("foreign", other, tenant.BindingTypeShared, tenant.BindingOperationSchedule, nil)
	create("blocked", owner, tenant.BindingTypeShared, tenant.BindingOperationSchedule, nil)
	reservation := create("blocked", other, tenant.BindingTypeExclusive, tenant.BindingOperationUse, nil)
	check(map[string]bool{})
	create("shared", owner, tenant.BindingTypeShared, tenant.BindingOperationSchedule, nil)
	create("shared", other, tenant.BindingTypeShared, tenant.BindingOperationSchedule, nil)
	create("own", owner, tenant.BindingTypeExclusive, tenant.BindingOperationSchedule, nil)
	check(map[string]bool{"shared": true, "own": true})
	require.NoError(t, s.DeleteUsageBinding(ctx, reservation))
	check(map[string]bool{"shared": true, "own": true, "blocked": true})
}

func TestExclusiveNodeAllocationWaitsForDispatch(t *testing.T) {
	s := newTenancyStore(t)
	ctx := t.Context()
	binding := tenant.UsageBinding{ResourceKind: "Node", ResourceName: "worker", TenantID: tenant.DefaultID, BindingType: tenant.BindingTypeExclusive}

	// Hold the dispatch lock on one connection while Gateway allocates on another.
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, dispatch bun.Tx) error {
		if _, err := dispatch.ExecContext(ctx, "SELECT pg_advisory_xact_lock_shared(hashtext('rlark.node-scheduling.v1'))"); err != nil {
			return err
		}
		return s.db.RunInTx(ctx, nil, func(ctx context.Context, writer bun.Tx) error {
			if _, err := writer.ExecContext(ctx, "SET LOCAL lock_timeout = '250ms'"); err != nil {
				return err
			}
			_, err := NewTenancyStore(writer).CreateUsageBinding(ctx, binding)
			var lockErr pgdriver.Error
			if !errors.As(err, &lockErr) || lockErr.Field('C') != "55P03" {
				return fmt.Errorf("expected PostgreSQL lock timeout during dispatch, got %v", err)
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	// Once dispatch completes, a retry succeeds. Until that grant commits, a
	// second dispatcher cannot read the old projection and start another Task.
	err = s.db.RunInTx(ctx, nil, func(ctx context.Context, writer bun.Tx) error {
		if _, err := NewTenancyStore(writer).CreateUsageBinding(ctx, binding); err != nil {
			return err
		}
		var acquired bool
		if err := s.db.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock_shared(hashtext('rlark.node-scheduling.v1'))").Scan(&acquired); err != nil {
			return err
		}
		if acquired {
			return errors.New("dispatch acquired the shared lock before the allocation committed")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTenancyStorePreferences(t *testing.T) {
	s := newTenancyStore(t)
	ctx := context.Background()

	if _, err := s.Preferences(ctx, tenant.ReservedUserUserID); !errors.Is(err, tenant.ErrNotFound) {
		t.Errorf("missing preferences error = %v, want ErrNotFound", err)
	}

	// SetLastTenant inserts on first use and updates on subsequent calls.
	if err := s.SetLastTenant(ctx, tenant.ReservedUserUserID, tenant.DefaultID); err != nil {
		t.Fatalf("set last tenant (insert): %v", err)
	}
	if err := s.SetLastTenant(ctx, tenant.ReservedUserUserID, "te-0123456789abcdef"); err != nil {
		t.Fatalf("set last tenant (update): %v", err)
	}
	prefs, err := s.Preferences(ctx, tenant.ReservedUserUserID)
	if err != nil {
		t.Fatalf("get preferences: %v", err)
	}
	if prefs.LastTenantID != "te-0123456789abcdef" {
		t.Errorf("lastTenantId = %q, want te-0123456789abcdef", prefs.LastTenantID)
	}
}

func TestTenancyStoreMembershipFilters(t *testing.T) {
	s := newTenancyStore(t)
	ctx := context.Background()
	tn := mustCreateTenant(t, s, "Team", "u-tenant-owner")

	mustInsertUser(t, s, "u-3333333333333333", "alice", "user")
	mustInsertUser(t, s, "u-4444444444444444", "bob", "user")
	for _, m := range []struct {
		subject string
		role    string
	}{
		{tenant.ReservedUserUserID, tenant.RoleMember},
		{"u-3333333333333333", tenant.RoleViewer},
		{"u-4444444444444444", tenant.RoleTenantAdmin},
	} {
		if _, err := s.UpsertMembership(ctx, tenant.Membership{
			TenantID: tn.ID, SubjectID: m.subject, SubjectType: tenant.SubjectTypeUser,
			Roles: []string{m.role},
		}, tenant.ReservedAdminUserID); err != nil {
			t.Fatalf("add %s: %v", m.subject, err)
		}
	}

	// Search matches the username case-insensitively.
	found, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: tn.ID, Search: "ALI"})
	if err != nil {
		t.Fatalf("list with search: %v", err)
	}
	if len(found) != 1 || found[0].SubjectID != "u-3333333333333333" {
		t.Errorf("search result = %+v, want only alice", found)
	}
	// Search also matches the display name.
	renamed := new(UserModel)
	if err := s.db.NewSelect().Model(renamed).Where("usr.id = ?", "u-4444444444444444").Scan(ctx); err != nil {
		t.Fatalf("load bob: %v", err)
	}
	renamed.DisplayName = "Robert"
	if _, err := s.db.NewUpdate().Model(renamed).Column("display_name").WherePK().Exec(ctx); err != nil {
		t.Fatalf("rename bob: %v", err)
	}
	if found, err = s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: tn.ID, Search: "rob"}); err != nil {
		t.Fatalf("list with display-name search: %v", err)
	}
	if len(found) != 1 || found[0].SubjectID != "u-4444444444444444" {
		t.Errorf("display-name search result = %+v, want only bob", found)
	}

	// Role filters select exactly the memberships holding the role.
	for _, role := range []string{tenant.RoleTenantOwner, tenant.RoleTenantAdmin, tenant.RoleMember, tenant.RoleViewer} {
		found, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: tn.ID, Role: role})
		if err != nil {
			t.Fatalf("list with role %s: %v", role, err)
		}
		if len(found) != 1 || !slices.Contains(found[0].Roles, role) {
			t.Errorf("role filter %s = %+v, want exactly one holder", role, found)
		}
	}
	if found, err = s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: tn.ID}); err != nil || len(found) != 4 {
		t.Errorf("unfiltered tenant listing = %d memberships, %v; want 4", len(found), err)
	}

	// A filter combination with no match returns an empty, non-nil result.
	if found, err = s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: tn.ID, Search: "nobody"}); err != nil {
		t.Fatalf("list with unmatched search: %v", err)
	}
	if len(found) != 0 {
		t.Errorf("unmatched search = %+v, want empty", found)
	}
}

func TestTenancyStoreAdministrativeMemberLimit(t *testing.T) {
	s := newTenancyStore(t)
	ctx := context.Background()
	tn := mustCreateTenant(t, s, "Team", "u-tenant-owner")

	// The owner consumes one administrative slot; fill the rest with TenantAdmin.
	for i := 1; i < tenant.MaxTenantAdmins; i++ {
		subject := fmt.Sprintf("u-adm%d", i)
		mustInsertUser(t, s, subject, fmt.Sprintf("adm%d", i), "user")
		if _, err := s.UpsertMembership(ctx, tenant.Membership{
			TenantID: tn.ID, SubjectID: subject, SubjectType: tenant.SubjectTypeUser,
			Roles: []string{tenant.RoleTenantAdmin},
		}, tenant.ReservedAdminUserID); err != nil {
			t.Fatalf("add administrative member %d: %v", i, err)
		}
	}

	// One more administrative member exceeds the budget.
	mustInsertUser(t, s, "u-adm99", "adm99", "user")
	if _, err := s.UpsertMembership(ctx, tenant.Membership{
		TenantID: tn.ID, SubjectID: "u-adm99", SubjectType: tenant.SubjectTypeUser,
		Roles: []string{tenant.RoleTenantAdmin},
	}, tenant.ReservedAdminUserID); !errors.Is(err, tenant.ErrAdminLimit) {
		t.Errorf("exceeding the budget error = %v, want ErrAdminLimit", err)
	}

	// Re-writing an existing administrative member does not count against
	// itself, so a no-op update still succeeds.
	if _, err := s.UpsertMembership(ctx, tenant.Membership{
		TenantID: tn.ID, SubjectID: "u-adm1", SubjectType: tenant.SubjectTypeUser,
		Roles: []string{tenant.RoleTenantAdmin, tenant.RoleMember},
	}, tenant.ReservedAdminUserID); err != nil {
		t.Fatalf("update existing administrative member: %v", err)
	}

	// A non-administrative role is not limited by the budget.
	if _, err := s.UpsertMembership(ctx, tenant.Membership{
		TenantID: tn.ID, SubjectID: "u-adm99", SubjectType: tenant.SubjectTypeUser,
		Roles: []string{tenant.RoleMember},
	}, tenant.ReservedAdminUserID); err != nil {
		t.Fatalf("add member beyond the administrative budget: %v", err)
	}
}

func TestTenancyStoreExcludesPlatformOperators(t *testing.T) {
	s := newTenancyStore(t)
	ctx := context.Background()
	const owner, operator = "u-admin-team", "u-operator-two"
	mustInsertUser(t, s, owner, "adminTeam", "user")
	mustInsertUser(t, s, operator, "operations", "admin")
	tn := mustCreateTenant(t, s, "Research", owner)
	// These were legal writes on older deployments. They must be ineffective
	// even on a tenant other than default, without deleting its history.
	for _, subject := range []string{operator, tenant.ReservedAdminUserID} {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO tenant_memberships (id,tenant_id,subject_id,subject_type,roles,status,created_at,updated_at)
			VALUES (?, ?, ?, 'User', ARRAY['TenantOwner'], 'Active', now()-interval '1 day',now())`, "legacy-"+subject, tn.ID, subject); err != nil {
			t.Fatal(err)
		}
		for _, actor := range []string{owner, operator, ""} {
			_, err := s.UpsertMembership(ctx, tenant.Membership{TenantID: tn.ID, SubjectID: subject, Roles: []string{tenant.RoleTenantOwner}}, actor)
			if !errors.Is(err, tenant.ErrProtectedSubject) {
				t.Fatalf("assign operator %s by %q: %v", subject, actor, err)
			}
		}
		if _, err := s.CreateTenant(ctx, tenant.Tenant{DisplayName: "InvalidOwner"}, subject); !errors.Is(err, tenant.ErrProtectedSubject) {
			t.Fatalf("create with operator %s: %v", subject, err)
		}
		if ids, err := s.ListTenantIDsBySubject(ctx, subject); err != nil || len(ids) != 0 {
			t.Fatalf("operator tenants: %v, %v", ids, err)
		}
	}
	if ts, err := s.ListTenants(ctx, tenant.ListTenantsOptions{Query: "InvalidOwner"}); err != nil || len(ts) != 0 {
		t.Fatalf("rejected tenant persisted: %v %v", ts, err)
	}
	got, err := s.GetTenant(ctx, tn.ID)
	if err != nil || got.OwnerUsername != "adminTeam" {
		t.Fatalf("owner = %+v, %v", got, err)
	}
	members, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: tn.ID})
	if err != nil || len(members) != 1 || members[0].SubjectID != owner {
		t.Fatalf("members = %v, %v", members, err)
	}
	if err := s.DeleteMembership(ctx, tn.ID, members[0].ID, operator); !errors.Is(err, tenant.ErrLastOwner) {
		t.Fatalf("demote last real owner: %v", err)
	}
	for i := 1; i < tenant.MaxTenantAdmins; i++ {
		if _, err := s.UpsertMembership(ctx, tenant.Membership{TenantID: tn.ID, SubjectID: fmt.Sprintf("user-%d", i), Roles: []string{tenant.RoleTenantAdmin}}, operator); err != nil {
			t.Fatalf("add tenant administrator: %v", err)
		}
	}
	overview, err := s.WithWorkloadCounter(fakeWorkloadCounter{}).TenantOverview(ctx, tn.ID)
	if err != nil || overview.MembersTotal != tenant.MaxTenantAdmins || overview.MembersByRole[tenant.RoleTenantOwner] != 1 {
		t.Fatalf("overview = %+v, %v", overview, err)
	}
}

func TestLocalAccountProvisioningIsAtomic(t *testing.T) {
	s := newTenancyStore(t)
	ctx := context.Background()
	a, err := s.CreateTenantWithAccount(ctx, tenant.Tenant{DisplayName: "R3Acme"}, "r3owner", "hash")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateTenantWithAccount(ctx, tenant.Tenant{DisplayName: "r3acme"}, "orphan", "hash")
	if !errors.Is(err, tenant.ErrConflict) {
		t.Fatalf("duplicate tenant: %v", err)
	}
	if _, err = s.GetUserByUsername(ctx, "orphan"); !errors.Is(err, tenant.ErrNotFound) {
		t.Fatalf("account survived failed provisioning: %v", err)
	}
	members, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: a.ID})
	if err != nil || len(members) != 1 || members[0].Username != "r3owner" {
		t.Fatalf("membership projection: %v %v", members, err)
	}
	if err := s.RenameAccount(ctx, members[0].SubjectID, a.ID, "newowner"); err != nil {
		t.Fatal(err)
	}
	if row, _, err := s.GetTenantLoginUser(ctx, "newowner", a.ID); err != nil || row.UsernameChangedAt == nil || row.ID != members[0].SubjectID {
		t.Fatal("rename timestamp and identity", err)
	}
	member, err := s.CreateMemberWithAccount(ctx, tenant.Membership{TenantID: a.ID, Roles: []string{tenant.RoleMember}}, members[0].SubjectID, "newmember", "member-hash")
	require.NoError(t, err)
	for _, subjectID := range []string{members[0].SubjectID, member.SubjectID} {
		cred, err := s.GetCredential(ctx, subjectID)
		require.NoError(t, err)
		require.False(t, cred.MustChangePassword, "new account %s must be able to enter the workspace", subjectID)
	}
}

func TestTenantAdminLoginIsolation(t *testing.T) {
	s := newTenancyStore(t)
	ctx := t.Context()
	const hashA, hashB = "credential-alpha", "credential-beta"
	// An administrator provisioned by an earlier release has no login_tenant_id.
	mustInsertUser(t, s, "u-legacy", "test3", "user")
	legacy := mustCreateTenant(t, s, "LegacyTeam", "u-legacy")
	require.NoError(t, s.SetCredential(ctx, "u-legacy", hashA, true))
	mustInsertUser(t, s, "u-regular", "regular", "user")
	_, err := s.CreateTenantWithAccount(ctx, tenant.Tenant{DisplayName: "Other"}, "regular", hashB)
	require.NoError(t, err)

	a, err := s.CreateTenantWithAccount(ctx, tenant.Tenant{DisplayName: "Alpha"}, "test3", hashA)
	require.NoError(t, err)
	b, err := s.CreateTenantWithAccount(ctx, tenant.Tenant{DisplayName: "Beta"}, "test3", hashB)
	require.NoError(t, err)
	ua, tenantA, err := s.GetTenantLoginUser(ctx, "test3", a.DisplayName)
	require.NoError(t, err)
	ub, tenantB, err := s.GetTenantLoginUser(ctx, "test3", b.ID)
	require.NoError(t, err)
	require.Equal(t, a.ID, tenantA)
	require.Equal(t, b.ID, tenantB)
	require.NotEqual(t, ua.ID, ub.ID)
	original, _, err := s.GetTenantLoginUser(ctx, "test3", legacy.DisplayName)
	require.NoError(t, err)
	require.Equal(t, "u-legacy", original.ID)
	dir, err := s.GetUserByUsername(ctx, "test3")
	require.NoError(t, err)
	require.Equal(t, original.ID, dir.ID)
	require.NotEqual(t, ua.Username, ub.Username)
	_, err = s.ResolveLegacyUsername(ctx, "test3")
	require.ErrorIs(t, err, tenant.ErrAmbiguousUsername)
	_, err = s.CreateTenantWithAccount(ctx, tenant.Tenant{DisplayName: "bETA"}, "unused", hashA)
	require.ErrorIs(t, err, tenant.ErrTenantNameTaken)
	_, err = s.GetUserByUsername(ctx, "unused")
	require.ErrorIs(t, err, tenant.ErrNotFound)
	m := tenant.Membership{TenantID: b.ID, Roles: []string{tenant.RoleMember}}
	_, err = s.CreateMemberWithAccount(ctx, m, "tester", "test3", hashA)
	require.ErrorIs(t, err, tenant.ErrUsernameTaken)
	m.SubjectID = original.ID
	_, err = s.CreateMembership(ctx, m, "tester")
	require.ErrorIs(t, err, tenant.ErrUsernameTaken)
	require.NoError(t, s.SetCredential(ctx, ua.ID, "changed-alpha", false))
	changed, err := s.GetCredential(ctx, ua.ID)
	require.NoError(t, err)
	require.Equal(t, "changed-alpha", changed.PasswordHash)
	require.False(t, changed.MustChangePassword)
	other, err := s.GetCredential(ctx, ub.ID)
	require.NoError(t, err)
	require.Equal(t, hashB, other.PasswordHash)
	require.False(t, other.MustChangePassword)
}

func TestUserAliasIsLocalToTheTenant(t *testing.T) {
	s := newTenancyStore(t)
	ctx := t.Context()
	a := mustCreateTenant(t, s, "Alpha", "u-owner")
	m := tenant.Membership{TenantID: a.ID, Roles: []string{tenant.RoleMember}}
	member, err := s.CreateMemberWithAccount(ctx, m, "u-owner", "user", "alpha")
	require.NoError(t, err)
	require.Equal(t, "user", member.Username)
	require.NotEqual(t, tenant.ReservedUserUserID, member.SubjectID)

	b, err := s.CreateTenantWithAccount(ctx, tenant.Tenant{DisplayName: "Beta"}, "user", "beta")
	require.NoError(t, err)
	owner, _, err := s.GetTenantLoginUser(ctx, "user", b.ID)
	require.NoError(t, err)
	require.NotEqual(t, member.SubjectID, owner.ID)
	require.NotEqual(t, tenant.ReservedUserUserID, owner.ID)
	directory, err := s.GetUserByUsername(ctx, "user")
	require.NoError(t, err)
	require.Equal(t, tenant.ReservedUserUserID, directory.ID)
	_, err = s.ResolveLegacyUsername(ctx, "user")
	require.ErrorIs(t, err, tenant.ErrAmbiguousUsername)

	before, err := s.ListUsers(ctx)
	require.NoError(t, err)
	for _, tc := range []struct{ tenantID, name string }{
		{a.ID, "user"}, {tenant.DefaultID, "user"}, {a.ID, "admin"},
	} {
		m.TenantID = tc.tenantID
		_, err := s.CreateMemberWithAccount(ctx, m, "u-owner", tc.name, "duplicate")
		require.ErrorIs(t, err, tenant.ErrUsernameTaken)
	}
	after, err := s.ListUsers(ctx)
	require.NoError(t, err)
	require.Equal(t, before, after)
	for qualifier, id := range map[string]string{a.DisplayName: member.SubjectID, tenant.DefaultID: tenant.ReservedUserUserID} {
		u, _, err := s.GetTenantLoginUser(ctx, "user", qualifier)
		require.NoError(t, err)
		require.Equal(t, id, u.ID)
	}
	require.ErrorIs(t, s.RenameAccount(ctx, member.SubjectID, "", "user"), tenant.ErrUsernameTaken)
	require.ErrorIs(t, s.RenameAccount(ctx, tenant.ReservedUserUserID, tenant.DefaultID, "other"), tenant.ErrProtectedSubject)
	require.NoError(t, s.RenameAccount(ctx, member.SubjectID, a.ID, "user"))
}

func TestMembershipNamesAndRenameCooldown(t *testing.T) {
	s := newTenancyStore(t)
	ctx := t.Context()
	mustInsertUser(t, s, "u-existing", "directory", "user")
	a := mustCreateTenant(t, s, "Alpha", "u-existing")
	b := mustCreateTenant(t, s, "Beta", "u-existing")
	member := tenant.Membership{TenantID: a.ID, Roles: []string{tenant.RoleMember}}
	aMember, err := s.CreateMemberWithAccount(ctx, member, "u-existing", "junior", "hash-a")
	require.NoError(t, err)
	member.TenantID = b.ID
	bMember, err := s.CreateMemberWithAccount(ctx, member, "u-existing", "junior", "hash-b")
	require.NoError(t, err)
	require.NotEqual(t, aMember.SubjectID, bMember.SubjectID)
	require.Equal(t, aMember.Username, bMember.Username)

	require.ErrorIs(t, s.RenameAccount(ctx, "u-existing", a.ID, "junior"), tenant.ErrUsernameTaken)
	require.ErrorIs(t, s.RenameAccount(ctx, bMember.SubjectID, a.ID, "another"), tenant.ErrNotFound)
	require.NoError(t, s.RenameAccount(ctx, "u-existing", a.ID, "alphaLead"))
	require.NoError(t, s.RenameAccount(ctx, "u-existing", a.ID, "alphaLead"))
	require.ErrorIs(t, s.RenameAccount(ctx, "u-existing", b.ID, "betaLead"), tenant.ErrConflict)
	require.ErrorIs(t, s.RenameAccount(ctx, "u-existing", "", "global"), tenant.ErrConflict)
	_, _, err = s.GetTenantLoginUser(ctx, "directory", a.ID)
	require.ErrorIs(t, err, tenant.ErrNotFound)
	u, _, err := s.GetTenantLoginUser(ctx, "alphaLead", a.ID)
	require.NoError(t, err)
	require.Equal(t, "u-existing", u.ID)
	require.Equal(t, "directory", u.Username)
	_, err = s.ResolveLegacyUsername(ctx, "alphaLead")
	require.ErrorIs(t, err, tenant.ErrNotFound)
	dir, err := s.ResolveLegacyUsername(ctx, "directory")
	require.NoError(t, err)
	require.Equal(t, u.ID, dir.ID)
	require.NotNil(t, u.UsernameChangedAt)
	u, _, err = s.GetTenantLoginUser(ctx, "directory", b.ID)
	require.NoError(t, err)
	require.Equal(t, "u-existing", u.ID)
	updated, err := s.GetTenant(ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, "alphaLead", updated.OwnerUsername)
	found, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: a.ID, Search: "AlPhA"})
	require.NoError(t, err)
	require.Len(t, found, 1)
	require.Equal(t, "alphaLead", found[0].Username)
	_, err = s.db.ExecContext(ctx, "UPDATE users SET username_changed_at=now()-interval '8 days' WHERE id='u-existing'")
	require.NoError(t, err)
	require.NoError(t, s.RenameAccount(ctx, "u-existing", "", "global"))
	_, err = s.GetUserByUsername(ctx, "directory")
	require.ErrorIs(t, err, tenant.ErrNotFound)
	u, _, err = s.GetTenantLoginUser(ctx, "directory", b.ID)
	require.NoError(t, err)
	require.Equal(t, "global", u.Username)
}

func TestDeletedLocalAccountCannotAcquireNamedMembership(t *testing.T) {
	store := newTenancyStore(t)
	ctx := t.Context()
	_, err := store.db.ExecContext(ctx, `INSERT INTO users (id, username, platform_role, status, created_at, updated_at)
	VALUES ('u-former', 'former', 'user', 'Deleted', now(), now())`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.CreateMembership(ctx, tenant.Membership{TenantID: tenant.DefaultID, SubjectID: "u-former", Username: "alias", Roles: []string{tenant.RoleMember}}, tenant.ReservedAdminUserID)
	if !errors.Is(err, tenant.ErrConflict) {
		t.Fatalf("expected deleted-account conflict, got %v", err)
	}
}
