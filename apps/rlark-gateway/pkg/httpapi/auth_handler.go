package httpapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
)

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type authClaims = access.Claims

func (g *Gateway) handleLogin(c *gin.Context) {
	var req loginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "invalid request body")
		return
	}

	if req.Username == "" || req.Password == "" || (g.tenancy == nil && strings.HasSuffix(req.Username, "@") && access.CapabilitiesOf(g.userProvider()).TenantLogin != nil) {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "username and password are required")
		return
	}

	currentUser, verifiedTenant, err := g.authenticateLogin(c.Request.Context(), req.Username, req.Password)
	if err != nil {
		if errors.Is(err, access.ErrInvalidCredentials) {
			respondError(c, http.StatusUnauthorized, CodeUnauthorized, "invalid credentials")
		} else {
			respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "identity service is unavailable")
		}
		return
	}
	if !activeIdentity(currentUser) {
		respondError(c, http.StatusUnauthorized, CodeUnauthorized, "invalid credentials")
		return
	}
	role := currentUser.Role

	tenantID, ok := g.loginTenant(c, currentUser.ID, role, req.Username)
	if !ok {
		return
	}
	if verifiedTenant != "" && g.config.TenantMVP && verifiedTenant != tenantID {
		respondError(c, http.StatusUnauthorized, CodeUnauthorized, "invalid credentials")
		return
	}
	token, expiresAt, err := access.IssueSessionToken(g.jwtSigningKey, g.config.JWTTokenTTL, currentUser.ID, currentUser.Username, role, currentUser.MustChangePassword, tenantID)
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
	response := gin.H{
		"ok":        true,
		"role":      role,
		"token":     token,
		"expiresAt": expiresAt.UTC().Format(time.RFC3339),
	}
	if currentUser.MustChangePassword {
		response["mustChangePassword"] = true
	}
	c.JSON(http.StatusOK, response)
}

// authenticateLogin validates the provider-selected membership before issuing a session.
func (g *Gateway) authenticateLogin(ctx context.Context, login, password string) (*access.User, string, error) {
	provider := g.userProvider()
	scoped := access.CapabilitiesOf(provider).TenantLogin
	name, qualifier, qualified := strings.Cut(login, "@")
	if qualified && scoped != nil {
		if name == "" || qualifier == "" || strings.Contains(qualifier, "@") {
			return nil, "", access.ErrInvalidCredentials
		}
		user, id, err := scoped.AuthenticateInTenant(ctx, name, qualifier, password)
		if err == nil && (id == "" || user == nil || user.Role == roleAdmin || !slices.Contains(user.TenantIDs, id)) {
			return nil, "", access.ErrInvalidCredentials
		}
		return user, id, err
	}
	// External providers without a tenant login contract own the complete key.
	user, err := provider.ResolveIdentity(ctx, access.AuthCredential{Type: access.CredentialTypePassword, Username: login, Password: password})
	return user, "", err
}

func (g *Gateway) issueJWT(userID, username, role string) (string, time.Time, error) {
	return access.IssueToken(g.jwtSigningKey, g.config.JWTTokenTTL, userID, username, role)
}
