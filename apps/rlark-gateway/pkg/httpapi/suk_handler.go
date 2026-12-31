package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
)

type sshUserKeyItem struct {
	LoginName string                 `json:"loginName"`
	Status    *security.SSHKeyStatus `json:"status,omitempty"`
	ID        string                 `json:"id"`
	OwnerID   string                 `json:"ownerId,omitempty"`
	Name      string                 `json:"name"`
	User      string                 `json:"user"` // Compatibility label for older Gateway clients.
	PublicKey string                 `json:"public_key"`
	AddedAt   time.Time              `json:"added_at"`
	Notes     string                 `json:"notes,omitempty"`
}

type createSSHUserKeyRequest struct {
	Name      string `json:"name"`
	User      string `json:"user,omitempty"`
	PublicKey string `json:"public_key" binding:"required"`
	Notes     string `json:"notes,omitempty"`
}

// SSH key catalogs require a single selected tenant, including for operators.
func (g *Gateway) sshKeyTenant(c *gin.Context) (string, bool) {
	scope, ok := g.declarationScope(c)
	if !ok {
		return "", false
	}
	if len(scope.tenants) != 1 {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "select a tenant via "+tenantHeader)
		return "", false
	}
	return scope.tenants[0], true
}

func (g *Gateway) handleListSSHUserKeys(c *gin.Context) {
	tenantID, ok := g.sshKeyTenant(c)
	if !ok {
		return
	}
	operator := c.GetString(authRoleKey) == roleAdmin
	var owner, login string
	if !operator {
		owner, _, ok = g.resolveCreatorIdentity(c)
		if !ok {
			return
		}
		if owner == "" {
			respondError(c, http.StatusForbidden, CodeForbidden, "a tenant user identity is required")
			return
		}
		login = personalLogin(owner)
	}
	catalog, ok := g.sshCatalog(c, tenantID, login)
	if !ok {
		return
	}
	filter := c.Query("user")
	result := []sshUserKeyItem{}
	for _, record := range catalog {
		if (operator || (owner != "" && record.OwnerID == owner)) && (filter == "" || record.Name == filter) {
			if operator && record.Status != nil {
				record.Status = &security.SSHKeyStatus{Fingerprint: record.Status.Fingerprint, KeyType: record.Status.KeyType}
			}
			result = append(result, record)
		}
	}
	c.Header(tenantHeader, tenantID)
	c.JSON(http.StatusOK, result)
}

func (g *Gateway) handleSSHDirectory(c *gin.Context) {
	tenantID, ok := g.sshKeyTenant(c)
	if !ok {
		return
	}
	rows, ok := g.sshDirectory(c, tenantID)
	if ok {
		c.Header(tenantHeader, tenantID)
		c.JSON(http.StatusOK, rows)
	}
}

// The picker and workload admission share the same personal scope. Operator
// inventory access does not confer permission to grant another user's keys.
func (g *Gateway) sshDirectory(c *gin.Context, tenantID string) ([]sshUserKeyItem, bool) {
	if c.GetString(authSubjectKey) == "" || c.GetString(authRoleKey) != "user" {
		respondError(c, 403, CodeForbidden, "a tenant user identity is required")
		return nil, false
	}
	owner, _, ok := g.resolveCreatorIdentity(c)
	if !ok {
		return nil, false
	}
	active, err := g.sshMemberActive(c.Request.Context(), tenantID, owner)
	if err != nil {
		sshError(c, err)
		return nil, false
	}
	if !active || owner == "" {
		respondError(c, 403, CodeForbidden, "active tenant membership required")
		return nil, false
	}
	rows, ok := g.sshCatalog(c, tenantID, personalLogin(owner))
	if !ok {
		return nil, false
	}
	result := []sshUserKeyItem{}
	for _, k := range rows {
		if k.OwnerID == owner {
			k.Notes = ""
			k.Status = nil
			result = append(result, k)
		}
	}
	return result, true
}

func (g *Gateway) personalSSHScope(c *gin.Context) (string, string, bool) {
	tenantID, ok := g.sshKeyTenant(c)
	if !ok {
		return "", "", false
	}
	owner := c.GetString(authSubjectKey)
	if owner == "" || c.GetString(authRoleKey) == roleAdmin {
		respondError(c, 403, CodeForbidden, "a tenant user identity is required")
		return "", "", false
	}
	owner, _, ok = g.resolveCreatorIdentity(c)
	if !ok {
		return "", "", false
	}
	return tenantID, owner, true
}

