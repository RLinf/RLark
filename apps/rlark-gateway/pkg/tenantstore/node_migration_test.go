package tenantstore

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/driver/pgdriver"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

func TestHistoricalDefaultNodeAllocations(t *testing.T) {
	s := newTenancyStore(t)
	ctx := t.Context()
	other := mustCreateTenant(t, s, "Other", "other-owner")
	add := func(name, owner string, kind tenant.BindingType) *tenant.UsageBinding {
		b, err := s.CreateUsageBinding(ctx, tenant.UsageBinding{
			TenantID: owner, ResourceKind: "Node", ResourceName: name, BindingType: kind,
			AllowedOperations: []string{tenant.BindingOperationUse},
		})
		require.NoError(t, err)
		return b
	}
	preserved := add("other-allocation", other.ID, tenant.BindingTypeShared)
	released := add("released-before-upgrade", other.ID, tenant.BindingTypeExclusive)
	require.NoError(t, s.DeleteUsageBinding(ctx, released.ID))
	current := add("existing-default", tenant.DefaultID, tenant.BindingTypeShared)
	var createdAt time.Time
	require.NoError(t, s.db.QueryRowContext(ctx, "SELECT created_at FROM tenants WHERE id = ?", tenant.DefaultID).Scan(&createdAt))

	outage := errors.New("could not list Nodes")
	err := s.ImportDefaultNodeGrants(ctx, func(context.Context, time.Time) ([]string, error) { return nil, outage })
	require.ErrorIs(t, err, outage)

	// Force a write failure after a successful inventory read. Both the
	// checkpoint and every candidate grant must roll back.
	require.Error(t, s.ImportDefaultNodeGrants(ctx, func(context.Context, time.Time) ([]string, error) {
		return []string{"uncommitted", "uncommitted"}, nil
	}))
	grants, err := s.ListUsageBindings(ctx, tenant.ListUsageBindingsOptions{ResourceName: "uncommitted"})
	require.NoError(t, err)
	require.Empty(t, grants)

	loading, resume := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		first <- s.ImportDefaultNodeGrants(ctx, func(_ context.Context, cutoff time.Time) ([]string, error) {
			close(loading)
			<-resume
			if !cutoff.Equal(createdAt) {
				return nil, fmt.Errorf("expected the original tenant seed time %v, got %v", createdAt, cutoff)
			}
			return []string{"other-allocation", "existing-default", "legacy-node", "released-before-upgrade"}, nil
		})
	}()
	select {
	case <-loading:
	case err := <-first:
		t.Fatalf("first startup failed before reading inventory: %v", err)
	}
	unexpectedLoad := func(context.Context, time.Time) ([]string, error) {
		return nil, errors.New("completed inventory loaded again")
	}
	// Another replica must wait for the uncommitted marker. A bounded
	// PostgreSQL lock timeout proves it never starts its own inventory scan.
	err = s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "SET LOCAL lock_timeout = '250ms'"); err != nil {
			return err
		}
		return NewTenancyStore(tx).ImportDefaultNodeGrants(ctx, unexpectedLoad)
	})
	close(resume)
	require.NoError(t, <-first)
	var blocked pgdriver.Error
	require.ErrorAs(t, err, &blocked)
	require.Equal(t, "55P03", blocked.Field('C'))
	require.NoError(t, s.ImportDefaultNodeGrants(ctx, unexpectedLoad))

	all, err := s.ListUsageBindings(ctx, tenant.ListUsageBindingsOptions{ResourceKind: "Node"})
	require.NoError(t, err)
	require.Len(t, all, 4)
	found := map[string]tenant.UsageBinding{}
	for _, b := range all {
		found[b.ResourceName] = b
	}
	for _, existing := range []*tenant.UsageBinding{preserved, current} {
		b := found[existing.ResourceName]
		require.Equal(t, existing.ID, b.ID)
		require.Equal(t, existing.TenantID, b.TenantID)
		require.Equal(t, existing.BindingType, b.BindingType)
		require.Equal(t, existing.AllowedOperations, b.AllowedOperations)
	}
	for _, name := range []string{"legacy-node", "released-before-upgrade"} {
		b := found[name]
		require.Equal(t, tenant.DefaultID, b.TenantID)
		require.Equal(t, tenant.BindingTypeExclusive, b.BindingType)
		require.ElementsMatch(t, []string{"use", "schedule"}, b.AllowedOperations)
	}

	require.NoError(t, s.ReleaseNode(ctx, found["legacy-node"].ID, func(context.Context) error { return nil }))
	require.NoError(t, s.ImportDefaultNodeGrants(ctx, unexpectedLoad))
	grants, err = s.ListUsageBindings(ctx, tenant.ListUsageBindingsOptions{ResourceName: "legacy-node"})
	require.NoError(t, err)
	require.Empty(t, grants)
}
