package httpapi

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sync/singleflight"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// tenantHeader carries the caller's explicit current-tenant selection. The
// header is advisory input only; authorization is always decided server-side
// against the membership store.
const tenantHeader = "X-RLark-Tenant"

// tenantContextKey caches the resolved tenant context on the request so that
// middleware and handlers resolve it at most once per request.
const tenantContextKey = "rlark.tenantContext"

// membershipCacheTTL bounds how long a stale membership view may be served.
const membershipCacheTTL = 2 * time.Second

// lastTenantWriteInterval throttles best-effort last-tenant writebacks per
// subject.
const lastTenantWriteInterval = 30 * time.Second

// Resolution and admission metrics. Metric names follow the tenant-system
// design document verbatim, so they are registered without the gateway
// namespace/subsystem prefix used by the HTTP metrics.
var (
	membershipCacheTotal = func() *prometheus.CounterVec {
		v := prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "rlark_tenant_membership_cache_total",
			Help: "Membership cache lookups by result (hit, miss, error).",
		}, []string{"result"})
		prometheus.MustRegister(v)
		return v
	}()
	tenantResolutionRejections = func() *prometheus.CounterVec {
		v := prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "rlark_tenant_resolution_rejections_total",
			Help: "Requests rejected during current-tenant resolution or admission, by reason.",
		}, []string{"reason"})
		prometheus.MustRegister(v)
		return v
	}()
)

// TenancyStores bundles the persistent stores the gateway needs to resolve
// the caller's current tenant. db.TenancyStore implements it.
type TenancyStores interface {
	RecordStorageDownload(ctx context.Context, tenantID, subjectID, classID, objectKey string, ttlSeconds int64) error
	tenant.TenantStore
	tenant.MembershipStore
	tenant.PreferenceStore
	tenant.EventStore
	tenant.UserStore
	tenant.CredentialStore
	tenant.OverviewStore
	tenant.UsageBindingStore
}

// tenancyResolver holds the tenant-resolution dependencies assembled when a
// persistence backend is configured. A nil resolver means the gateway runs in
// the legacy single-tenant (no PostgreSQL) mode and keeps its prior behavior.
type tenancyResolver struct {
	stores   TenancyStores
	cache    *membershipCache
	bindings *bindingCache
	recorder *lastTenantRecorder
}

// SetTenancy switches the gateway onto store-backed tenant resolution. It also
// replaces the tenant provider with the store-backed one so listings and
// namespace resolution come from the same source of truth.
func (g *Gateway) SetTenancy(stores TenancyStores) {
	if stores == nil {
		return
	}
	g.tenancy = &tenancyResolver{
		stores:   stores,
		cache:    newMembershipCache(stores, membershipCacheTTL),
		bindings: newBindingCache(stores, membershipCacheTTL),
		recorder: newLastTenantRecorder(stores, lastTenantWriteInterval),
	}
	g.tenants = tenant.StoreProvider{Store: stores}
	if !g.usersAuthoritative {
		g.users = storeUserProvider(stores)
	}
}

func storeUserProvider(stores TenancyStores) userProvider {
	return access.NewUserSystemProvider(access.NewStoreUserProvider(stores, stores))
}

// InvalidateMemberships drops the cached membership view of a subject in this
// process. Membership write paths call it after a successful write so the
// writer observes its own change immediately.
func (g *Gateway) InvalidateMemberships(subject string) {
	g.triggerSSHPolicySync()
	if g.tenancy != nil {
		g.tenancy.cache.Invalidate(subject)
	}
}

// tenantContext is the per-request result of current-tenant resolution.
type tenantContext struct {
	// current is the resolved current tenant. It is nil only for a platform
	// admin that did not select a tenant explicitly: a cross-tenant read-only
	// view in which every write must name a tenant explicitly.
	current *tenant.Tenant
	// memberships are the caller's Active memberships.
	memberships []tenant.Membership
	// isAdmin reports the platform admin identity from the auth token.
	isAdmin bool
	// roles are the caller's roles in the current tenant (or PlatformAdmin).
	roles []string
	// capabilities is the capability union of roles.
	capabilities []tenant.Capability
}