func (g *Gateway) handleCreateSSHUserKey(c *gin.Context) {
	tenantID, owner, ok := g.personalSSHScope(c)
	if !ok {
		return
	}
	var req createSSHUserKeyRequest
	if err := archiveapi.DecodeRequest(c.Writer, c.Request, &req); err != nil {
		respondError(c, 400, CodeInvalidRequestBody, "invalid public key request")
		return
	}
	if req.Name == "" {
		req.Name = req.User
	}
	if req.User != "" && req.User != req.Name {
		respondError(c, 400, CodeInvalidArgument, "conflicting SSH key names")
		return
	}
	input, err := personalInput(owner, req)
	if err != nil {
		sshError(c, err)
		return
	}
	ctx := c.Request.Context()
	active, err := g.sshMemberActive(ctx, tenantID, owner)
	if err != nil {
		sshError(c, err)
		return
	}
	if !active {
		respondError(c, 403, CodeForbidden, "active tenant membership required")
		return
	}
	store, err := g.keyManager()
	if err != nil {
		sshError(c, err)
		return
	}
	k, err := store.Create(ctx, tenantID, input)
	if errors.Is(err, security.ErrConflict) {
		// Preserve the duplicate-material hint without sending the tenant
		// inventory (or any other account's device information) to the UI.
		if keys, lookupErr := listSSHKeys(ctx, store, tenantID, ""); lookupErr == nil {
			material, parseErr := sshKeyMaterial(input.PublicKey)
			for _, key := range keys {
				if other, err := sshKeyMaterial(key.PublicKey); parseErr == nil && err == nil && other == material {
					respondErrorWithDetails(c, http.StatusConflict, CodeResourceConflict, "public key already registered in this tenant", map[string]any{"reason": "ssh_public_key_registered"})
					return
				}
			}
		}
	}
	if err != nil {
		sshError(c, err)
		return
	}
	item, err := sshItem(tenantID, *k)
	if err != nil || item.OwnerID != owner {
		sshError(c, security.ErrConflict)
		return
	}
	c.JSON(http.StatusOK, item)
}

func (g *Gateway) handleRenameSSHUserKey(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if archiveapi.DecodeRequest(c.Writer, c.Request, &req) != nil || !validKeyName(req.Name) {
		respondError(c, 400, CodeInvalidRequestBody, "valid key name required")
		return
	}
	g.mutatePersonalKey(c, req.Name)
}

func (g *Gateway) handleDeleteSSHUserKey(c *gin.Context) {
	g.mutatePersonalKey(c, "")
}

func (g *Gateway) mutatePersonalKey(c *gin.Context, name string) {
	scope, owner, ok := g.personalSSHScope(c)
	if !ok {
		return
	}
	id := c.Param("id")
	ctx := c.Request.Context()
	store, err := g.keyManager()
	if err != nil {
		sshError(c, err)
		return
	}
	for attempt := 0; attempt < 3; attempt++ {
		k, err := store.GetPublicKey(ctx, scope, id)
		if err != nil {
			sshError(c, err)
			return
		}
		if k.ID != id || k.TenantID != scope || k.ManagedBy != gatewayManager {
			sshError(c, security.ErrNotFound)
			return
		}
		cfg, err := readConfig(*k)
		if err != nil {
			sshError(c, err)
			return
		}
		if cfg.OwnerID != owner {
			sshError(c, security.ErrNotFound)
			return
		}
		if name == "" {
			err = store.DeletePublicKey(ctx, scope, id, k.Version)
		} else {
			// Retain opaque additions made by other versions of this manager.
			var fields map[string]json.RawMessage
			if json.Unmarshal(k.ManagerConfig, &fields) != nil {
				sshError(c, security.ErrConflict)
				return
			}
			fields["name"], _ = json.Marshal(name)
			req := k.Input()
			req.ManagerRef = name
			req.ManagerConfig, err = json.Marshal(fields)
			if err != nil {
				sshError(c, security.ErrConflict)
				return
			}
			active, lookupErr := g.sshMemberActive(ctx, scope, owner)
			if lookupErr != nil {
				sshError(c, lookupErr)
				return
			}
			req.AccessPolicy = personalPolicy(active)
			err = store.Update(ctx, scope, id, k.Version, req)
		}
		if errors.Is(err, security.ErrConflict) {
			continue
		}
		if err != nil {
			sshError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
		return
	}
	sshError(c, security.ErrConflict)
}

func sshError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, security.ErrCatalog):
		respondError(c, 503, CodeUpstreamUnavailable, "SSH key store unavailable")
	case errors.Is(err, security.ErrInvalid):
		respondError(c, 400, CodeInvalidArgument, "invalid SSH key request")
	case errors.Is(err, security.ErrNotFound):
		respondError(c, 404, CodeResourceNotFound, "SSH key not found")
	case errors.Is(err, security.ErrConflict):
		respondError(c, 409, CodeResourceConflict, "SSH key or manager configuration conflict")
	default:
		respondError(c, 503, CodeUpstreamUnavailable, "SSH key store unavailable")
	}
}
