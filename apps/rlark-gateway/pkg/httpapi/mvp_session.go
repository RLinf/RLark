package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

// Resolve a sign-in suffix against active memberships in the configured directory.
// The built-in member may omit the suffix to select its reserved default tenant.
func (g *Gateway) loginTenant(c *gin.Context, subject, role, login string) (string, bool) {
	if !g.config.TenantMVP {
		return "", true
	}
	_, suffix, qualified := strings.Cut(login, "@")
	// A provider without tenant login treats an email as an opaque identity.
	// An ordinary MVP session still needs exactly one visible membership.
	opaqueEmail := qualified && access.CapabilitiesOf(g.userProvider()).TenantLogin == nil
	qualified = qualified && !opaqueEmail
	if role == roleAdmin {
		if qualified {
			respondError(c, http.StatusUnauthorized, CodeUnauthorized, "invalid credentials")
			return "", false
		}
		return "", true
	}
	if !opaqueEmail && !qualified && (login != "user" || subject != tenant.ReservedUserUserID) {
		respondError(c, http.StatusUnauthorized, CodeUnauthorized, "invalid credentials")
		return "", false
	}
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return "", false
	}
	ctx := c.Request.Context()
	memberships, err := g.subjectMemberships(ctx, subject)
	if err != nil {
		storeUnavailableError().respond(c)
		return "", false
	}
	var selected string
	for _, m := range memberships {
		if m.Status != tenant.MembershipStatusActive || (!opaqueEmail && !qualified && m.TenantID != tenant.DefaultID) {
			continue
		}
		t, err := g.tenancy.stores.GetTenant(ctx, m.TenantID)
		if errors.Is(err, tenant.ErrNotFound) {
			continue
		}
		if err != nil {
			storeUnavailableError().respond(c)
			return "", false
		}
		if !directoryTenantVisible(t) || (qualified && (suffix == "" || (suffix != t.ID && suffix != t.DisplayName))) {
			continue
		}
		if selected != "" && selected != t.ID {
			respondError(c, http.StatusUnauthorized, CodeUnauthorized, "sign in with username@tenantname")
			return "", false
		}
		selected = t.ID
	}
	if selected == "" {
		respondError(c, http.StatusUnauthorized, CodeUnauthorized, "account has no matching workspace")
		return "", false
	}
	return selected, true
}

// The tenant selected during member sign-in also scopes path-based administration
// and the terminal's query parameter. Resource handlers continue checking membership.
func (g *Gateway) bindLoginTenant(c *gin.Context, claims *access.Claims) bool {
	if !g.config.TenantMVP || claims.Role == roleAdmin {
		return true
	}
	if claims.TenantID == "" {
		respondError(c, http.StatusUnauthorized, CodeUnauthorized, "sign in again to select a tenant")
		return false
	}
	path := c.FullPath()
	requested := []string{c.GetHeader(tenantHeader)}
	if strings.HasPrefix(path, "/api/v1/tenants/:id") {
		requested = append(requested, c.Param("id"))
	}
	if strings.HasSuffix(path, "/pods/:name/terminal") {
		requested = append(requested, c.Query("tenant"))
	}
	for _, id := range requested {
		if id != "" && id != claims.TenantID {
			tenantUnavailableError("tenant_unavailable").respond(c)
			return false
		}
	}
	c.Request.Header.Set(tenantHeader, claims.TenantID)
	c.Set(authTenantKey, claims.TenantID)
	return true
}
