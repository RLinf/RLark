package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/coreclient"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
)

func delegatedScope(s tenantScope) archiveapi.Scope {
	return archiveapi.Scope{All: s.admin, Tenants: s.tenants}
}
func coreArchiveError(c *gin.Context, err error) {
	var remote *coreclient.Error
	if errors.As(err, &remote) {
		switch remote.Status {
		case 400:
			respondError(c, 400, CodeInvalidQueryParameter, "unsupported archive request")
			return
		case 403:
			respondError(c, 403, CodeForbidden, "archive scope denied")
			return
		case 404:
			respondError(c, 404, CodeResourceNotFound, "archive record not found")
			return
		case 409:
			respondError(c, 409, CodeResourceConflict, "archive identity or revision conflict")
			return
		}
	}
	respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "core archive unavailable")
}
func (g *Gateway) listCoreArchive(c *gin.Context, kind string) {
	scope, ok := g.tenantScopeFor(c, kind)
	if !ok || !authorizeTenantQuery(c, scope) {
		return
	}
	opts, err := g.parseListOptions(c)
	if err != nil {
		respondInvalidQueryParam(c, err)
		return
	}
	page, err := g.archiveClient.List(c.Request.Context(), archiveapi.Query{Scope: delegatedScope(scope), Kind: kind, View: "latest", Options: opts})
	if err != nil {
		coreArchiveError(c, err)
		return
	}
	items := make([]map[string]any, 0, len(page.Items))
	for _, snapshot := range page.Items {
		var item map[string]any
		if json.Unmarshal(snapshot.Object, &item) != nil {
			coreArchiveError(c, errors.New("invalid snapshot"))
			return
		}
		normalizeTenantMap(item)
		if kind == "tasks" {
			injectTensorBoardProxyIntoMap(item)
		}
		items = append(items, item)
	}
	c.JSON(200, gin.H{"items": items, "total": page.Total, "limit": page.Limit, "offset": page.Offset, "hasMore": page.HasMore})
}
func (g *Gateway) getCoreArchive(c *gin.Context, kind string) {
	scope, ok := g.tenantScopeFor(c, kind)
	if !ok || !authorizeTenantQuery(c, scope) {
		return
	}
	item, err := g.archiveClient.Get(c.Request.Context(), archiveapi.Lookup{Scope: delegatedScope(scope), Ref: archiveapi.Ref{Kind: kind, Namespace: c.Query("namespace"), Name: c.Param("name")}})
	if err != nil {
		coreArchiveError(c, err)
		return
	}
	var object map[string]any
	if json.Unmarshal(item.Object, &object) != nil {
		coreArchiveError(c, errors.New("invalid snapshot"))
		return
	}
	normalizeTenantMap(object)
	if kind == "tasks" {
		injectTensorBoardProxyIntoMap(object)
	}
	c.JSON(200, object)
}
func (g *Gateway) restoreCoreJob(c *gin.Context, scope tenantScope) {
	if g.archiveClient == nil {
		respondError(c, 503, CodeUpstreamUnavailable, "core restore unavailable")
		return
	}
	job, err := g.archiveClient.RestoreJob(c.Request.Context(), delegatedScope(scope), c.Param("name"))
	if err != nil {
		coreArchiveError(c, err)
		return
	}
	c.JSON(http.StatusOK, job)
}
func (g *Gateway) handleSnapshotQuery(c *gin.Context) {
	var req archiveapi.Query
	if archiveapi.DecodeRequest(c.Writer, c.Request, &req) != nil {
		respondError(c, 400, CodeInvalidRequestBody, "invalid snapshot query")
		return
	}
	scope, ok := g.tenantScopeFor(c, req.Kind)
	if !ok {
		return
	}
	if g.archiveClient == nil {
		respondError(c, 503, CodeUpstreamUnavailable, "core archive unavailable")
		return
	}
	req.Scope = delegatedScope(scope)
	page, err := g.archiveClient.List(c.Request.Context(), req)
	if err != nil {
		coreArchiveError(c, err)
		return
	}
	c.JSON(200, page)
}
