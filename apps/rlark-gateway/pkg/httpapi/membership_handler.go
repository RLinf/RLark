package httpapi

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

// membershipWriteCapability maps the highest role touched by a membership
// write onto the capability required to perform it: touching an Owner needs
// member.write_owner, a TenantAdmin needs member.write_admin, anything else
// needs member.write.
func membershipWriteCapability(roleSets ...[]string) tenant.Capability {
	capability := tenant.CapabilityMemberWrite
	for _, roles := range roleSets {
		for _, role := range roles {
			switch role {
			case tenant.RoleTenantOwner:
				return tenant.CapabilityMemberWriteOwner
			case tenant.RoleTenantAdmin:
				capability = tenant.CapabilityMemberWriteAdmin
			}
		}
	}
	return capability
}

func (g *Gateway) peerAdministratorStore() tenant.MVPAdministratorStore {
	if !g.config.TenantMVP || g.tenancy == nil {
		return nil
	}
	store, _ := g.tenancy.stores.(tenant.MVPAdministratorStore)
	return store
}

// In the MVP an internal owner has exactly the public tenant administrator role.
func (g *Gateway) visibleMemberRoles(roles []string) []string {
	if g.peerAdministratorStore() != nil && (slices.Contains(roles, tenant.RoleTenantOwner) || slices.Contains(roles, tenant.RoleTenantAdmin)) {
		return []string{tenant.RoleTenantAdmin}
	}
	return roles
}

func validTenantRoles(roles []string) bool {
	if len(roles) == 0 {
		return false
	}
	assignable := tenant.MembershipRoles()
	for _, role := range roles {
		if !slices.Contains(assignable, role) {
			return false
		}
	}
	return true
}

// findMembership loads one membership of a tenant by its membership ID.
func (g *Gateway) findMembership(c *gin.Context, tenantID, memberID string) (*tenant.Membership, bool) {
	memberships, err := g.tenancy.stores.ListMemberships(c.Request.Context(), tenant.ListMembershipsOptions{TenantID: tenantID})
	if err != nil {
		respondTenantStoreError(c, "failed to read memberships", err)
		return nil, false
	}
	for i := range memberships {
		if memberships[i].ID == memberID {
			return &memberships[i], true
		}
	}
	respondError(c, http.StatusNotFound, CodeResourceNotFound, "membership not found")
	return nil, false
}

// handleListMembers lists the memberships of a tenant. The optional search
// query matches the subject's username or display name, and the optional role
// query restricts the result to members holding that role.
func (g *Gateway) handleListMembers(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	t, _, ok := g.tenantAccess(c, c.Param("id"), tenant.CapabilityMemberRead)
	if !ok {
		return
	}
	peerAdmins := g.peerAdministratorStore() != nil
	opt := tenant.ListMembershipsOptions{TenantID: t.ID, Search: strings.TrimSpace(c.Query("search")), IncludeRoleEligibility: peerAdmins}
	role := strings.TrimSpace(c.Query("role"))
	if role != "" {
		if !validTenantRoles([]string{role}) || (peerAdmins && role == tenant.RoleTenantOwner) {
			respondError(c, http.StatusBadRequest, CodeInvalidArgument, "role is not a tenant role")
			return
		}
		if !peerAdmins || role != tenant.RoleTenantAdmin {
			opt.Role = role
		}
	}
	memberships, err := g.tenancy.stores.ListMemberships(c.Request.Context(), opt)
	if err != nil {
		respondTenantStoreError(c, "failed to read memberships", err)
		return
	}
	if peerAdmins {
		visible := make([]tenant.Membership, 0, len(memberships))
		for _, m := range memberships {
			m.Roles = g.visibleMemberRoles(m.Roles)
			if role == "" || slices.Contains(m.Roles, role) {
				visible = append(visible, m)
			}
		}
		memberships = visible
	}
	c.JSON(http.StatusOK, gin.H{"items": memberships})
}

