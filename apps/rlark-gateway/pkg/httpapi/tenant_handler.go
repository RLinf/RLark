package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

// overviewCacheTTL bounds how stale a tenant overview may be served from the
// in-process cache.
const overviewCacheTTL = 30 * time.Second

// respondTenancyNotConfigured answers management writes when the gateway runs
// without a PostgreSQL-backed tenancy store.
func respondTenancyNotConfigured(c *gin.Context) {
	respondError(c, http.StatusNotImplemented, CodeNotConfigured,
		"tenant management requires a configured persistence backend")
}

// respondTenantStoreError maps tenancy store sentinel errors onto the REST
// error contract.
func respondTenantStoreError(c *gin.Context, message string, err error) {
	switch {
	case errors.Is(err, tenant.ErrNotFound):
		respondErrorWithDetails(c, http.StatusNotFound, CodeResourceNotFound,
			"tenant is unavailable", map[string]any{"reason": "tenant_unavailable"})
	case errors.Is(err, tenant.ErrAdministratorRequired):
		respondError(c, http.StatusForbidden, CodeForbidden, "an active tenant administrator is required")
	case errors.Is(err, tenant.ErrLastAdministrator):
		respondErrorWithDetails(c, http.StatusConflict, CodeConflict, "at least one active tenant administrator is required", map[string]any{"reason": "last_admin"})
	case errors.Is(err, tenant.ErrLastOwner):
		respondErrorWithDetails(c, http.StatusConflict, CodeConflict,
			"the last active owner of a tenant cannot be removed or demoted",
			map[string]any{"reason": "last_owner"})
	case errors.Is(err, tenant.ErrAdminLimit):
		respondErrorWithDetails(c, http.StatusConflict, CodeConflict,
			fmt.Sprintf("a tenant cannot have more than %d administrative members", tenant.MaxTenantAdmins),
			map[string]any{"reason": "admin_limit"})
	case errors.Is(err, tenant.ErrProtectedSubject):
		respondError(c, http.StatusForbidden, CodeForbidden,
			"platform administrators are not manageable by a tenant")
	case errors.Is(err, tenant.ErrInvalidTransition):
		respondErrorWithDetails(c, http.StatusConflict, CodeConflict, message,
			map[string]any{"reason": "invalid_transition"})
	case errors.Is(err, tenant.ErrTenantNameTaken):
		respondErrorWithDetails(c, http.StatusConflict, CodeConflict, "tenant name is already in use",
			map[string]any{"reason": "tenant_name_taken", "field": "displayName"})
	case errors.Is(err, tenant.ErrAmbiguousUsername):
		respondErrorWithDetails(c, http.StatusConflict, CodeConflict, "name matches multiple accounts", map[string]any{"reason": "ambiguous_username"})
	case errors.Is(err, tenant.ErrUsernameTaken):
		respondErrorWithDetails(c, http.StatusConflict, CodeConflict, "username is already in use",
			map[string]any{"reason": "username_taken"})
	case errors.Is(err, tenant.ErrConflict):
		respondError(c, http.StatusConflict, CodeConflict, message)
	case errors.Is(err, tenant.ErrInvalidArgument):
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, err.Error())
	default:
		respondErrorWithDetails(c, http.StatusServiceUnavailable, CodeServiceUnavailable,
			"tenant service is temporarily unavailable", map[string]any{"reason": "store_unavailable"})
	}
}

