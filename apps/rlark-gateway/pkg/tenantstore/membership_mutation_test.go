package tenantstore

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

func TestMembershipWritePreconditions(t *testing.T) {
	s := newTenancyStore(t)
	ctx := t.Context()
	const actor = "u-admin"
	tn := mustCreateTenant(t, s, "Research", "founder")
	add := tenant.Membership{TenantID: tn.ID, SubjectID: "colleague", Roles: []string{tenant.RoleMember}}

	member, err := s.CreateMembership(ctx, add, actor)
	require.NoError(t, err)
	promotion := *member
	promotion.Roles = []string{tenant.RoleTenantOwner}
	promoted, err := s.UpdateMembership(ctx, promotion, actor)
	require.NoError(t, err)
	require.Equal(t, member.Revision+1, promoted.Revision)
	_, err = s.CreateMembership(ctx, add, actor)
	require.ErrorIs(t, err, tenant.ErrConflict)
	_, err = s.UpdateMembership(ctx, *member, actor)
	require.ErrorIs(t, err, tenant.ErrConflict)
	require.ErrorIs(t, s.DeleteMembershipAtRevision(ctx, tn.ID, member.ID, member.Revision, actor), tenant.ErrConflict)
	saved, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: tn.ID, SubjectID: add.SubjectID})
	require.NoError(t, err)
	require.Len(t, saved, 1)
	require.Equal(t, promoted.Roles, saved[0].Roles)
	require.Equal(t, promoted.Revision, saved[0].Revision)

	// A delete/recreate resets the revision. The authorized row ID fences this case.
	require.NoError(t, s.DeleteMembershipAtRevision(ctx, tn.ID, promoted.ID, promoted.Revision, actor))
	replacement, err := s.CreateMembership(ctx, add, actor)
	require.NoError(t, err)
	require.Equal(t, member.Revision, replacement.Revision)
	require.NotEqual(t, member.ID, replacement.ID)
	_, err = s.UpdateMembership(ctx, *member, actor)
	require.ErrorIs(t, err, tenant.ErrConflict)
	require.ErrorIs(t, s.DeleteMembershipAtRevision(ctx, tn.ID, member.ID, member.Revision, actor), tenant.ErrConflict)
}

func TestTransferOwnerAtomicity(t *testing.T) {
	s := newTenancyStore(t)
	ctx := t.Context()
	const actor = "u-admin"
	tn := mustCreateTenant(t, s, "Research", "founder")
	members := func() []tenant.Membership {
		t.Helper()
		rows, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: tn.ID})
		require.NoError(t, err)
		return rows
	}
	events := func() int {
		t.Helper()
		count, err := s.db.NewSelect().Model((*TenantEventModel)(nil)).Where("tenant_id = ?", tn.ID).Count(ctx)
		require.NoError(t, err)
		return count
	}

	// Make the audit write for demotion fail after the promotion and its event.
	before, eventCount := members(), events()
	_, err := s.db.ExecContext(ctx, `ALTER TABLE tenant_events ADD CONSTRAINT fail_demotion CHECK
		(type <> 'MemberRolesChanged' OR payload->>'subjectId' <> 'founder')`)
	require.NoError(t, err)
	_, _, err = s.TransferOwner(ctx, tn.ID, "candidate", actor)
	require.Error(t, err)
	require.Equal(t, before, members())
	require.Equal(t, eventCount, events())
	_, err = s.db.ExecContext(ctx, "ALTER TABLE tenant_events DROP CONSTRAINT fail_demotion")
	require.NoError(t, err)

	// Two simultaneous transfers serialize on the tenant and each sees the current owner.
	start := make(chan struct{})
	done := make(chan error, 2)
	for _, id := range []string{"candidate", "successor"} {
		go func() {
			<-start
			_, demoted, err := s.TransferOwner(ctx, tn.ID, id, actor)
			if err == nil && len(demoted) != 1 {
				err = errors.New("transfer must demote exactly one owner")
			}
			done <- err
		}()
	}
	close(start)
	require.NoError(t, <-done)
	require.NoError(t, <-done)
	owners, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: tn.ID, Role: tenant.RoleTenantOwner})
	require.NoError(t, err)
	require.Len(t, owners, 1)
	require.Contains(t, []string{"candidate", "successor"}, owners[0].SubjectID)
	require.Len(t, members(), 3)
	require.Equal(t, eventCount+4, events())

	promoted, demoted, err := s.TransferOwner(ctx, tn.ID, owners[0].SubjectID, actor)
	require.NoError(t, err)
	require.Equal(t, owners[0].Revision, promoted.Revision)
	require.Empty(t, demoted)
	require.Equal(t, eventCount+4, events())
}
