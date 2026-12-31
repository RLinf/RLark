package tenantstore

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

func TestSuspendTenantCommitsPolicyStatusAndEventTogether(t *testing.T) {
	s := newTenancyStore(t)
	ctx := t.Context()
	created, err := s.CreateTenant(ctx, tenant.Tenant{
		DisplayName: "Team", Settings: tenant.Settings{"defaultRuntime": "Kubernetes"},
	}, "u-owner")
	require.NoError(t, err)
	suspend := func(policy string) (*tenant.Tenant, error) {
		return s.SuspendTenant(ctx, created.ID, policy, "maintenance", "u-operator")
	}

	// Fail the last write in the transaction, after the tenant row was updated.
	_, err = s.db.ExecContext(ctx, "ALTER TABLE tenant_events ADD CONSTRAINT test_reject_status_event CHECK (type <> 'TenantStatusChanged')")
	require.NoError(t, err)
	_, err = suspend(tenant.SuspendPolicyStopRunning)
	require.Error(t, err)
	got, err := s.GetTenant(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, tenant.StatusActive, got.Status)
	require.Equal(t, created.Settings, got.Settings)
	require.Equal(t, created.Revision, got.Revision)
	events, err := s.ListTenantEvents(ctx, created.ID, 10)
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, "TenantCreated", events[0].Type)

	_, err = s.db.ExecContext(ctx, "ALTER TABLE tenant_events DROP CONSTRAINT test_reject_status_event")
	require.NoError(t, err)
	suspended, err := suspend(tenant.SuspendPolicyStopRunning)
	require.NoError(t, err)
	require.Equal(t, tenant.StatusSuspended, suspended.Status)
	require.Equal(t, "maintenance", suspended.StatusReason)
	require.Equal(t, created.Revision+1, suspended.Revision)
	require.Equal(t, tenant.Settings{"defaultRuntime": "Kubernetes", "suspendPolicy": tenant.SuspendPolicyStopRunning}, suspended.Settings)

	_, err = suspend(tenant.SuspendPolicyLetRunningFinish)
	require.ErrorIs(t, err, tenant.ErrInvalidTransition)
	got, err = s.GetTenant(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, suspended.Settings, got.Settings)
	require.Equal(t, suspended.Revision, got.Revision)
	events, err = s.ListTenantEvents(ctx, created.ID, 10)
	require.NoError(t, err)
	require.Len(t, events, 2)
	require.Equal(t, "TenantStatusChanged", events[0].Type)
	require.Equal(t, "u-operator", events[0].Actor)
	require.JSONEq(t, `{"from":"Active","to":"Suspended","reason":"maintenance","suspendPolicy":"StopRunning"}`, string(events[0].Payload))
}
