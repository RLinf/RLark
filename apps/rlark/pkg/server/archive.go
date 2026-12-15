package server

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/archive"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

func (s *Server) authorizeArchive(c *gin.Context) bool {
	if !auth.PermissionChecker.IsAdmin(GetCertMetaFromContext(c)) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "archive delegation requires admin certificate"})
		return false
	}
	if s.archiveStore == nil {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "archive storage unavailable"})
		return false
	}
	return true
}
func archiveError(c *gin.Context, err error) {
	status, message := http.StatusServiceUnavailable, "archive storage unavailable"
	switch {
	case errors.Is(err, archive.ErrInvalid), apierrors.IsInvalid(err):
		status, message = http.StatusBadRequest, "invalid or unsupported archive request"
	case errors.Is(err, archive.ErrNotFound):
		status, message = http.StatusNotFound, "archive record not found"
	case errors.Is(err, archive.ErrForbidden), apierrors.IsForbidden(err):
		status, message = http.StatusForbidden, "archive scope denied"
	case errors.Is(err, archive.ErrConflict), apierrors.IsAlreadyExists(err), apierrors.IsConflict(err):
		status, message = http.StatusConflict, "archive identity or revision conflict"
	}
	c.JSON(status, gin.H{"error": message})
}
