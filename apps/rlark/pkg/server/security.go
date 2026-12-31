package server

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
)

func (s *Server) authorizeSecurity(c *gin.Context) bool {
	if !auth.PermissionChecker.IsAdmin(GetCertMetaFromContext(c)) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "admin permission required"})
		return false
	}
	if s.securityKeys == nil {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "core security storage unavailable"})
		return false
	}
	return true
}

func securityError(c *gin.Context, err error) {
	status, message := http.StatusServiceUnavailable, "core security storage unavailable"
	switch {
	case errors.Is(err, security.ErrCatalog):
		status, message = http.StatusServiceUnavailable, "core security storage unavailable"
	case errors.Is(err, security.ErrInvalid):
		status, message = http.StatusBadRequest, "invalid SSH key request"
	case errors.Is(err, security.ErrConflict):
		status, message = http.StatusConflict, "SSH key already exists or conflicts"
	case errors.Is(err, security.ErrNotFound):
		status, message = http.StatusNotFound, "SSH key not found"
	}
	c.JSON(status, gin.H{"error": message})
}
