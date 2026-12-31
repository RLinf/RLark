package httpapi

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
)

func (g *Gateway) sshMemberActive(ctx context.Context, tenantID, owner string) (bool, error) {
	u, err := g.userProvider().GetUser(ctx, owner)
	if errors.Is(err, tenant.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if u == nil || u.ID != owner || u.Disabled || u.Role == roleAdmin || u.MustChangePassword {
		return false, nil
	}
	// A directory may supply identity only. In standalone mode there is
	// no membership store, so the provider must explicitly grant the tenant.
	if g.tenancy == nil {
		return slices.Contains(u.TenantIDs, tenantID), nil
	}
	if !g.externalSSHUserDirectory {
		row, err := g.tenancy.stores.GetUserByID(ctx, owner)
		if err != nil {
			return false, err
		}
		cred, err := g.tenancy.stores.GetCredential(ctx, owner)
		if err != nil && !errors.Is(err, tenant.ErrNotFound) {
			return false, err
		}
		if row == nil || row.ID != owner || row.Status != tenant.UserStatusActive || (cred != nil && cred.MustChangePassword) {
			return false, nil
		}
	}
	t, err := g.tenancy.stores.GetTenant(ctx, tenantID)
	if errors.Is(err, tenant.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if t == nil || t.ID != tenantID || t.Status != tenant.StatusActive {
		return false, nil
	}
	members, err := g.tenancy.stores.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: tenantID, SubjectID: owner})
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(members, func(m tenant.Membership) bool {
		return m.SubjectID == owner && m.TenantID == tenantID && m.Status == tenant.MembershipStatusActive
	}), nil
}

// triggerSSHPolicySync coalesces changes. The next full pass also covers
// external identity providers, lost notifications and interrupted changes.
func (g *Gateway) triggerSSHPolicySync() {
	select {
	case g.sshPolicyChanges <- struct{}{}:
	default:
	}
}

// RunSSHPolicySync starts with a full pass and stops with the Gateway.
func (g *Gateway) RunSSHPolicySync(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := g.syncSSHPolicies(ctx); err != nil && ctx.Err() == nil {
			log.FromContext(ctx).Error(err, "SSH policy reconciliation failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-g.sshPolicyChanges:
		}
	}
}

func (g *Gateway) syncSSHPolicies(ctx context.Context) error {
	store, err := g.keyManager()
	if err != nil {
		return err
	}
	scopes := []string{"default"}
	if g.tenancy != nil {
		all, err := g.tenancy.stores.ListTenants(ctx, tenant.ListTenantsOptions{})
		if err != nil {
			return err
		}
		for _, t := range all {
			if t.ID != "default" {
				scopes = append(scopes, t.ID)
			}
		}
	}
	var failures []error
	for _, scope := range scopes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		keys, err := listSSHKeys(ctx, store, scope, "")
		if err != nil {
			failures = append(failures, fmt.Errorf("tenant %s: %w", scope, err))
			continue
		}
		// The map belongs to this tenant and this pass only. Never share
		// membership decisions with requests or a later reconciliation.
		members := make(map[string]sshMemberResult)
		for _, k := range keys {
			if err := ctx.Err(); err != nil {
				return err
			}
			if k.ManagedBy != gatewayManager {
				continue
			}
			if err := g.syncSSHKey(ctx, store, k, members); err != nil {
				failures = append(failures, fmt.Errorf("tenant %s SSH key %s: %w", scope, k.ID, err))
			}
		}
	}
	return errors.Join(failures...)
}

type sshMemberResult struct {
	active bool
	err    error
}

func (g *Gateway) syncSSHKey(ctx context.Context, store keyManager, k security.Key, members map[string]sshMemberResult) error {
	for attempt := 0; attempt < 3; attempt++ {
		cfg, err := readConfig(k)
		if err != nil {
			return err
		}
		member, found := members[cfg.OwnerID]
		// A concurrent edit can change the owner or invalidate a prior decision.
		if !found || attempt > 0 {
			member.active, member.err = g.sshMemberActive(ctx, k.TenantID, cfg.OwnerID)
			members[cfg.OwnerID] = member
		}
		req := k.Input()
		req.AccessPolicy = personalPolicy(member.err == nil && member.active)
		if reflect.DeepEqual(k.AccessPolicy, req.AccessPolicy) {
			return member.err
		}
		err = store.Update(ctx, k.TenantID, k.ID, k.Version, req)
		if !errors.Is(err, security.ErrConflict) {
			return errors.Join(err, member.err)
		}
		fresh, err := store.GetPublicKey(ctx, k.TenantID, k.ID)
		if err != nil {
			return err
		}
		if fresh.ID != k.ID || fresh.TenantID != k.TenantID {
			return security.ErrConflict
		}
		k = *fresh
	}
	return security.ErrConflict
}
