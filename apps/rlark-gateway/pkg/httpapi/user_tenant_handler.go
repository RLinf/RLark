package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

type user = access.User
type userProvider = access.UserSystemProvider

type createUserRequest struct {
	Username    string `json:"username"`
	Password    string `json:"password"`
	DisplayName string `json:"displayName"`
}

func (g *Gateway) handleCreateUser(c *gin.Context) {
	adminProvider := access.CapabilitiesOf(g.userProvider()).Administration
	if adminProvider == nil {
		respondError(c, http.StatusNotImplemented, CodeNotConfigured, "user administration requires a configured user store")
		return
	}
	var req createUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "invalid request body")
		return
	}
	if err := access.ValidateUsername(req.Username); err != nil {
		respondError(c, http.StatusBadRequest, CodeResourceInvalid, err.Error())
		return
	}
	if err := access.ValidatePassword(req.Password); err != nil {
		respondError(c, http.StatusBadRequest, CodeResourceInvalid, err.Error())
		return
	}
	created, err := adminProvider.CreateUser(c.Request.Context(), req.Username, req.DisplayName, req.Password)
	if err != nil {
		switch {
		case errors.Is(err, access.ErrUserAlreadyExists):
			respondError(c, http.StatusConflict, CodeResourceAlreadyExists, "user already exists")
		case access.IsUserDatabaseUnavailable(err):
			respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "user store is unavailable")
		default:
			respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to create user")
		}
		return
	}
	c.JSON(http.StatusCreated, created)
}

func (g *Gateway) handleDeleteUser(c *gin.Context) {
	adminProvider := access.CapabilitiesOf(g.userProvider()).Administration
	if adminProvider == nil {
		respondError(c, http.StatusNotImplemented, CodeNotConfigured, "user administration requires a configured user store")
		return
	}
	username := c.Param("username")
	if err := adminProvider.DeleteUser(c.Request.Context(), username); err != nil {
		switch {
		case errors.Is(err, access.ErrAmbiguousUsername), errors.Is(err, access.ErrActiveMembership):
			respondError(c, http.StatusConflict, CodeResourceConflict, err.Error())
		case errors.Is(err, access.ErrReservedUser):
			respondError(c, http.StatusForbidden, CodeForbidden, "reserved user cannot be deleted")
		case errors.Is(err, access.ErrUserNotFound):
			respondError(c, http.StatusNotFound, CodeResourceNotFound, "user not found")
		case access.IsUserDatabaseUnavailable(err):
			respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "user store is unavailable")
		default:
			respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to delete user")
		}
		return
	}
	c.Status(http.StatusNoContent)
}

func (g *Gateway) handleListUsers(c *gin.Context) {
	users, err := g.userProvider().ListUsers(c.Request.Context())
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to read users")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": users})
}

func (g *Gateway) handleGetUser(c *gin.Context) {
	subject := c.GetString(authSubjectKey)
	// "/me" is served by a static route registered next to "/:id", so the path
	// parameter is empty on that route rather than holding the literal "me".
	// Both forms resolve to the authenticated caller.
	requested := c.Param("id")
	if requested == "" || requested == "me" {
		requested = subject
	}
	if c.GetString(authRoleKey) != roleAdmin && requested != subject {
		respondError(c, http.StatusForbidden, CodeForbidden, "access to another user is forbidden")
		return
	}
	result, err := g.requestUser(c, requested)
	if err != nil || result == nil {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "user not found")
		return
	}
	// Platform authorization comes from the authenticated platform role. A
	// provider may return historical tenant IDs; do not expose them as membership.
	if result.Role == roleAdmin || result.ID == tenant.ReservedAdminUserID || (requested == subject && c.GetString(authRoleKey) == roleAdmin) {
		profile := *result
		profile.TenantIDs = []string{}
		c.JSON(http.StatusOK, struct {
			user
			Tenants []userTenantView `json:"tenants"`
		}{profile, []userTenantView{}})
		return
	}
	if g.tenancy != nil && requested == subject {
		memberships, err := g.subjectMemberships(c.Request.Context(), subject)
		if err != nil {
			storeUnavailableError().respond(c)
			return
		}
		if bound := c.GetString(authTenantKey); bound != "" {
			m := membershipFor(memberships, bound)
			if m == nil || m.Status != tenant.MembershipStatusActive {
				tenantUnavailableError("tenant_unavailable").respond(c)
				return
			}
			profile := g.enrichUserWithTenants(c, result, []tenant.Membership{*m}, nil)
			if m.Username != "" {
				profile["tenantUsername"] = m.Username
			}
			c.JSON(http.StatusOK, profile)
			return
		}
		prefs, err := g.tenancy.stores.Preferences(c.Request.Context(), subject)
		if err != nil && !errors.Is(err, tenant.ErrNotFound) {
			storeUnavailableError().respond(c)
			return
		}
		c.JSON(http.StatusOK, g.enrichUserWithTenants(c, result, memberships, prefs))
		return
	}
	if requested == subject {
		c.JSON(http.StatusOK, g.degradedUserView(result))
		return
	}
	c.JSON(http.StatusOK, result)
}

