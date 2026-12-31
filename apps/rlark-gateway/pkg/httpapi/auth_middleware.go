package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

const (
	authIdentityKey   = "auth.identity"
	authTenantKey     = "auth.tenant"
	authSubjectKey    = "auth.subject"
	authUsernameKey   = "auth.username"
	authRoleKey       = "auth.role"
	authMustChangeKey = "auth.mustChangePassword"
)

func activeIdentity(u *access.User) bool {
	return u != nil && !u.Disabled && u.ID != "" && u.Username != "" && (u.Role == roleAdmin || u.Role == "user")
}

// Check the stable subject and platform role against the current directory.
// Tenant memberships are resolved separately by the tenancy store.
func (g *Gateway) authoritativeIdentity(ctx context.Context, subject, role string) (*access.User, error) {
	u, err := g.users.GetUser(ctx, subject)
	if errors.Is(err, access.ErrUserNotFound) || errors.Is(err, tenant.ErrNotFound) || errors.Is(err, tenant.ErrAmbiguousUsername) {
		return nil, access.ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if !activeIdentity(u) || u.ID != subject || u.Role != role {
		return nil, access.ErrInvalidCredentials
	}
	return u, nil
}

// Reuse the request's verified directory record for scope, profile and creator
// lookups. Never share this snapshot between requests or across subjects.
func (g *Gateway) requestUser(c *gin.Context, id string) (*access.User, error) {
	if value, ok := c.Get(authIdentityKey); ok {
		if u, ok := value.(*access.User); ok && u.ID == id {
			return u, nil
		}
	}
	return g.userProvider().GetUser(c.Request.Context(), id)
}

func (g *Gateway) requireJWT() gin.HandlerFunc {
	return func(c *gin.Context) {
		tokenString := ""
		if tabToken, explicit := terminalTabToken(c); explicit {
			tokenString = tabToken
		} else if header := c.GetHeader("Authorization"); header != "" {
			parts := strings.SplitN(header, " ", 2)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
				respondError(c, http.StatusUnauthorized, CodeUnauthorized, "invalid authorization header")
				return
			}
			tokenString = parts[1]
		} else if cookie, err := c.Cookie("rlark_access_token"); err == nil {
			tokenString = cookie
		}
		if tokenString == "" {
			respondError(c, http.StatusUnauthorized, CodeUnauthorized, "authentication required")
			return
		}

		claims, valid := access.VerifyToken(g.jwtSigningKey, tokenString)
		if !valid {
			respondError(c, http.StatusUnauthorized, CodeUnauthorized, "invalid or expired access token")
			return
		}

		if g.usersAuthoritative {
			// A legacy name-only token cannot prove an external subject ID.
			if claims.Username == "" {
				respondError(c, http.StatusUnauthorized, CodeUnauthorized, "sign in again to verify identity")
				return
			}
			caller, err := g.authoritativeIdentity(c.Request.Context(), claims.Subject, claims.Role)
			if errors.Is(err, access.ErrInvalidCredentials) {
				respondError(c, http.StatusUnauthorized, CodeUnauthorized, "session identity is unavailable")
				return
			}
			if err != nil {
				respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "identity service is unavailable")
				return
			}
			claims.Username = caller.Username
			claims.MustChangePassword = claims.MustChangePassword || caller.MustChangePassword
			c.Set(authIdentityKey, caller)
		} else if g.tenancy != nil {
			// Sessions issued before stable subjects carry only a login name.
			// Select the lookup by token format so a username can never shadow an ID.
			lookup := g.tenancy.stores.GetUserByID
			if claims.Username == "" {
				lookup = g.lookupLegacyUsername
			}
			caller, err := lookup(c.Request.Context(), claims.Subject)
			if err != nil && !errors.Is(err, tenant.ErrNotFound) && !errors.Is(err, tenant.ErrAmbiguousUsername) {
				storeUnavailableError().respond(c)
				return
			}
			if err != nil || caller == nil || caller.ID == "" || (claims.Username == "" && caller.LoginTenantID != "") || caller.Status != tenant.UserStatusActive || caller.PlatformRole != claims.Role {
				(&tenantAPIError{status: http.StatusUnauthorized, code: CodeUnauthorized, message: "session identity is unavailable", reason: "identity_unavailable"}).respond(c)
				return
			}
			claims.Subject, claims.Username = caller.ID, caller.Username
		}
		if !g.bindLoginTenant(c, claims) {
			return
		}
		c.Set(authSubjectKey, claims.Subject)
		c.Set(authUsernameKey, claims.Username)
		c.Set(authRoleKey, claims.Role)
		c.Set(authMustChangeKey, claims.MustChangePassword)
		c.Next()
	}
}

// restrictMustChangePassword blocks every endpoint except reading the own
// profile and changing the own password while the token carries the
// must-change-password restriction issued after a temporary password login.
func restrictMustChangePassword() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !c.GetBool(authMustChangeKey) {
			c.Next()
			return
		}
		path := c.FullPath()
		if (c.Request.Method == http.MethodGet && path == "/api/v1/users/me") ||
			(c.Request.Method == http.MethodPatch && path == "/api/v1/users/me/password") {
			c.Next()
			return
		}
		respondErrorWithDetails(c, http.StatusForbidden, CodeForbidden,
			"password change required before using the platform",
			map[string]any{"reason": "password_change_required"})
	}
}

func requireAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetString(authRoleKey) != "admin" {
			respondError(c, http.StatusForbidden, CodeForbidden, "administrator access required")
			return
		}
		c.Next()
	}
}
