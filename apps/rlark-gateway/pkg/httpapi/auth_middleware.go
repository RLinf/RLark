package httpapi

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
)

const (
	authSubjectKey = "auth.subject"
	authRoleKey    = "auth.role"
)

func (g *Gateway) requireJWT() gin.HandlerFunc {
	return func(c *gin.Context) {
		tokenString := ""
		if header := c.GetHeader("Authorization"); header != "" {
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

		c.Set(authSubjectKey, claims.Subject)
		c.Set(authRoleKey, claims.Role)
		c.Next()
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
