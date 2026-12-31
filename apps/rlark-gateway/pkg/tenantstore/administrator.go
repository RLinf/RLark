package tenantstore

import (
	"context"
	"fmt"
	"slices"

	"github.com/uptrace/bun"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

const activeAdministratorAccount = "tm.status = ? AND tm.subject_type = ? AND usr.status = ? AND usr.platform_role = 'user'"

// SetAdministrator updates the two public MVP roles. Tenant ownership stays an
// internal invariant. All role changes and their audit events commit together.
func (s *TenancyStore) SetAdministrator(ctx context.Context, target tenant.Membership, administrator bool, actor string) (*tenant.Membership, []string, error) {
	var result *tenant.Membership
	var changed []string
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		t, err := lockTenant(ctx, tx, target.TenantID)
		if err != nil {
			return err
		}
		if t.Status != string(tenant.StatusActive) {
			return tenant.ErrInvalidTransition
		}

		// A disabled account, service account or platform operator cannot serve
		// as an administrator. Hold the relevant directory rows stable as well.
		var rows []TenantMembershipModel
		err = tx.NewSelect().Model(&rows).Column("tm.*").
			Join("JOIN users AS usr ON usr.id = tm.subject_id").
			Where(tenantMemberPredicate).
			Where("tm.tenant_id = ?", t.ID).
			Where(activeAdministratorAccount, tenant.MembershipStatusActive, tenant.SubjectTypeUser, tenant.UserStatusActive).
			Where("(? = ANY(tm.roles) OR ? = ANY(tm.roles) OR tm.id = ?)", tenant.RoleTenantAdmin, tenant.RoleTenantOwner, target.ID).
			Order("tm.created_at ASC", "tm.id ASC").For("SHARE OF usr").Scan(ctx)
		if err != nil {
			return fmt.Errorf("read active tenant administrators: %w", err)
		}
		var member, successor *TenantMembershipModel
		var actorAdmin, otherOwner bool
		adminCount := 0
		for i := range rows {
			row := &rows[i]
			if row.ID == target.ID {
				member = row
			}
			if !tenant.IsAdministrativeRoleSet(row.Roles) {
				continue
			}
			adminCount++
			if row.SubjectID == actor {
				actorAdmin = true
			}
			if row.ID != target.ID {
				if successor == nil {
					successor = row
				}
				otherOwner = otherOwner || slices.Contains(row.Roles, tenant.RoleTenantOwner)
			}
		}
		if !actorAdmin {
			return tenant.ErrAdministratorRequired
		}
		if member == nil || member.SubjectID != target.SubjectID || member.Revision != target.Revision {
			return fmt.Errorf("%w: active membership changed since authorization", tenant.ErrConflict)
		}
		currentAdmin := tenant.IsAdministrativeRoleSet(member.Roles)
		if currentAdmin == administrator {
			current := membershipFromModel(member)
			result = &current
			return nil
		}
		role := tenant.RoleMember
		if administrator {
			if adminCount >= tenant.MaxTenantAdmins {
				return tenant.ErrAdminLimit
			}
			role = tenant.RoleTenantAdmin
		} else {
			if successor == nil {
				return tenant.ErrLastAdministrator
			}
			if !otherOwner {
				next := membershipFromModel(successor)
				next.Roles = []string{tenant.RoleTenantOwner}
				if _, err := persistMembershipRoles(ctx, tx, next, successor, actor); err != nil {
					return err
				}
				changed = append(changed, next.SubjectID)
			}
		}
		target.Roles = []string{role}
		result, err = persistMembershipRoles(ctx, tx, target, member, actor)
		changed = append(changed, target.SubjectID)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return result, changed, nil
}