// A legacy single-tenant deployment exposes the default workspace to its
// ordinary user. A configured store failure never enters this fallback.
func (g *Gateway) degradedUserView(u *user) gin.H {
	return gin.H{
		"id":          u.ID,
		"username":    u.Username,
		"displayName": u.DisplayName,
		"role":        u.Role,
		"tenantIDs":   u.TenantIDs,
		"tenants": []userTenantView{{
			ID:           tenant.DefaultID,
			DisplayName:  "Default",
			Role:         tenant.RoleMember,
			Roles:        []string{tenant.RoleMember},
			Capabilities: tenant.CapabilitiesOf([]string{tenant.RoleMember}),
		}},
	}
}

// userTenantView is one entry of the tenants array on GET /users/me.
type userTenantView struct {
	Username     string              `json:"username,omitempty"`
	ID           string              `json:"id"`
	DisplayName  string              `json:"displayName"`
	Role         string              `json:"role"`
	Roles        []string            `json:"roles"`
	Capabilities []tenant.Capability `json:"capabilities"`
}

// enrichUserWithTenants augments the own-profile response with the caller's
// tenants and per-tenant capabilities while keeping the legacy fields intact.
func (g *Gateway) enrichUserWithTenants(c *gin.Context, u *user, memberships []tenant.Membership, prefs *tenant.Preferences) gin.H {
	var defaultID string
	tenantIDs := make([]string, 0, len(memberships))
	tenants := make([]userTenantView, 0, len(memberships))
	for _, m := range memberships {
		if m.Status != tenant.MembershipStatusActive {
			continue
		}
		m.Roles = g.visibleMemberRoles(m.Roles)
		view := userTenantView{
			Username:     m.Username,
			ID:           m.TenantID,
			Roles:        m.Roles,
			Capabilities: tenant.CapabilitiesOf(m.Roles),
		}
		if len(m.Roles) > 0 {
			view.Role = m.Roles[0]
		}
		if t, err := g.tenancy.stores.GetTenant(c.Request.Context(), m.TenantID); err == nil {
			view.DisplayName = t.DisplayName
			if prefs != nil && prefs.DefaultTenantID == t.ID && t.Status != tenant.StatusDeleting && t.Status != tenant.StatusDeleted {
				defaultID = t.ID
			}
		}
		tenantIDs = append(tenantIDs, m.TenantID)
		tenants = append(tenants, view)
	}
	profile := gin.H{
		"id":                       u.ID,
		"username":                 u.Username,
		"displayName":              u.DisplayName,
		"role":                     u.Role,
		"tenantIDs":                tenantIDs,
		"tenants":                  tenants,
		"registrySelfService":      g.config.RegistrySelfService,
		"registrySelfServiceWrite": g.config.RegistrySelfService && u.Role != roleAdmin,
	}
	if g.peerAdministratorStore() != nil {
		profile["peerAdminManagement"] = true
	}
	if u.UsernameChangedAt != nil {
		profile["usernameChangedAt"] = u.UsernameChangedAt
	}
	if defaultID != "" {
		profile["defaultTenantId"] = defaultID
	}
	return profile
}

func (g *Gateway) userProvider() userProvider {
	if g.users != nil {
		return g.users
	}
	return access.NewUserSystemProvider(access.NewSecretUserProvider(g.rawClient, g.managementNamespace()))
}

func (g *Gateway) handleListTenants(c *gin.Context) {
	if g.tenancy != nil {
		g.handleListTenantsStore(c)
		return
	}
	items, err := g.tenants.List(c.Request.Context())
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to read tenants")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (g *Gateway) handleGetTenant(c *gin.Context) {
	if g.tenancy != nil {
		g.handleGetTenantStore(c)
		return
	}
	result, err := g.tenants.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "tenant not found")
		return
	}
	c.JSON(http.StatusOK, result)
}

// handleLocalPasswordChange delegates credential changes to the selected provider.
func (g *Gateway) handleLocalPasswordChange(c *gin.Context, provider access.LocalPasswordChanger) {
	var req struct {
		OldPassword string `json:"oldPassword"`
		NewPassword string `json:"newPassword"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || access.ValidatePassword(req.NewPassword) != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "invalid password")
		return
	}
	subject := c.GetString(authSubjectKey)
	current, err := g.requestUser(c, subject)
	if errors.Is(err, access.ErrUserNotFound) || errors.Is(err, access.ErrInvalidCredentials) || (err == nil && (!activeIdentity(current) || current.ID != subject)) {
		respondError(c, http.StatusUnauthorized, CodeUnauthorized, "sign in again to change your password")
		return
	}
	if err != nil {
		respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "user store unavailable")
		return
	}
	err = provider.ChangeLocalPassword(c.Request.Context(), current.ID, req.OldPassword, req.NewPassword)
	if errors.Is(err, access.ErrInvalidCredentials) {
		respondError(c, http.StatusForbidden, CodeForbidden, "old password does not match")
		return
	}
	if err != nil {
		respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "password store unavailable")
		return
	}
	token, expires, err := access.IssueSessionToken(g.jwtSigningKey, g.config.JWTTokenTTL, current.ID, current.Username, c.GetString(authRoleKey), false, c.GetString(authTenantKey))
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "cannot issue session")
		return
	}
	http.SetCookie(c.Writer, &http.Cookie{Name: "rlark_access_token", Value: token, Path: "/api/", HttpOnly: true, Secure: c.Request.TLS != nil, SameSite: http.SameSiteStrictMode, Expires: expires})
	c.JSON(http.StatusOK, gin.H{"ok": true, "token": token})
}
