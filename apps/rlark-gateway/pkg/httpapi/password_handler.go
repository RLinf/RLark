package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

type changePasswordRequest struct {
	OldPassword string `json:"oldPassword"`
	NewPassword string `json:"newPassword"`
}

// handleChangePassword lets the authenticated user replace the own password.
// It clears the must-change-password flag and issues a fresh unrestricted
// token so the caller leaves the restricted context immediately.
func (g *Gateway) handleChangePassword(c *gin.Context) {
	if changer := access.CapabilitiesOf(g.userProvider()).ChangePassword; changer != nil {
		g.handleLocalPasswordChange(c, changer)
		return
	}
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	var req changePasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "invalid request body")
		return
	}
	if req.OldPassword == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "oldPassword is required")
		return
	}
	if err := access.ValidatePassword(req.NewPassword); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, err.Error())
		return
	}
	ctx := c.Request.Context()
	// Authentication normalizes even legacy sessions to their directory subject ID.
	u, err := g.tenancy.stores.GetUserByID(ctx, c.GetString(authSubjectKey))
	if errors.Is(err, tenant.ErrNotFound) {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "user not found")
		return
	}
	if err != nil {
		respondTenantStoreError(c, "failed to look up user", err)
		return
	}
	cred, err := g.tenancy.stores.GetCredential(ctx, u.ID)
	if err != nil || !access.CheckPassword(cred.PasswordHash, req.OldPassword) {
		respondError(c, http.StatusForbidden, CodeForbidden, "old password does not match")
		return
	}
	hash, err := access.HashPassword(req.NewPassword)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to hash password")
		return
	}
	if err := g.tenancy.stores.SetCredential(ctx, u.ID, hash, false); err != nil {
		respondTenantStoreError(c, "failed to update password", err)
		return
	}
	token, expiresAt, err := access.IssueSessionToken(g.jwtSigningKey, g.config.JWTTokenTTL, u.ID, u.Username, c.GetString(authRoleKey), false, c.GetString(authTenantKey))
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to issue access token")
		return
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     "rlark_access_token",
		Value:    token,
		Path:     "/api/",
		HttpOnly: true,
		Secure:   c.Request.TLS != nil,
		SameSite: http.SameSiteStrictMode,
		Expires:  expiresAt,
	})
	g.triggerSSHPolicySync()
	c.JSON(http.StatusOK, gin.H{"ok": true, "token": token})
}

// handleResetPassword lets the platform admin reset a user's password to a
// generated one-time temporary password. The user must change it on first use.
func (g *Gateway) handleResetPassword(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	ctx := c.Request.Context()
	id := c.Param("userId")
	var u *tenant.User
	var err error
	if id != "" {
		u, err = g.tenancy.stores.GetUserByID(ctx, id)
	} else {
		u, err = g.lookupLegacyUsername(ctx, strings.TrimSpace(c.Param("username")))
	}
	switch {
	case errors.Is(err, tenant.ErrAmbiguousUsername):
		respondErrorWithDetails(c, http.StatusConflict, CodeConflict,
			"multiple accounts share this username; reset by user ID", map[string]any{"reason": "ambiguous_username"})
		return
	case errors.Is(err, tenant.ErrNotFound):
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "user not found")
		return
	case err != nil:
		respondTenantStoreError(c, "failed to look up user", err)
		return
	}
	if u == nil || u.Status != tenant.UserStatusActive {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "user not found")
		return
	}
	temporary, err := access.GenerateTemporaryPassword()
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to generate temporary password")
		return
	}
	hash, err := access.HashPassword(temporary)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to hash password")
		return
	}
	if err := g.tenancy.stores.SetCredential(ctx, u.ID, hash, true); err != nil {
		if errors.Is(err, tenant.ErrNotFound) {
			respondError(c, http.StatusNotFound, CodeResourceNotFound, "user not found")
			return
		}
		respondTenantStoreError(c, "failed to reset password", err)
		return
	}
	g.triggerSSHPolicySync()
	c.JSON(http.StatusOK, gin.H{"temporaryPassword": temporary, "mustChangePassword": true})
}

type defaultTenantRequest struct {
	TenantID string `json:"tenantId"`
}

// handleSetDefaultTenant records the caller's default tenant preference. The
// caller must be an active member of the tenant (the platform admin may pick
// any live tenant).
func (g *Gateway) handleSetDefaultTenant(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	var req defaultTenantRequest
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.TenantID) == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "tenantId is required")
		return
	}
	if _, _, ok := g.tenantAccess(c, req.TenantID, tenant.CapabilityTenantRead); !ok {
		return
	}
	if err := g.tenancy.stores.SetDefaultTenant(c.Request.Context(), c.GetString(authSubjectKey), req.TenantID); err != nil {
		respondTenantStoreError(c, "failed to set default tenant", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "defaultTenantId": req.TenantID})
}
