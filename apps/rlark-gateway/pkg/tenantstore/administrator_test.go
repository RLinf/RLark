package tenantstore

import (
	"errors"
	"fmt"
	"testing"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/stretchr/testify/require"
)

func TestMVPAdministratorRoleTransaction(t *testing.T) {
	s := newTenancyStore(t)
	ctx := t.Context()
	workspace, err := s.CreateTenantWithAccount(ctx, tenant.Tenant{DisplayName: "Robotics"}, "founder", "test-hash")
	require.NoError(t, err)
	members := func() []tenant.Membership {
		rows, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: workspace.ID})
		require.NoError(t, err)
		return rows
	}
	events := func() int {
		count, err := s.db.NewSelect().Model((*TenantEventModel)(nil)).Where("tenant_id = ?", workspace.ID).Count(ctx)
		require.NoError(t, err)
		return count
	}
	founder := members()[0]
	admin, err := s.CreateMemberWithAccount(ctx, tenant.Membership{TenantID: workspace.ID, Roles: []string{tenant.RoleTenantAdmin}}, founder.SubjectID, "peer", "test-hash")
	require.NoError(t, err)
	_, err = s.db.ExecContext(ctx, "UPDATE users SET status = 'Disabled' WHERE id = ?", admin.SubjectID)
	require.NoError(t, err)
	list, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: workspace.ID, IncludeRoleEligibility: true})
	require.NoError(t, err)
	require.Len(t, list, 2)
	for _, m := range list {
		require.NotNil(t, m.RoleEligible)
		require.Equal(t, m.SubjectID == founder.SubjectID, *m.RoleEligible)
	}
	_, _, err = s.SetAdministrator(ctx, founder, false, founder.SubjectID)
	require.ErrorIs(t, err, tenant.ErrLastAdministrator)
	_, err = s.db.ExecContext(ctx, "UPDATE users SET status = 'Active' WHERE id = ?", admin.SubjectID)
	require.NoError(t, err)
	before, count := members(), events()
	_, err = s.db.ExecContext(ctx, `ALTER TABLE tenant_events ADD CONSTRAINT reject_demotion CHECK (type <> 'MemberRolesChanged' OR payload->'roles' <> '["Member"]'::jsonb)`)
	require.NoError(t, err)
	_, _, err = s.SetAdministrator(ctx, founder, false, admin.SubjectID)
	require.Error(t, err)
	require.Equal(t, before, members())
	require.Equal(t, count, events())
	_, err = s.db.ExecContext(ctx, "ALTER TABLE tenant_events DROP CONSTRAINT reject_demotion")
	require.NoError(t, err)

	demoted, changed, err := s.SetAdministrator(ctx, founder, false, admin.SubjectID)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{founder.SubjectID, admin.SubjectID}, changed)
	require.Equal(t, []string{tenant.RoleMember}, demoted.Roles)
	require.Equal(t, count+2, events())
	var owner tenant.Membership
	for _, row := range members() {
		if row.SubjectID == admin.SubjectID {
			owner = row
		}
	}
	require.Equal(t, []string{tenant.RoleTenantOwner}, owner.Roles)
	require.Equal(t, admin.Revision+1, owner.Revision)
	_, _, err = s.SetAdministrator(ctx, founder, true, owner.SubjectID)
	require.ErrorIs(t, err, tenant.ErrConflict)
	_, _, err = s.SetAdministrator(ctx, *demoted, true, founder.SubjectID)
	require.ErrorIs(t, err, tenant.ErrAdministratorRequired)
	_, _, err = s.SetAdministrator(ctx, owner, false, owner.SubjectID)
	require.ErrorIs(t, err, tenant.ErrLastAdministrator)
	_, changed, err = s.SetAdministrator(ctx, owner, true, owner.SubjectID)
	require.NoError(t, err)
	require.Empty(t, changed)
	require.Equal(t, count+2, events())

	// Concurrent promotions stop at five and concurrent self-demotions at one.
	var candidates []tenant.Membership
	for i := 0; i < 7; i++ {
		m, err := s.CreateMemberWithAccount(ctx, tenant.Membership{TenantID: workspace.ID, Roles: []string{tenant.RoleMember}}, owner.SubjectID, fmt.Sprintf("member%d", i), "test-hash")
		require.NoError(t, err)
		candidates = append(candidates, *m)
	}
	race := func(rows []tenant.Membership, promote bool) []error {
		start := make(chan struct{})
		results := make(chan error, len(rows))
		for _, row := range rows {
			go func() {
				<-start
				actor := row.SubjectID
				if promote {
					actor = owner.SubjectID
				}
				_, _, err := s.SetAdministrator(ctx, row, promote, actor)
				results <- err
			}()
		}
		close(start)
		errs := make([]error, 0, len(rows))
		for range rows {
			errs = append(errs, <-results)
		}
		return errs
	}
	success := 0
	for _, err := range race(candidates, true) {
		if err == nil {
			success++
		} else {
			require.ErrorIs(t, err, tenant.ErrAdminLimit)
		}
	}
	require.Equal(t, tenant.MaxTenantAdmins-1, success)
	var admins []tenant.Membership
	for _, row := range members() {
		if tenant.IsAdministrativeRoleSet(row.Roles) {
			admins = append(admins, row)
		}
	}
	require.Len(t, admins, tenant.MaxTenantAdmins)
	for attempts := 0; len(admins) > 1 && attempts < tenant.MaxTenantAdmins; attempts++ {
		for _, err := range race(admins, false) {
			require.True(t, err == nil || errors.Is(err, tenant.ErrLastAdministrator) || errors.Is(err, tenant.ErrConflict), "%v", err)
		}
		admins = nil
		for _, row := range members() {
			if tenant.IsAdministrativeRoleSet(row.Roles) {
				admins = append(admins, row)
			}
		}
	}
	require.Len(t, admins, 1)
	require.Equal(t, []string{tenant.RoleTenantOwner}, admins[0].Roles)
}
