package httpapi

import (
	"errors"
	"net/http"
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

	if req.Username == "" || req.Password == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "username and password are required")
		return
	}

	currentUser, err := g.userProvider().Authenticate(c.Request.Context(), req.Username, req.Password)
	if err != nil {
		if errors.Is(err, access.ErrInvalidCredentials) {
			respondError(c, http.StatusUnauthorized, CodeUnauthorized, "invalid credentials")
		} else {
			respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "identity service is unavailable")
		}
		return
	}
	role := currentUser.Role

	token, expiresAt, err := g.issueJWT(req.Username, role)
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
	c.JSON(http.StatusOK, gin.H{
		"ok":        true,
		"role":      role,
		"token":     token,
		"expiresAt": expiresAt.UTC().Format(time.RFC3339),
	})
}

func (g *Gateway) issueJWT(username, role string) (string, time.Time, error) {
	return access.IssueToken(g.jwtSigningKey, g.config.JWTTokenTTL, username, role)
}