// tenantAccess authorizes the caller against the tenant named in the URL path
// and returns the tenant plus the caller's roles in it. Non-members receive
// the uniform 404 tenant_unavailable answer; members lacking the capability
// receive 403. It never consults the X-RLark-Tenant header: path-addressed
// management routes authorize against the path tenant.
func (g *Gateway) tenantAccess(c *gin.Context, tenantID string, capability tenant.Capability) (*tenant.Tenant, []string, bool) {
	ctx := c.Request.Context()
	t, err := g.tenancy.stores.GetTenant(ctx, tenantID)
	if err != nil {
		respondTenantStoreError(c, "failed to read tenant", err)
		return nil, nil, false
	}
	isAdmin := c.GetString(authRoleKey) == roleAdmin
	roles := []string{tenant.RolePlatformAdmin}
	if !isAdmin {
		memberships, err := g.subjectMemberships(ctx, c.GetString(authSubjectKey))
		if err != nil {
			respondErrorWithDetails(c, http.StatusServiceUnavailable, CodeServiceUnavailable,
				"tenant service is temporarily unavailable", map[string]any{"reason": "store_unavailable"})
			return nil, nil, false
		}
		m := membershipFor(memberships, tenantID)
		if m == nil || m.Status != tenant.MembershipStatusActive || !directoryTenantVisible(t) {
			respondErrorWithDetails(c, http.StatusNotFound, CodeResourceNotFound,
				"tenant is unavailable", map[string]any{"reason": "tenant_unavailable"})
			return nil, nil, false
		}
		roles = g.visibleMemberRoles(m.Roles)
	}
	if !tenant.Allows(roles, capability) {
		if capability == tenant.CapabilityTenantRead {
			tenantUnavailableError("tenant_unavailable").respond(c)
			return nil, nil, false
		}
		respondError(c, http.StatusForbidden, CodeForbidden,
			"caller role does not grant "+string(capability))
		return nil, nil, false
	}
	if isWriteCapability(capability) && capability != tenant.CapabilityTenantSuspend &&
		t.Status == tenant.StatusSuspended {
		respondErrorWithDetails(c, http.StatusForbidden, CodeTenantSuspended,
			"tenant is suspended; write and execute operations are refused",
			map[string]any{"tenant": t.ID})
		return nil, nil, false
	}
	return t, roles, true
}

// bindMap decodes an already-parsed JSON object into a typed request struct.
func bindMap(raw map[string]any, out any) error {
	data, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

type createTenantRequest struct {
	InitialPassword *string         `json:"initialPassword"`
	DisplayName     string          `json:"displayName"`
	Description     string          `json:"description"`
	Settings        tenant.Settings `json:"settings"`
	OwnerUsername   string          `json:"ownerUsername"`
}

// resolveExistingAccount preserves the name-addressed full-directory API while
// rejecting an ambiguous membership alias before any administrative write.
func (g *Gateway) resolveExistingAccount(c *gin.Context, field, name string) (*tenant.User, bool) {
	u, err := g.lookupLegacyUsername(c.Request.Context(), name)
	if errors.Is(err, tenant.ErrNotFound) {
		respondErrorWithDetails(c, http.StatusBadRequest, CodeInvalidArgument,
			field+" does not name an existing user", map[string]any{"field": field})
		return nil, false
	}
	if err != nil {
		respondTenantStoreError(c, "failed to look up account", err)
		return nil, false
	}
	return u, true
}

// Older tenancy providers keep one namespace for both directory and member names.
func (g *Gateway) lookupLegacyUsername(ctx context.Context, name string) (*tenant.User, error) {
	if directory, ok := g.tenancy.stores.(interface {
		ResolveLegacyUsername(context.Context, string) (*tenant.User, error)
	}); ok {
		return directory.ResolveLegacyUsername(ctx, name)
	}
	return g.tenancy.stores.GetUserByUsername(ctx, name)
}

// handleCreateTenant creates a tenant with its first Owner membership in one
// transaction. Platform admin only. The tenant ID is generated server-side; a
// client-supplied id or name is rejected.
func (g *Gateway) handleCreateTenant(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	if c.GetString(authRoleKey) != roleAdmin {
		respondError(c, http.StatusForbidden, CodeForbidden, "administrator access required")
		return
	}
	var raw map[string]any
	if err := c.ShouldBindJSON(&raw); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "invalid request body")
		return
	}
	for _, forbidden := range []string{"id", "name"} {
		if _, ok := raw[forbidden]; ok {
			respondErrorWithDetails(c, http.StatusBadRequest, CodeInvalidArgument,
				"field is not allowed on tenant creation; the identifier is generated server-side",
				map[string]any{"field": forbidden})
			return
		}
	}
	var req createTenantRequest
	if err := bindMap(raw, &req); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "invalid request body")
		return
	}
	if err := tenant.ValidateDisplayName(req.DisplayName); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, err.Error())
		return
	}
	if err := tenant.ValidateDescription(req.Description); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, err.Error())
		return
	}
	if strings.TrimSpace(req.OwnerUsername) == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "ownerUsername is required")
		return
	}
	if req.Settings != nil {
		if err := req.Settings.Validate(); err != nil {
			respondError(c, http.StatusBadRequest, CodeInvalidArgument, err.Error())
			return
		}
	}
	ctx := c.Request.Context()
	record := tenant.Tenant{DisplayName: req.DisplayName, Description: req.Description, Settings: req.Settings, CreatedBy: c.GetString(authSubjectKey)}
	if req.InitialPassword != nil {
		hash, ok := g.initialAccountHash(c, req.OwnerUsername, *req.InitialPassword)
		if !ok {
			return
		}
		provisioner, ok := g.tenancy.stores.(interface {
			CreateTenantWithAccount(context.Context, tenant.Tenant, string, string) (*tenant.Tenant, error)
		})
		if !ok {
			respondTenancyNotConfigured(c)
			return
		}
		result, err := provisioner.CreateTenantWithAccount(ctx, record, req.OwnerUsername, hash)
		if err != nil {
			respondTenantStoreError(c, "failed to provision tenant", err)
			return
		}
		c.JSON(http.StatusCreated, result)
		return
	}
	if g.config.TenantMVP {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "initialPassword is required to create a tenant administrator")
		return
	}
	owner, ok := g.resolveExistingAccount(c, "ownerUsername", req.OwnerUsername)
	if !ok {
		return
	}
	created, err := g.tenancy.stores.CreateTenant(ctx, record, owner.ID)
	if err != nil {
		respondTenantStoreError(c, "failed to create tenant", err)
		return
	}
	g.InvalidateMemberships(owner.Username)
	g.InvalidateMemberships(owner.ID)
	c.JSON(http.StatusCreated, created)
}