type memberRequest struct {
	InitialPassword *string  `json:"initialPassword"`
	Username        string   `json:"username"`
	Roles           []string `json:"roles"`
}

// handleAddMember adds a user to a tenant with the given roles.
func (g *Gateway) handleAddMember(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	var req memberRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "invalid request body")
		return
	}
	if strings.TrimSpace(req.Username) == "" || !validTenantRoles(req.Roles) {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "username and valid tenant roles are required")
		return
	}
	if g.config.TenantMVP && (len(req.Roles) != 1 || req.Roles[0] != tenant.RoleMember) {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "new accounts join as ordinary members")
		return
	}
	t, _, ok := g.tenantAccess(c, c.Param("id"), membershipWriteCapability(req.Roles))
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if req.InitialPassword != nil {
		if _, _, ok := g.tenantAccess(c, t.ID, tenant.CapabilityMemberWriteAdmin); !ok {
			return
		}
		hash, ok := g.initialAccountHash(c, req.Username, *req.InitialPassword)
		if !ok {
			return
		}
		provisioner, ok := g.tenancy.stores.(interface {
			CreateMemberWithAccount(context.Context, tenant.Membership, string, string, string) (*tenant.Membership, error)
		})
		if !ok {
			respondTenancyNotConfigured(c)
			return
		}
		m, err := provisioner.CreateMemberWithAccount(ctx, tenant.Membership{TenantID: t.ID, Roles: req.Roles, Status: tenant.MembershipStatusActive}, c.GetString(authSubjectKey), req.Username, hash)
		if err != nil {
			respondTenantStoreError(c, "failed to create member account", err)
			return
		}
		g.InvalidateMemberships(m.SubjectID)
		g.InvalidateMemberships(req.Username)
		m.Username = req.Username
		c.JSON(http.StatusCreated, m)
		return
	}
	if g.config.TenantMVP {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "initialPassword is required to create a member account")
		return
	}
	u, ok := g.resolveExistingAccount(c, "username", req.Username)
	if !ok {
		return
	}
	created, err := g.tenancy.stores.CreateMembership(ctx, tenant.Membership{
		TenantID:    t.ID,
		SubjectID:   u.ID,
		SubjectType: tenant.SubjectTypeUser,
		Roles:       req.Roles,
		Status:      tenant.MembershipStatusActive,
	}, c.GetString(authSubjectKey))
	if err != nil {
		respondTenantStoreError(c, "failed to write membership", err)
		return
	}
	g.InvalidateMemberships(u.ID)
	g.InvalidateMemberships(u.Username)
	c.JSON(http.StatusCreated, created)
}

type updateMemberRequest struct {
	Roles []string `json:"roles"`
}