// scope restricts resource access to the tenant whose roles and lifecycle were
// checked. Only a platform administrator without a selection can aggregate reads.
func (tc *tenantContext) scope() tenantScope {
	if tc.current == nil {
		return tenantScope{admin: tc.isAdmin}
	}
	return tenantScope{tenants: []string{tc.current.ID}}
}

// tenantAPIError is a resolution or admission failure mapped onto the REST
// error contract, with the metric reason label attached.
type tenantAPIError struct {
	status  int
	code    string
	message string
	details map[string]any
	reason  string
}

func (e *tenantAPIError) respond(c *gin.Context) {
	tenantResolutionRejections.WithLabelValues(e.reason).Inc()
	respondErrorWithDetails(c, e.status, e.code, e.message, e.details)
}

// tenantUnavailableError hides whether a tenant does not exist, is being
// deleted, or simply does not contain the caller: all three answer with 404
// and details.reason=tenant_unavailable so a probe cannot distinguish them.
func tenantUnavailableError(reason string) *tenantAPIError {
	return &tenantAPIError{
		status:  http.StatusNotFound,
		code:    CodeResourceNotFound,
		message: "tenant is unavailable",
		details: map[string]any{"reason": "tenant_unavailable"},
		reason:  reason,
	}
}

// storeUnavailableError refuses the request when the tenancy store cannot be
// queried. A configured persistence backend that fails must never degrade
// into an unrestricted or default scope.
func storeUnavailableError() *tenantAPIError {
	return &tenantAPIError{
		status:  http.StatusServiceUnavailable,
		code:    CodeServiceUnavailable,
		message: "tenant service is temporarily unavailable",
		details: map[string]any{"reason": "store_unavailable"},
		reason:  "store_unavailable",
	}
}

// MVP administrator changes take effect for the next request on every Gateway
// replica. Full tenancy mode retains its existing short-lived membership cache.
func (g *Gateway) subjectMemberships(ctx context.Context, subject string) ([]tenant.Membership, error) {
	if g.peerAdministratorStore() != nil {
		return g.tenancy.stores.ListMemberships(ctx, tenant.ListMembershipsOptions{SubjectID: subject})
	}
	return g.tenancy.cache.Memberships(ctx, subject)
}