// handleListTenantsStore lists tenants from the tenancy store: members see the
// tenants they belong to; the platform admin sees all. ?q= filters by display
// name substring.
func (g *Gateway) handleListTenantsStore(c *gin.Context) {
	tc, apiErr := g.resolveTenantContext(c)
	if apiErr != nil {
		apiErr.respond(c)
		return
	}
	ctx := c.Request.Context()
	query := strings.TrimSpace(c.Query("q"))
	items, err := g.tenancy.stores.ListTenants(ctx, tenant.ListTenantsOptions{Query: query})
	if err != nil {
		respondTenantStoreError(c, "failed to list tenants", err)
		return
	}
	if !tc.isAdmin {
		readable := make(map[string]bool, len(tc.memberships))
		for _, m := range tc.memberships {
			if tenant.Allows(m.Roles, tenant.CapabilityTenantRead) {
				readable[m.TenantID] = true
			}
		}
		filtered := items[:0:0]
		for _, t := range items {
			if readable[t.ID] && directoryTenantVisible(&t) {
				filtered = append(filtered, t)
			}
		}
		items = filtered
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func directoryTenantVisible(t *tenant.Tenant) bool {
	return t.Status != tenant.StatusDeleting && t.Status != tenant.StatusDeleted
}

// handleGetTenantStore reads one tenant; non-members receive the uniform 404.
func (g *Gateway) handleGetTenantStore(c *gin.Context) {
	t, _, ok := g.tenantAccess(c, c.Param("id"), tenant.CapabilityTenantRead)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, t)
}

type updateTenantRequest struct {
	DisplayName *string          `json:"displayName"`
	Description *string          `json:"description"`
	Settings    *tenant.Settings `json:"settings"`
}

// ifMatchRevision reads the optional integer revision, accepting an HTTP-quoted value.
func ifMatchRevision(c *gin.Context) (int64, bool) {
	raw := strings.TrimSpace(c.GetHeader("If-Match"))
	if raw == "" {
		return 0, true
	}
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		raw = raw[1 : len(raw)-1]
	}
	revision, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || revision <= 0 {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "If-Match must be a positive revision")
		return 0, false
	}
	return revision, true
}