// handleUpdateMember changes the roles of an existing membership.
func (g *Gateway) handleUpdateMember(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	var req updateMemberRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "invalid request body")
		return
	}
	if !validTenantRoles(req.Roles) {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "valid tenant roles are required")
		return
	}
	tenantID := c.Param("id")
	peerStore := g.peerAdministratorStore()
	if peerStore != nil {
		if len(req.Roles) != 1 || (req.Roles[0] != tenant.RoleMember && req.Roles[0] != tenant.RoleTenantAdmin) {
			respondError(c, http.StatusBadRequest, CodeInvalidArgument, "expected a single Member or TenantAdmin role")
			return
		}
		if _, _, ok := g.tenantAccess(c, tenantID, tenant.CapabilityMemberWriteAdmin); !ok {
			return
		}
	}
	existing, ok := g.findMembership(c, tenantID, c.Param("memberId"))
	if !ok {
		return
	}
	if peerStore == nil {
		if _, _, ok := g.tenantAccess(c, tenantID, membershipWriteCapability(req.Roles, existing.Roles)); !ok {
			return
		}
		if g.config.TenantMVP && (slices.Contains(existing.Roles, tenant.RoleTenantOwner) || slices.Contains(req.Roles, tenant.RoleTenantOwner) || slices.Contains(req.Roles, tenant.RoleViewer)) {
			respondError(c, http.StatusBadRequest, CodeInvalidArgument, "only ordinary member and tenant administrator roles can be assigned")
			return
		}
	}
	expect, valid := ifMatchRevision(c)
	if !valid {
		return
	}
	if expect != 0 && expect != existing.Revision {
		respondTenantStoreError(c, "membership revision does not match If-Match", tenant.ErrConflict)
		return
	}
	actor := c.GetString(authSubjectKey)
	var result *tenant.Membership
	var changed []string
	var err error
	if peerStore != nil {
		result, changed, err = peerStore.SetAdministrator(c.Request.Context(), *existing, req.Roles[0] == tenant.RoleTenantAdmin, actor)
	} else {
		updated := *existing
		updated.Roles = req.Roles
		result, err = g.tenancy.stores.UpdateMembership(c.Request.Context(), updated, actor)
		changed = []string{existing.SubjectID}
	}
	if err != nil {
		respondTenantStoreError(c, "failed to write membership", err)
		return
	}
	for _, subject := range changed {
		g.InvalidateMemberships(subject)
		g.invalidateMembershipsByUserID(c, subject)
	}
	view := *result
	view.Roles = g.visibleMemberRoles(view.Roles)
	c.JSON(http.StatusOK, view)
}

// handleDeleteMember removes a membership. Removing the last active Owner is
// refused with 409 last_owner.
func (g *Gateway) handleDeleteMember(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	tenantID := c.Param("id")
	existing, ok := g.findMembership(c, tenantID, c.Param("memberId"))
	if !ok {
		return
	}
	t, _, ok := g.tenantAccess(c, tenantID, membershipWriteCapability(existing.Roles))
	if !ok {
		return
	}
	if err := g.tenancy.stores.DeleteMembershipAtRevision(c.Request.Context(), t.ID, existing.ID, existing.Revision, c.GetString(authSubjectKey)); err != nil {
		respondTenantStoreError(c, "failed to delete membership", err)
		return
	}
	g.InvalidateMemberships(existing.SubjectID)
	g.invalidateMembershipsByUserID(c, existing.SubjectID)
	c.Status(http.StatusNoContent)
}

type transferOwnerRequest struct {
	Username string `json:"username"`
}

// handleTransferOwner promotes the named user to TenantOwner and demotes every
// other Owner to TenantAdmin in one transaction.
func (g *Gateway) handleTransferOwner(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	var req transferOwnerRequest
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Username) == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "username is required")
		return
	}
	t, _, ok := g.tenantAccess(c, c.Param("id"), tenant.CapabilityMemberWriteOwner)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	actor := c.GetString(authSubjectKey)
	u, ok := g.resolveExistingAccount(c, "username", req.Username)
	if !ok {
		return
	}
	promoted, demoted, err := g.tenancy.stores.TransferOwner(ctx, t.ID, u.ID, actor)
	if err != nil {
		respondTenantStoreError(c, "failed to transfer tenant ownership", err)
		return
	}
	g.InvalidateMemberships(u.ID)
	g.InvalidateMemberships(u.Username)
	for _, id := range demoted {
		g.InvalidateMemberships(id)
		g.invalidateMembershipsByUserID(c, id)
	}
	c.JSON(http.StatusOK, promoted)
}

// invalidateMembershipsByUserID also drops the username-keyed cache entry when
// the membership subject is a user ID, because the resolver caches by the JWT
// subject (the username).
func (g *Gateway) invalidateMembershipsByUserID(c *gin.Context, subjectID string) {
	u, err := g.tenancy.stores.GetUserByID(c.Request.Context(), subjectID)
	if err == nil && u != nil {
		g.InvalidateMemberships(u.Username)
	}
}