// resolveTenantContext resolves the caller's current tenant following the
// six-step procedure of the tenant-system design (header read, format check,
// existence, status, membership, fallback selection). It never falls back to
// another tenant when an explicit header fails. The result is cached on the
// request context. It must only be called when g.tenancy != nil.
func (g *Gateway) resolveTenantContext(c *gin.Context) (*tenantContext, *tenantAPIError) {
	if cached, ok := c.Get(tenantContextKey); ok {
		if tc, ok := cached.(*tenantContext); ok {
			return tc, nil
		}
	}
	r := g.tenancy
	ctx := c.Request.Context()
	subject := c.GetString(authSubjectKey)
	isAdmin := c.GetString(authRoleKey) == roleAdmin

	memberships, err := g.subjectMemberships(ctx, subject)
	if err != nil {
		return nil, storeUnavailableError()
	}
	active := memberships[:0:0]
	for _, m := range memberships {
		if m.Status == tenant.MembershipStatusActive && (c.GetString(authTenantKey) == "" || c.GetString(authTenantKey) == m.TenantID) {
			m.Roles = g.visibleMemberRoles(m.Roles)
			active = append(active, m)
		}
	}

	tc := &tenantContext{memberships: active, isAdmin: isAdmin}

	header := strings.TrimSpace(c.GetHeader(tenantHeader))
	// Browser WebSockets cannot set custom headers. The terminal handshake
	// accepts the tab's tenant selection through the same admission path.
	if header == "" && c.FullPath() == "/api/v1/rlinf.io/v1alpha1/pods/:name/terminal" {
		header = strings.TrimSpace(c.Query("tenant"))
	}
	if header != "" {
		// Step 2: format validation. An explicit but malformed selection is a
		// client error, never a fallback.
		if err := tenant.ValidateID(tenant.TenantIDPrefix, header); err != nil {
			return nil, &tenantAPIError{
				status:  http.StatusBadRequest,
				code:    CodeInvalidArgument,
				message: "invalid tenant identifier in " + tenantHeader,
				details: map[string]any{"header": tenantHeader, "reason": "invalid_tenant_id"},
				reason:  "invalid_tenant_id",
			}
		}
		// Steps 3-4: existence and lifecycle status, read live.
		t, err := r.stores.GetTenant(ctx, header)
		if errors.Is(err, tenant.ErrNotFound) {
			return nil, tenantUnavailableError("tenant_not_found")
		}
		if err != nil {
			return nil, storeUnavailableError()
		}
		if t.Status == tenant.StatusDeleting || t.Status == tenant.StatusDeleted {
			return nil, tenantUnavailableError("tenant_unavailable")
		}
		// Step 5: the caller must be an Active member; the platform admin may
		// select any tenant without a membership.
		if !isAdmin {
			m := membershipFor(active, t.ID)
			if m == nil {
				return nil, tenantUnavailableError("not_a_member")
			}
			tc.roles = m.Roles
		}
		tc.current = t
	} else if !isAdmin {
		// Step 6: fallback selection, only when no explicit header was sent.
		// A platform admin without a header stays in the cross-tenant
		// read-only view (current == nil).
		current, apiErr := g.selectFallbackTenant(ctx, subject, active)
		if apiErr != nil {
			return nil, apiErr
		}
		tc.current = current
		if m := membershipFor(active, current.ID); m != nil {
			tc.roles = m.Roles
		}
	}

	if isAdmin {
		tc.roles = []string{tenant.RolePlatformAdmin}
	}
	tc.capabilities = tenant.CapabilitiesOf(tc.roles)
	c.Set(tenantContextKey, tc)

	if !isAdmin && tc.current != nil {
		r.recorder.Record(subject, tc.current.ID)
	}
	return tc, nil
}

// selectFallbackTenant picks the current tenant for a non-admin caller that
// did not send an explicit header: default_tenant_id, then last_tenant_id,
// then the only accessible tenant, then the first by (created_at, id).
func (g *Gateway) selectFallbackTenant(ctx context.Context, subject string, active []tenant.Membership) (*tenant.Tenant, *tenantAPIError) {
	if len(active) == 0 {
		return nil, &tenantAPIError{
			status:  http.StatusForbidden,
			code:    CodeTenantRequired,
			message: "caller is not a member of any tenant",
			reason:  "tenant_required",
		}
	}

	// Collect the usable tenants of the caller's memberships. Deleting and
	// Deleted tenants are never selectable; a Suspended tenant remains
	// selectable because reads are still allowed.
	usable := make(map[string]*tenant.Tenant, len(active))
	ordered := make([]*tenant.Tenant, 0, len(active))
	for _, m := range active {
		t, err := g.tenancy.stores.GetTenant(ctx, m.TenantID)
		if errors.Is(err, tenant.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, storeUnavailableError()
		}
		if t.Status == tenant.StatusDeleting || t.Status == tenant.StatusDeleted {
			continue
		}
		usable[t.ID] = t
		ordered = append(ordered, t)
	}
	if len(ordered) == 0 {
		return nil, &tenantAPIError{
			status:  http.StatusForbidden,
			code:    CodeTenantRequired,
			message: "caller has no usable tenant",
			reason:  "tenant_required",
		}
	}

	prefs, err := g.tenancy.stores.Preferences(ctx, subject)
	if err != nil && !errors.Is(err, tenant.ErrNotFound) {
		return nil, storeUnavailableError()
	}
	if prefs != nil {
		if t := usable[prefs.DefaultTenantID]; t != nil {
			return t, nil
		}
		if t := usable[prefs.LastTenantID]; t != nil {
			return t, nil
		}
	}
	if len(ordered) == 1 {
		return ordered[0], nil
	}
	sort.Slice(ordered, func(i, j int) bool {
		if !ordered[i].CreatedAt.Equal(ordered[j].CreatedAt) {
			return ordered[i].CreatedAt.Before(ordered[j].CreatedAt)
		}
		return ordered[i].ID < ordered[j].ID
	})
	return ordered[0], nil
}

