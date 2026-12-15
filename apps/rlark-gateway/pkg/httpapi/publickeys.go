package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
)

const publicKeysPath = "/api/core/v1/ssh-public-keys"

func (g *Gateway) corePublicKeyCall(c *gin.Context, method, path string, query url.Values, input, output any) bool {
	data, status, err := g.callCoreSecurity(c.Request.Context(), method, path, query, input)
	if err != nil {
		respondError(c, 503, CodeUpstreamUnavailable, "core public key service unavailable")
		return false
	}
	if status < 200 || status >= 300 {
		g.coreSecurityError(c, status)
		return false
	}
	if output != nil && json.Unmarshal(data, output) != nil {
		respondError(c, 502, CodeUpstreamUnavailable, "invalid core public key response")
		return false
	}
	return true
}
func (g *Gateway) listCorePublicKeys(c *gin.Context) {
	items := []map[string]any{}
	for offset := 0; ; {
		var page security.PublicKeyPage
		if !g.corePublicKeyCall(c, http.MethodGet, publicKeysPath, url.Values{"subject": {c.Query("user")}, "limit": {"500"}, "offset": {strconv.Itoa(offset)}}, nil, &page) {
			return
		}
		for _, key := range page.Items {
			items = append(items, map[string]any{"id": key.ID, "user": key.Subject.Name, "public_key": key.PublicKey, "added_at": key.CreatedAt, "notes": key.Notes})
		}
		if !page.HasMore {
			break
		}
		if len(page.Items) == 0 {
			respondError(c, 502, CodeUpstreamUnavailable, "invalid core public key page")
			return
		}
		offset += len(page.Items)
	}
	c.JSON(http.StatusOK, items)
}
func (g *Gateway) createCorePublicKey(c *gin.Context, req createSSHUserKeyRequest) {
	var key security.PublicKey
	if !g.corePublicKeyCall(c, http.MethodPost, publicKeysPath, nil, security.PublicKeyCreate{Subject: security.SSHSubject{Kind: "ssh-user", Name: req.User}, PublicKey: req.PublicKey}, &key) {
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": key.ID, "user": key.Subject.Name, "public_key": key.PublicKey, "added_at": key.CreatedAt})
}
func (g *Gateway) deleteCorePublicKey(c *gin.Context) {
	id := c.Param("id")
	if !strings.HasPrefix(id, "sk-") || c.Query("user") == "" {
		respondError(c, 400, CodeInvalidRequest, "stable key ID and user are required")
		return
	}
	var key security.PublicKey
	if !g.corePublicKeyCall(c, http.MethodGet, publicKeysPath+"/"+url.PathEscape(id), nil, nil, &key) {
		return
	}
	if key.Subject.Name != c.Query("user") {
		respondError(c, 404, CodeResourceNotFound, "SSH key not found")
		return
	}
	if !g.corePublicKeyCall(c, http.MethodDelete, publicKeysPath+"/"+url.PathEscape(id), nil, nil, nil) {
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
