package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/coreclient"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

func delegatedScope(s tenantScope) archiveapi.Scope {
	scope := archiveapi.Scope{All: s.admin, Tenants: s.tenants}
	for name := range s.bindings["nodes"] {
		scope.SharedNodes = append(scope.SharedNodes, name)
	}
	sort.Strings(scope.SharedNodes)
	return scope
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

// Both restoration and explicit deletion require authorization on the saved Job.
func (g *Gateway) authorizedJobSnapshot(ctx context.Context, scope tenantScope, name string) (*api.Job, *archiveapi.Snapshot, error) {
	source, err := g.archiveClient.Get(ctx, archiveapi.Lookup{Scope: delegatedScope(scope), Ref: archiveapi.Ref{Kind: "jobs", Name: name}})
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", errCoreArchiveLookup, err)
	}
	var saved api.Job
	if source == nil || json.Unmarshal(source.Object, &saved) != nil ||
		source.Ref.Kind != "jobs" || source.Ref.Name != name || saved.Name != name ||
		source.Ref.Namespace != "" || saved.Namespace != "" ||
		source.Ref.UID == "" || string(saved.UID) != source.Ref.UID || source.Revision == "" ||
		source.Tenant == "" || coretenant.IDOf(&saved) != source.Tenant {
		return nil, nil, fmt.Errorf("%w: inconsistent Job snapshot", errCoreArchiveLookup)
	}
	if err := scope.checkObject("jobs", &saved); err != nil {
		return nil, nil, err
	}
	return &saved, source, nil
}

func (g *Gateway) deleteJobWithArchive(ctx context.Context, scope tenantScope, name string, a *resourceAccessor) error {
	saved, source, err := g.authorizedJobSnapshot(ctx, scope, name)
	if err != nil {
		return err
	}
	// Only a real management API NotFound means that the Job is archive-only.
	// A scope denial also looks like NotFound to the caller.
	obj, lookupErr := a.get(ctx, "", name, metav1.GetOptions{})
	if lookupErr == nil {
		live, ok := obj.(*api.Job)
		if !ok || live == nil || live.Name != name || live.ResourceVersion == "" {
			return apierrors.NewServiceUnavailable("cannot verify active Job identity")
		}
		if err := scope.checkObject("jobs", live); err != nil {
			return err
		}
		if live.UID != saved.UID || coretenant.IDOf(live) != source.Tenant {
			return apierrors.NewConflict(api.GroupVersion.WithResource("jobs").GroupResource(), name, errors.New("stale Job snapshot"))
		}
		opts := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &live.UID, ResourceVersion: &live.ResourceVersion}}
		if err := a.delete(ctx, "", name, opts); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	} else if !apierrors.IsNotFound(lookupErr) {
		return lookupErr
	}

	req := archiveapi.DeleteJobRequest{Scope: delegatedScope(scope), SourceUID: source.Ref.UID, SourceRevision: source.Revision}
	err = g.archiveClient.DeleteJobSnapshot(ctx, req, name)
	// The accepted live deletion can itself advance the snapshot. Reauthorize
	// one newer revision of that UID without replaying the management delete.
	var remote *coreclient.Error
	if lookupErr == nil && errors.As(err, &remote) && remote.Status == http.StatusConflict {
		_, current, readErr := g.authorizedJobSnapshot(ctx, scope, name)
		if readErr != nil {
			return readErr
		}
		if current.Ref.UID == source.Ref.UID && current.Tenant == source.Tenant && current.Revision != source.Revision {
			req.SourceRevision = current.Revision
			err = g.archiveClient.DeleteJobSnapshot(ctx, req, name)
		}
	}
	if err != nil {
		return fmt.Errorf("%w: %w", errCoreArchiveLookup, err)
	}
	return nil
}

// Admit and restore the same snapshot for start, replace, and patch.
func (g *Gateway) restoreArchivedJob(ctx context.Context, scope tenantScope, name string, preconditions *metav1.PartialObjectMetadata, replacement writeRequest) (*api.Job, error) {
	saved, source, err := g.authorizedJobSnapshot(ctx, scope, name)
	if err != nil {
		return nil, err
	}
	if err := checkJobPreconditions(preconditions, saved); err != nil {
		return nil, err
	}
	req := archiveapi.RestoreRequest{Scope: delegatedScope(scope), SourceUID: source.Ref.UID, SourceRevision: source.Revision}
	if replacement.replace {
		// Only the full PUT spec is client-supplied. Admission uses the tenant
		// from the verified snapshot, and Core creates with this same spec.
		var incoming struct {
			Spec *api.JobSpec `json:"spec"`
		}
		if err := json.Unmarshal(replacement.body, &incoming); err != nil || incoming.Spec == nil || len(incoming.Spec.Tasks) == 0 {
			return nil, apierrors.NewBadRequest("archived Job replacement requires a valid spec with tasks")
		}
		if replacement.edit && g.tenancy != nil {
			if err := g.resolveEditedJobDomain(ctx, saved, incoming.Spec); err != nil {
				return nil, err
			}
		}
		saved.Spec = *incoming.Spec
		req.ReplacementSpec = incoming.Spec
	}
	if _, err := g.checkTenantJobScheduling(ctx, saved); err != nil {
		return nil, err
	}
	job, err := g.archiveClient.RestoreJob(ctx, req, name)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errCoreArchiveLookup, err)
	}
	if job == nil || job.Name != name {
		return nil, fmt.Errorf("%w: unexpected restored Job", errCoreArchiveLookup)
	}
	if err := scope.checkObject("jobs", job); err != nil {
		return nil, err
	}
	return job, nil
}
func (g *Gateway) handleSnapshotQuery(c *gin.Context) {
	var req archiveapi.Query
	if archiveapi.DecodeRequest(c.Writer, c.Request, &req) != nil {
		respondError(c, 400, CodeInvalidRequestBody, "invalid snapshot query")
		return
	}
	if err := archiveapi.ValidateRef(archiveapi.Ref{Kind: req.Kind, Name: "query"}, false); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "unsupported snapshot kind")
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