func membershipFor(memberships []tenant.Membership, tenantID string) *tenant.Membership {
	for i := range memberships {
		if memberships[i].TenantID == tenantID {
			return &memberships[i]
		}
	}
	return nil
}

// isWriteCapability reports whether a capability mutates state or executes an
// operation, and therefore must be refused in a suspended tenant and may not
// run in the admin cross-tenant view without an explicit tenant.
func isWriteCapability(capability tenant.Capability) bool {
	switch capability {
	case tenant.CapabilityTenantRead, tenant.CapabilityMemberRead,
		tenant.CapabilityQuotaRead, tenant.CapabilityResourceRead:
		return false
	}
	return true
}

// tenantGuard enforces role capabilities in both deployment modes. With a
// tenancy store it also checks membership and the selected tenant's lifecycle.
func (g *Gateway) tenantGuard(capability tenant.Capability) gin.HandlerFunc {
	return func(c *gin.Context) {
		var tc *tenantContext
		var roles []string
		if g.tenancy != nil {
			var apiErr *tenantAPIError
			tc, apiErr = g.resolveTenantContext(c)
			if apiErr != nil {
				apiErr.respond(c)
				return
			}
			roles = tc.roles
		} else {
			switch c.GetString(authRoleKey) {
			case roleAdmin:
				roles = []string{tenant.RolePlatformAdmin}
			case "user":
				roles = []string{tenant.RoleMember}
			}
		}
		if apiErr := tenantAdmission(tc, roles, capability); apiErr != nil {
			apiErr.respond(c)
			return
		}
		// Quota admission is intentionally a no-op in this phase: quota
		// enforcement arrives with the quota subsystem and plugs in here.
		c.Next()
	}
}

// tenantAdmission applies the same capability and lifecycle policy to requests
// and live session checks. A nil context denotes legacy single-tenant mode.
func tenantAdmission(tc *tenantContext, roles []string, capability tenant.Capability) *tenantAPIError {
	if !tenant.Allows(roles, capability) {
		return &tenantAPIError{
			status:  http.StatusForbidden,
			code:    CodeForbidden,
			message: "caller role does not grant " + string(capability),
			reason:  "forbidden",
		}
	}
	if tc != nil && isWriteCapability(capability) {
		if tc.current == nil {
			// Admin cross-tenant view: writes must name a tenant.
			return &tenantAPIError{
				status:  http.StatusBadRequest,
				code:    CodeInvalidArgument,
				message: "write requests must select a tenant via " + tenantHeader,
				details: map[string]any{"header": tenantHeader},
				reason:  "tenant_required",
			}
		}
		// Suspension gates every mutation; the platform admin is not
		// exempt, so a suspended tenant is frozen for everyone.
		if tc.current.Status == tenant.StatusSuspended {
			return &tenantAPIError{
				status:  http.StatusForbidden,
				code:    CodeTenantSuspended,
				message: "tenant is suspended; write and execute operations are refused",
				details: map[string]any{"tenant": tc.current.ID},
				reason:  "tenant_suspended",
			}
		}
	}
	return nil
}

