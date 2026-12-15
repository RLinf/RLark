package server

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
)

func (s *Server) publicKeyStore(c *gin.Context) (security.PublicKeyStore, bool) {
	if !s.authorizeSecurity(c) {
		return nil, false
	}
	store, ok := s.securityKeys.(security.PublicKeyStore)
	if !ok {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "core public key storage unavailable"})
	}
	return store, ok
}
func (s *Server) handlePublicKeys(c *gin.Context) {
	store, ok := s.publicKeyStore(c)
	if !ok {
		return
	}
	limit, offset := 100, 0
	for key, values := range c.Request.URL.Query() {
		if len(values) != 1 {
			securityError(c, security.ErrInvalid)
			return
		}
		switch key {
		case "subject":
		case "limit", "offset":
			n, err := strconv.Atoi(values[0])
			if err != nil {
				securityError(c, security.ErrInvalid)
				return
			}
			if key == "limit" {
				limit = n
			} else {
				offset = n
			}
		default:
			securityError(c, security.ErrInvalid)
			return
		}
	}
	page, err := store.ListPublicKeys(c.Request.Context(), c.Query("subject"), limit, offset)
	if err != nil {
		securityError(c, err)
		return
	}
	c.JSON(http.StatusOK, page)
}
func (s *Server) handlePublicKeyCreate(c *gin.Context) {
	if !s.authorizeSecurity(c) {
		return
	}
	var req security.PublicKeyCreate
	if archiveapi.DecodeRequest(c.Writer, c.Request, &req) != nil {
		securityError(c, security.ErrInvalid)
		return
	}
	input, err := req.LegacyInput()
	if err != nil {
		securityError(c, err)
		return
	}
	key, err := s.securityKeys.Create(c.Request.Context(), input)
	if err != nil {
		securityError(c, err)
		return
	}
	view, err := security.PublicKeyView(*key)
	if err != nil {
		securityError(c, err)
		return
	}
	c.JSON(http.StatusCreated, view)
}
func (s *Server) handlePublicKeyGet(c *gin.Context) {
	store, ok := s.publicKeyStore(c)
	if !ok {
		return
	}
	if len(c.Request.URL.Query()) != 0 {
		securityError(c, security.ErrInvalid)
		return
	}
	key, err := store.GetPublicKey(c.Request.Context(), c.Param("id"))
	if err != nil {
		securityError(c, err)
		return
	}
	c.JSON(http.StatusOK, key)
}
func (s *Server) handlePublicKeyDelete(c *gin.Context) {
	store, ok := s.publicKeyStore(c)
	if !ok {
		return
	}
	if len(c.Request.URL.Query()) != 0 {
		securityError(c, security.ErrInvalid)
		return
	}
	if err := store.DeletePublicKey(c.Request.Context(), c.Param("id")); err != nil {
		securityError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
