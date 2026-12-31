package server

import (
	"net/http"
	"net/url"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// The compatibility route selects only the legacy default scope. Admin mTLS
// authenticates the Gateway, which resolves the business tenant before proxying.
func (s *Server) registerPublicKeyRoutes(core *gin.RouterGroup) {
	for _, prefix := range []string{"/ssh-public-keys", "/tenants/:tenantId/ssh-public-keys"} {
		core.GET(prefix, s.handlePublicKeys)
		core.POST(prefix, s.handlePublicKeyCreate)
		core.GET(prefix+"/:id", s.handlePublicKeyGet)
		core.PATCH(prefix+"/:id", s.handlePublicKeyUpdate)
		core.DELETE(prefix+"/:id", s.handlePublicKeyDelete)
	}
}

func (s *Server) publicKeyScope(c *gin.Context, list bool) (string, bool) {
	if !s.authorizeSecurity(c) {
		return "", false
	}
	scope, scoped := c.Params.Get("tenantId")
	if !scoped {
		scope = tenant.DefaultID
	}
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if !tenant.ValidID(scope) || err != nil || (!list && len(query) != 0) {
		securityError(c, security.ErrInvalid)
		return "", false
	}
	return scope, true
}

func (s *Server) handlePublicKeys(c *gin.Context) {
	scope, ok := s.publicKeyScope(c, true)
	if !ok {
		return
	}
	store := s.securityKeys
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
	page, err := store.ListPublicKeys(c.Request.Context(), scope, c.Query("subject"), limit, offset)
	if err != nil {
		securityError(c, err)
		return
	}
	c.JSON(http.StatusOK, page)
}
func (s *Server) handlePublicKeyCreate(c *gin.Context) {
	scope, ok := s.publicKeyScope(c, false)
	if !ok {
		return
	}
	var req security.CreateKey
	if archiveapi.DecodeRequest(c.Writer, c.Request, &req) != nil {
		securityError(c, security.ErrInvalid)
		return
	}
	input, err := security.ValidateCreate(req)
	if err != nil {
		securityError(c, err)
		return
	}
	key, err := s.securityKeys.Create(c.Request.Context(), scope, input)
	if err != nil {
		securityError(c, err)
		return
	}
	c.JSON(http.StatusCreated, key)
}
func (s *Server) handlePublicKeyGet(c *gin.Context) {
	scope, ok := s.publicKeyScope(c, false)
	if !ok {
		return
	}
	store := s.securityKeys
	key, err := store.GetPublicKey(c.Request.Context(), scope, c.Param("id"))
	if err != nil {
		securityError(c, err)
		return
	}
	c.JSON(http.StatusOK, key)
}
func (s *Server) handlePublicKeyDelete(c *gin.Context) {
	scope, ok := s.publicKeyScope(c, false)
	if !ok {
		return
	}
	store := s.securityKeys
	version := c.GetHeader("If-Match")
	if version == "" {
		securityError(c, security.ErrInvalid)
		return
	}
	if err := store.DeletePublicKey(c.Request.Context(), scope, c.Param("id"), version); err != nil {
		securityError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *Server) handlePublicKeyUpdate(c *gin.Context) {
	scope, ok := s.publicKeyScope(c, false)
	if !ok {
		return
	}
	var input security.CreateKey
	version := c.GetHeader("If-Match")
	if version == "" || archiveapi.DecodeRequest(c.Writer, c.Request, &input) != nil {
		securityError(c, security.ErrInvalid)
		return
	}
	if err := s.securityKeys.Update(c.Request.Context(), scope, c.Param("id"), version, input); err != nil {
		securityError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