// resolveWriteIdentity resolves the tenant and creator identity for a write
// performed by a handler that is not wrapped by tenantGuard. Resource writes
// reached through the generic Kubernetes API carry the tenant on the object
// itself; Secret-backed declarations such as storage classes and image
// registries have no such body, so they resolve the target tenant here.
//
// Without a configured tenancy store the legacy single-tenant path is preserved
// exactly: the default tenant and the raw token subject are recorded. With a
// store, the same admission rules as tenantGuard apply, because skipping them
// would let a caller write into a tenant it cannot address.
func (g *Gateway) resolveWriteIdentity(c *gin.Context) (tenantID, createdBy, createdByUsername string, ok bool) {
	if g.tenancy == nil {
		return tenant.DefaultID, c.GetString(authSubjectKey), "", true
	}
	tc, apiErr := g.resolveTenantContext(c)
	if apiErr != nil {
		apiErr.respond(c)
		return "", "", "", false
	}
	if !tenant.Allows(tc.roles, tenant.CapabilityResourceWrite) {
		(&tenantAPIError{
			status:  http.StatusForbidden,
			code:    CodeForbidden,
			message: "caller role does not grant " + string(tenant.CapabilityResourceWrite),
			reason:  "forbidden",
		}).respond(c)
		return "", "", "", false
	}
	if tc.current == nil {
		(&tenantAPIError{
			status:  http.StatusBadRequest,
			code:    CodeInvalidArgument,
			message: "write requests must select a tenant via " + tenantHeader,
			details: map[string]any{"header": tenantHeader, "reason": "tenant_required"},
			reason:  "tenant_required",
		}).respond(c)
		return "", "", "", false
	}
	if tc.current.Status == tenant.StatusSuspended {
		(&tenantAPIError{
			status:  http.StatusForbidden,
			code:    CodeTenantSuspended,
			message: "tenant is suspended; write and execute operations are refused",
			details: map[string]any{"tenant": tc.current.ID},
			reason:  "tenant_suspended",
		}).respond(c)
		return "", "", "", false
	}
	createdBy, createdByUsername, ok = g.resolveCreatorIdentity(c)
	if !ok {
		return "", "", "", false
	}
	return tc.current.ID, createdBy, createdByUsername, true
}

// membershipCache caches a subject's memberships for a short TTL with
// singleflight-collapsed refreshes. Tenant status is deliberately not cached.
type membershipCache struct {
	store tenant.MembershipStore
	ttl   time.Duration
	now   func() time.Time

	group   singleflight.Group
	mu      sync.Mutex
	entries map[string]membershipCacheEntry
}

type membershipCacheEntry struct {
	memberships []tenant.Membership
	expires     time.Time
}

func newMembershipCache(store tenant.MembershipStore, ttl time.Duration) *membershipCache {
	return &membershipCache{
		store:   store,
		ttl:     ttl,
		now:     time.Now,
		entries: make(map[string]membershipCacheEntry),
	}
}

// Memberships returns the cached memberships of subject, refreshing through
// singleflight when the entry is absent or expired.
func (m *membershipCache) Memberships(ctx context.Context, subject string) ([]tenant.Membership, error) {
	m.mu.Lock()
	entry, ok := m.entries[subject]
	m.mu.Unlock()
	if ok && m.now().Before(entry.expires) {
		membershipCacheTotal.WithLabelValues("hit").Inc()
		return entry.memberships, nil
	}
	value, err, _ := m.group.Do(subject, func() (any, error) {
		memberships, err := m.store.ListMemberships(ctx, tenant.ListMembershipsOptions{SubjectID: subject})
		if err != nil {
			membershipCacheTotal.WithLabelValues("error").Inc()
			return nil, err
		}
		membershipCacheTotal.WithLabelValues("miss").Inc()
		m.mu.Lock()
		m.entries[subject] = membershipCacheEntry{memberships: memberships, expires: m.now().Add(m.ttl)}
		m.mu.Unlock()
		return memberships, nil
	})
	if err != nil {
		return nil, err
	}
	return value.([]tenant.Membership), nil
}

// Invalidate drops the cached entry of subject so the next lookup reads the
// store. Membership writers call it after a successful write.
func (m *membershipCache) Invalidate(subject string) {
	m.mu.Lock()
	delete(m.entries, subject)
	m.mu.Unlock()
}