// handleUpdateTenant patches the whitelisted mutable tenant fields with
// optional If-Match optimistic concurrency on the revision.
func (g *Gateway) handleUpdateTenant(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	t, _, ok := g.tenantAccess(c, c.Param("id"), tenant.CapabilityTenantUpdate)
	if !ok {
		return
	}
	var raw map[string]any
	if err := c.ShouldBindJSON(&raw); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "invalid request body")
		return
	}
	// The identifier is server-generated and `name` is only a deprecated
	// read-only alias of displayName, so neither may be written back.
	for _, forbidden := range []string{"id", "name"} {
		if _, ok := raw[forbidden]; ok {
			respondErrorWithDetails(c, http.StatusBadRequest, CodeInvalidArgument,
				"field is read-only on tenant updates; use displayName to rename a tenant",
				map[string]any{"field": forbidden})
			return
		}
	}
	var req updateTenantRequest
	if err := bindMap(raw, &req); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "invalid request body")
		return
	}
	expect, valid := ifMatchRevision(c)
	if !valid {
		return
	}
	updated, err := g.tenancy.stores.UpdateTenant(c.Request.Context(), t.ID, func(t *tenant.Tenant) error {
		if req.DisplayName != nil {
			if err := tenant.ValidateDisplayName(*req.DisplayName); err != nil {
				return err
			}
			t.DisplayName = *req.DisplayName
		}
		if req.Description != nil {
			if err := tenant.ValidateDescription(*req.Description); err != nil {
				return err
			}
			t.Description = *req.Description
		}
		if req.Settings != nil {
			if err := req.Settings.Validate(); err != nil {
				return err
			}
			t.Settings = *req.Settings
		}
		return nil
	}, expect)
	if err != nil {
		respondTenantStoreError(c, "tenant revision does not match If-Match", err)
		return
	}
	c.JSON(http.StatusOK, updated)
}

type suspendTenantRequest struct {
	SuspendPolicy string `json:"suspendPolicy"`
	Reason        string `json:"reason"`
}

// handleSuspendTenant freezes a tenant. The optional suspendPolicy selects how
// running workloads are treated and is persisted in the tenant settings.
func (g *Gateway) handleSuspendTenant(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	t, _, ok := g.tenantAccess(c, c.Param("id"), tenant.CapabilityTenantSuspend)
	if !ok {
		return
	}
	var req suspendTenantRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "invalid request body")
		return
	}
	policy := req.SuspendPolicy
	if policy == "" {
		policy = tenant.SuspendPolicyLetRunningFinish
	}
	updated, err := g.tenancy.stores.SuspendTenant(c.Request.Context(), t.ID, policy, req.Reason, c.GetString(authSubjectKey))
	if err != nil {
		respondTenantStoreError(c, "tenant cannot be suspended from its current status", err)
		return
	}
	g.triggerSSHPolicySync()
	c.JSON(http.StatusOK, updated)
}

// handleResumeTenant returns a suspended tenant to Active.
func (g *Gateway) handleResumeTenant(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	t, _, ok := g.tenantAccess(c, c.Param("id"), tenant.CapabilityTenantSuspend)
	if !ok {
		return
	}
	updated, err := g.tenancy.stores.TransitionStatus(c.Request.Context(), t.ID,
		[]tenant.Status{tenant.StatusSuspended}, tenant.StatusActive,
		"", c.GetString(authSubjectKey))
	if err != nil {
		respondTenantStoreError(c, "tenant cannot be resumed from its current status", err)
		return
	}
	g.triggerSSHPolicySync()
	c.JSON(http.StatusOK, updated)
}

// tenantOverviewCache is the process-local 30-second overview cache.
var tenantOverviewCache = struct {
	mu      sync.Mutex
	entries map[string]overviewCacheEntry
}{entries: map[string]overviewCacheEntry{}}

type overviewCacheEntry struct {
	stats   *tenant.OverviewStats
	expires time.Time
}

// handleTenantOverview serves the aggregated tenant overview with a 30-second
// in-process cache. The endpoint requires the PostgreSQL backend.
func (g *Gateway) handleTenantOverview(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	t, _, ok := g.tenantAccess(c, c.Param("id"), tenant.CapabilityTenantRead)
	if !ok {
		return
	}
	tenantOverviewCache.mu.Lock()
	entry, hit := tenantOverviewCache.entries[t.ID]
	tenantOverviewCache.mu.Unlock()
	if hit && time.Now().Before(entry.expires) {
		c.JSON(http.StatusOK, entry.stats)
		return
	}
	stats, err := g.tenancy.stores.TenantOverview(c.Request.Context(), t.ID)
	if err != nil {
		respondTenantStoreError(c, "failed to compute tenant overview", err)
		return
	}
	tenantOverviewCache.mu.Lock()
	tenantOverviewCache.entries[t.ID] = overviewCacheEntry{stats: stats, expires: time.Now().Add(overviewCacheTTL)}
	tenantOverviewCache.mu.Unlock()
	c.JSON(http.StatusOK, stats)
}

// handleTenantEvents lists the newest tenant audit events.
func (g *Gateway) handleTenantEvents(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	t, _, ok := g.tenantAccess(c, c.Param("id"), tenant.CapabilityTenantRead)
	if !ok {
		return
	}
	limit := 0
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "limit must be a positive integer")
			return
		}
		limit = n
	}
	events, err := g.tenancy.stores.ListTenantEvents(c.Request.Context(), t.ID, limit)
	if err != nil {
		respondTenantStoreError(c, "failed to list tenant events", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": events})
}

// initialAccountHash validates provisioning input before opening a write transaction.
func (g *Gateway) initialAccountHash(c *gin.Context, username, password string) (string, bool) {
	if !access.CapabilitiesOf(g.userProvider()).LocalAccounts {
		respondError(c, http.StatusNotImplemented, CodeNotConfigured, "local account provisioning is disabled")
		return "", false
	}
	if err := tenant.ValidateDisplayName(username); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "invalid username")
		return "", false
	}
	if err := access.ValidatePassword(password); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, err.Error())
		return "", false
	}
	hash, err := access.HashPassword(password)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to hash password")
		return "", false
	}
	return hash, true
}

func (g *Gateway) handleRenameAccount(c *gin.Context) {
	if g.tenancy == nil || !access.CapabilitiesOf(g.userProvider()).LocalAccounts {
		respondTenancyNotConfigured(c)
		return
	}
	var req struct {
		Username string `json:"username"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || tenant.ValidateDisplayName(req.Username) != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "invalid username")
		return
	}
	directory, ok := g.tenancy.stores.(interface {
		RenameAccount(context.Context, string, string, string) error
	})
	if !ok {
		respondTenancyNotConfigured(c)
		return
	}
	tenantID := c.GetString(authTenantKey)
	if tenantID == "" && c.GetString(authRoleKey) != roleAdmin && strings.TrimSpace(c.GetHeader(tenantHeader)) != "" {
		tc, apiErr := g.resolveTenantContext(c)
		if apiErr != nil {
			apiErr.respond(c)
			return
		}
		tenantID = tc.current.ID
	}
	if err := directory.RenameAccount(c.Request.Context(), c.GetString(authSubjectKey), tenantID, req.Username); err != nil {
		respondTenantStoreError(c, "failed to change username", err)
		return
	}
	g.InvalidateMemberships(c.GetString(authSubjectKey))
	c.JSON(http.StatusOK, gin.H{"username": req.Username})
}