// lastTenantRecorder writes last_tenant_id back asynchronously: only when the
// value changed, throttled per subject, with a short independent timeout, and
// failures are logged and ignored (the write is best-effort by contract).
type lastTenantRecorder struct {
	store    tenant.PreferenceStore
	interval time.Duration
	now      func() time.Time
	// write is swapped in tests to observe the asynchronous writeback.
	write func(subject, tenantID string)

	mu   sync.Mutex
	last map[string]lastTenantEntry
}

type lastTenantEntry struct {
	tenantID string
	at       time.Time
}

func newLastTenantRecorder(store tenant.PreferenceStore, interval time.Duration) *lastTenantRecorder {
	r := &lastTenantRecorder{
		store:    store,
		interval: interval,
		now:      time.Now,
		last:     make(map[string]lastTenantEntry),
	}
	r.write = r.writeAsync
	return r
}

// Record notes that subject resolved tenantID as its current tenant.
func (r *lastTenantRecorder) Record(subject, tenantID string) {
	r.mu.Lock()
	entry, ok := r.last[subject]
	if ok && (entry.tenantID == tenantID || r.now().Sub(entry.at) < r.interval) {
		r.mu.Unlock()
		return
	}
	r.last[subject] = lastTenantEntry{tenantID: tenantID, at: r.now()}
	r.mu.Unlock()
	r.write(subject, tenantID)
}

func (r *lastTenantRecorder) writeAsync(subject, tenantID string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := r.store.SetLastTenant(ctx, subject, tenantID); err != nil {
			log.FromContext(ctx).Info("Best-effort last-tenant writeback failed", "subject", subject, "tenant", tenantID, "err", err)
		}
	}()
}

// bindingCache caches the usage bindings that grant a tenant visibility of
// infrastructure resources (Domain, Node, Device) for a short TTL, mirroring
// membershipCache. Expiry is evaluated on every read, so an expired binding
// stops granting visibility as soon as it expires rather than when the cache
// entry is refreshed.
type bindingCache struct {
	store tenant.UsageBindingStore
	ttl   time.Duration
	now   func() time.Time

	group   singleflight.Group
	mu      sync.Mutex
	entries map[string]bindingCacheEntry
}

type bindingCacheEntry struct {
	bindings []tenant.UsageBinding
	expires  time.Time
}

func newBindingCache(store tenant.UsageBindingStore, ttl time.Duration) *bindingCache {
	return &bindingCache{
		store:   store,
		ttl:     ttl,
		now:     time.Now,
		entries: make(map[string]bindingCacheEntry),
	}
}

func bindingCacheKey(tenantID, resourceKind string) string {
	return tenantID + "\x00" + resourceKind
}

// Bindings returns the usage bindings of tenantID for resourceKind.
func (b *bindingCache) Bindings(ctx context.Context, tenantID, resourceKind string) ([]tenant.UsageBinding, error) {
	key := bindingCacheKey(tenantID, resourceKind)
	b.mu.Lock()
	entry, ok := b.entries[key]
	b.mu.Unlock()
	if ok && b.now().Before(entry.expires) {
		return entry.bindings, nil
	}
	value, err, _ := b.group.Do(key, func() (any, error) {
		bindings, err := b.store.ListUsageBindings(ctx, tenant.ListUsageBindingsOptions{
			TenantID:     tenantID,
			ResourceKind: resourceKind,
		})
		if err != nil {
			return nil, err
		}
		b.mu.Lock()
		b.entries[key] = bindingCacheEntry{bindings: bindings, expires: b.now().Add(b.ttl)}
		b.mu.Unlock()
		return bindings, nil
	})
	if err != nil {
		return nil, err
	}
	return value.([]tenant.UsageBinding), nil
}

// Invalidate drops every cached resource kind of tenantID so the next lookup
// reads the store. Binding writers call it after a successful write.
func (b *bindingCache) Invalidate(tenantID string) {
	b.mu.Lock()
	for key := range b.entries {
		if strings.HasPrefix(key, tenantID+"\x00") {
			delete(b.entries, key)
		}
	}
	b.mu.Unlock()
}
