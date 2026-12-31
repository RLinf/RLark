package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// fakeTenancyStores is an in-memory TenancyStores for resolution tests. The
// embedded interfaces leave unused methods panicking if ever called.
type fakeTenancyStores struct {
	tenant.TenantStore
	tenant.MembershipStore
	tenant.PreferenceStore
	tenant.EventStore
	tenant.UserStore
	tenant.CredentialStore
	tenant.OverviewStore

	mu          sync.Mutex
	tenants     map[string]tenant.Tenant
	memberships []tenant.Membership
	prefs       map[string]tenant.Preferences
	lastTenant  map[string]string
	users       map[string]tenant.User       // keyed by username
	creds       map[string]tenant.Credential // keyed by subject ID
	events      []tenant.Event
	bindings    []tenant.UsageBinding
	seq         int
	bindingSeq  int

	failing bool // simulates a transient store outage
	lists   int  // ListMemberships call count (cache behavior)

	// upsertErr, when set, is returned by UpsertMembership so tests can drive
	// the handler's error mapping for store-level refusals.
	upsertErr error
}

func newFakeTenancyStores() *fakeTenancyStores {
	return &fakeTenancyStores{
		tenants:    make(map[string]tenant.Tenant),
		prefs:      make(map[string]tenant.Preferences),
		lastTenant: make(map[string]string),
		users: map[string]tenant.User{
			"root": {ID: "u-root", Username: "root", PlatformRole: "admin", Status: tenant.UserStatusActive},
		},
		creds: make(map[string]tenant.Credential),
	}
}

var errFakeOutage = errors.New("fake store outage")

func (f *fakeTenancyStores) GetTenant(_ context.Context, id string) (*tenant.Tenant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing {
		return nil, errFakeOutage
	}
	t, ok := f.tenants[id]
	if !ok {
		return nil, tenant.ErrNotFound
	}
	return &t, nil
}

func (f *fakeTenancyStores) ListMemberships(_ context.Context, opt tenant.ListMembershipsOptions) ([]tenant.Membership, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists++
	if f.failing {
		return nil, errFakeOutage
	}
	var out []tenant.Membership
	for _, m := range f.memberships {
		if opt.SubjectID != "" && m.SubjectID != opt.SubjectID {
			continue
		}
		if opt.TenantID != "" && m.TenantID != opt.TenantID {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

func (f *fakeTenancyStores) Preferences(_ context.Context, subjectID string) (*tenant.Preferences, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing {
		return nil, errFakeOutage
	}
	p, ok := f.prefs[subjectID]
	if !ok {
		return nil, tenant.ErrNotFound
	}
	return &p, nil
}

func (f *fakeTenancyStores) SetLastTenant(_ context.Context, subjectID, tenantID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing {
		return errFakeOutage
	}
	f.lastTenant[subjectID] = tenantID
	return nil
}

func (f *fakeTenancyStores) setFailing(v bool) {
	f.mu.Lock()
	f.failing = v
	f.mu.Unlock()
}

// --- tenant management methods used by the handler tests ---

func (f *fakeTenancyStores) CreateTenant(_ context.Context, t tenant.Tenant, owner string) (*tenant.Tenant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	t.ID = fmt.Sprintf("te-%016d", f.seq)
	t.Status = tenant.StatusActive
	t.Revision = 1
	t.CreatedAt = time.Now()
	f.tenants[t.ID] = t
	f.memberships = append(f.memberships, tenant.Membership{
		ID:        fmt.Sprintf("tm-%016d", f.seq),
		TenantID:  t.ID,
		SubjectID: owner,
		Roles:     []string{tenant.RoleTenantOwner},
		Status:    tenant.MembershipStatusActive,
	})
	return &t, nil
}

func (f *fakeTenancyStores) ListTenants(_ context.Context, opt tenant.ListTenantsOptions) ([]tenant.Tenant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []tenant.Tenant
	for _, t := range f.tenants {
		if opt.Query != "" && !strings.Contains(strings.ToLower(t.DisplayName), strings.ToLower(opt.Query)) {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

func (f *fakeTenancyStores) UpdateTenant(_ context.Context, id string, mutate func(*tenant.Tenant) error, expect int64) (*tenant.Tenant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tenants[id]
	if !ok {
		return nil, tenant.ErrNotFound
	}
	if expect != 0 && expect != t.Revision {
		return nil, tenant.ErrConflict
	}
	if err := mutate(&t); err != nil {
		return nil, fmt.Errorf("%w: %v", tenant.ErrInvalidArgument, err)
	}
	t.Revision++
	f.tenants[id] = t
	return &t, nil
}

func (f *fakeTenancyStores) TransitionStatus(_ context.Context, id string, from []tenant.Status, to tenant.Status, reason, actor string) (*tenant.Tenant, error) {
	return f.transitionStatus(id, from, to, reason, actor, "")
}

func (f *fakeTenancyStores) SuspendTenant(_ context.Context, id, policy, reason, actor string) (*tenant.Tenant, error) {
	if err := (tenant.Settings{"suspendPolicy": policy}).Validate(); err != nil {
		return nil, err
	}
	return f.transitionStatus(id, []tenant.Status{tenant.StatusActive}, tenant.StatusSuspended, reason, actor, policy)
}

func (f *fakeTenancyStores) transitionStatus(id string, from []tenant.Status, to tenant.Status, reason, actor, policy string) (*tenant.Tenant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tenants[id]
	if !ok {
		return nil, tenant.ErrNotFound
	}
	allowed := false
	for _, s := range from {
		if t.Status == s {
			allowed = true
		}
	}
	if !allowed {
		return nil, tenant.ErrInvalidTransition
	}
	if policy != "" {
		if t.Settings == nil {
			t.Settings = tenant.Settings{}
		}
		t.Settings["suspendPolicy"] = policy
	}
	t.Status = to
	t.StatusReason = reason
	t.Revision++
	f.tenants[id] = t
	f.seq++
	f.events = append(f.events, tenant.Event{ID: int64(f.seq), TenantID: id, Type: "tenant." + strings.ToLower(string(to)), Actor: actor, OccurredAt: time.Now()})
	return &t, nil
}

func (f *fakeTenancyStores) activeOwners(tenantID string) int {
	n := 0
	for _, m := range f.memberships {
		if m.TenantID == tenantID && m.Status == tenant.MembershipStatusActive {
			for _, r := range m.Roles {
				if r == tenant.RoleTenantOwner {
					n++
				}
			}
		}
	}
	return n
}

func (f *fakeTenancyStores) CreateMembership(_ context.Context, m tenant.Membership, _ string) (*tenant.Membership, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.upsertErr != nil {
		return nil, f.upsertErr
	}
	for _, current := range f.memberships {
		if current.TenantID == m.TenantID && current.SubjectID == m.SubjectID {
			return nil, tenant.ErrConflict
		}
	}
	f.seq++
	m.ID = fmt.Sprintf("tm-%016d", f.seq)
	m.Status, m.Revision = tenant.MembershipStatusActive, 1
	f.memberships = append(f.memberships, m)
	return &m, nil
}

func (f *fakeTenancyStores) UpdateMembership(_ context.Context, m tenant.Membership, _ string) (*tenant.Membership, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, current := range f.memberships {
		if current.TenantID != m.TenantID || current.ID != m.ID || current.SubjectID != m.SubjectID {
			continue
		}
		if current.Revision != m.Revision {
			return nil, tenant.ErrConflict
		}
		if slices.Contains(current.Roles, tenant.RoleTenantOwner) && !slices.Contains(m.Roles, tenant.RoleTenantOwner) && f.activeOwners(m.TenantID) <= 1 {
			return nil, tenant.ErrLastOwner
		}
		m.Revision++
		f.memberships[i] = m
		return &m, nil
	}
	return nil, tenant.ErrConflict
}

func (f *fakeTenancyStores) DeleteMembershipAtRevision(_ context.Context, tenantID, memberID string, revision int64, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, m := range f.memberships {
		if m.TenantID != tenantID || m.ID != memberID {
			continue
		}
		if m.Revision != revision {
			return tenant.ErrConflict
		}
		if slices.Contains(m.Roles, tenant.RoleTenantOwner) && f.activeOwners(tenantID) <= 1 {
			return tenant.ErrLastOwner
		}
		f.memberships = append(f.memberships[:i], f.memberships[i+1:]...)
		return nil
	}
	return tenant.ErrConflict
}

func (f *fakeTenancyStores) GetUserByID(_ context.Context, id string) (*tenant.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing {
		return nil, errFakeOutage
	}
	for _, u := range f.users {
		if u.ID == id {
			return &u, nil
		}
	}
	return nil, tenant.ErrNotFound
}

func (f *fakeTenancyStores) GetUserByUsername(_ context.Context, username string) (*tenant.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing {
		return nil, errFakeOutage
	}
	var match *tenant.User
	for _, u := range f.users {
		if u.Username == username {
			if match != nil {
				return nil, tenant.ErrAmbiguousUsername
			}
			match = &u
		}
	}
	if match == nil {
		return nil, tenant.ErrNotFound
	}
	return match, nil
}

func (f *fakeTenancyStores) ResolveLegacyUsername(_ context.Context, name string) (*tenant.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing {
		return nil, errFakeOutage
	}
	var found *tenant.User
	for _, u := range f.users {
		if u.Username != name && !slices.ContainsFunc(f.memberships, func(m tenant.Membership) bool {
			return m.SubjectID == u.ID && m.Username == name
		}) {
			continue
		}
		if found != nil && found.ID != u.ID {
			return nil, tenant.ErrAmbiguousUsername
		}
		found = &u
	}
	if found == nil || found.Username != name {
		return nil, tenant.ErrNotFound
	}
	return found, nil
}

func (f *fakeTenancyStores) GetTenantLoginUser(_ context.Context, username, qualifier string) (*tenant.User, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing {
		return nil, "", errFakeOutage
	}
	for _, m := range f.memberships {
		t := f.tenants[m.TenantID]
		if m.Status != tenant.MembershipStatusActive || (t.ID != qualifier && t.DisplayName != qualifier) {
			continue
		}
		for _, u := range f.users {
			if u.ID == m.SubjectID && m.Username == username && u.PlatformRole != roleAdmin {
				return &u, t.ID, nil
			}
		}
	}
	return nil, "", tenant.ErrNotFound
}

func (f *fakeTenancyStores) ListUsers(_ context.Context) ([]tenant.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []tenant.User
	for _, u := range f.users {
		out = append(out, u)
	}
	return out, nil
}

func (f *fakeTenancyStores) ListTenantIDsBySubject(_ context.Context, subjectID string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, m := range f.memberships {
		if m.SubjectID == subjectID && m.Status == tenant.MembershipStatusActive {
			out = append(out, m.TenantID)
		}
	}
	return out, nil
}

func (f *fakeTenancyStores) GetCredential(_ context.Context, subjectID string) (*tenant.Credential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.creds[subjectID]
	if !ok {
		return nil, tenant.ErrNotFound
	}
	return &c, nil
}

func (f *fakeTenancyStores) SetCredential(_ context.Context, subjectID, passwordHash string, mustChange bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creds[subjectID] = tenant.Credential{SubjectID: subjectID, PasswordHash: passwordHash, MustChangePassword: mustChange, UpdatedAt: time.Now()}
	return nil
}

func (f *fakeTenancyStores) SetDefaultTenant(_ context.Context, subjectID, tenantID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.prefs[subjectID]
	p.SubjectID = subjectID
	p.DefaultTenantID = tenantID
	f.prefs[subjectID] = p
	return nil
}

func (f *fakeTenancyStores) ListTenantEvents(_ context.Context, tenantID string, limit int) ([]tenant.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []tenant.Event
	for i := len(f.events) - 1; i >= 0; i-- {
		if f.events[i].TenantID == tenantID {
			out = append(out, f.events[i])
		}
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (f *fakeTenancyStores) TenantOverview(_ context.Context, tenantID string) (*tenant.OverviewStats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.tenants[tenantID]; !ok {
		return nil, tenant.ErrNotFound
	}
	stats := &tenant.OverviewStats{MembersByRole: map[string]int{}, ObservedAt: time.Now()}
	for _, m := range f.memberships {
		if m.TenantID == tenantID {
			stats.MembersTotal++
			for _, r := range m.Roles {
				stats.MembersByRole[r]++
			}
		}
	}
	return stats, nil
}

// newTenantTestRouter mounts read/write/execute probe routes behind the
// tenant guards with a stub authenticator.
func newTenantTestRouter(g *Gateway, subject, role string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(authSubjectKey, subject)
		c.Set(authRoleKey, role)
	})
	echo := func(c *gin.Context) {
		tc, apiErr := (*tenantContext)(nil), (*tenantAPIError)(nil)
		if g.tenancy != nil {
			tc, apiErr = g.resolveTenantContext(c)
			if apiErr != nil {
				apiErr.respond(c)
				return
			}
		}
		current := ""
		if tc != nil && tc.current != nil {
			current = tc.current.ID
		}
		c.JSON(http.StatusOK, gin.H{"current": current})
	}
	ok := func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) }
	r.GET("/read", g.tenantGuard(tenant.CapabilityResourceRead), echo)
	r.GET("/api/v1/rlinf.io/v1alpha1/pods/:name/terminal", g.tenantGuard(tenant.CapabilityResourceExecute), echo)
	r.POST("/write", g.tenantGuard(tenant.CapabilityResourceWrite), ok)
	r.POST("/exec", g.tenantGuard(tenant.CapabilityResourceExecute), ok)
	return r
}

func doTenantRequest(t *testing.T, r *gin.Engine, method, path, header string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if header != "" {
		req.Header.Set(tenantHeader, header)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func newTenancyGateway(f *fakeTenancyStores) *Gateway {
	g := &Gateway{tenants: coretenant.StaticProvider{}}
	g.SetTenancy(f)
	// Deterministic tests: disable TTL reuse by default where needed and
	// capture last-tenant writes synchronously.
	g.tenancy.recorder.write = func(subject, tenantID string) {
		_ = f.SetLastTenant(context.Background(), subject, tenantID)
	}
	return g
}

func seedTenant(f *fakeTenancyStores, id string, status tenant.Status, createdAt time.Time) {
	f.tenants[id] = tenant.Tenant{ID: id, Status: status, CreatedAt: createdAt}
}

func seedMembership(f *fakeTenancyStores, subject, tenantID string, roles ...string) {
	if _, ok := f.users[subject]; !ok {
		f.users[subject] = tenant.User{ID: subject, Username: subject, PlatformRole: "user", Status: tenant.UserStatusActive}
	}
	f.memberships = append(f.memberships, tenant.Membership{
		Username:  f.users[subject].Username,
		TenantID:  tenantID,
		SubjectID: subject,
		Roles:     roles,
		Revision:  1,
		Status:    tenant.MembershipStatusActive,
	})
}

func TestResolveExplicitHeader(t *testing.T) {
	now := time.Now()
	f := newFakeTenancyStores()
	seedTenant(f, "te-aaaaaaaaaaaaaaaa", tenant.StatusActive, now)
	seedTenant(f, "te-bbbbbbbbbbbbbbbb", tenant.StatusActive, now)
	seedTenant(f, "te-dddddddddddddddd", tenant.StatusDeleting, now)
	seedMembership(f, "alice", "te-aaaaaaaaaaaaaaaa", tenant.RoleMember)
	g := newTenancyGateway(f)
	r := newTenantTestRouter(g, "alice", "user")

	// Valid header and active membership resolves that tenant.
	w := doTenantRequest(t, r, http.MethodGet, "/read", "te-aaaaaaaaaaaaaaaa")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"current":"te-aaaaaaaaaaaaaaaa"`) {
		t.Fatalf("explicit member: code=%d body=%s", w.Code, w.Body.String())
	}
	// Non-member: 404 with details.reason=tenant_unavailable, never fallback.
	w = doTenantRequest(t, r, http.MethodGet, "/read", "te-bbbbbbbbbbbbbbbb")
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "tenant_unavailable") {
		t.Fatalf("non-member: code=%d body=%s", w.Code, w.Body.String())
	}
	// Nonexistent tenant: same indistinguishable 404.
	w = doTenantRequest(t, r, http.MethodGet, "/read", "te-0000000000000000")
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "tenant_unavailable") {
		t.Fatalf("nonexistent: code=%d body=%s", w.Code, w.Body.String())
	}
	// Deleting tenant is unavailable even for a member.
	w = doTenantRequest(t, r, http.MethodGet, "/read", "te-dddddddddddddddd")
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "tenant_unavailable") {
		t.Fatalf("deleting: code=%d body=%s", w.Code, w.Body.String())
	}
	// Malformed identifier: 400 INVALID_ARGUMENT.
	w = doTenantRequest(t, r, http.MethodGet, "/read", "not a tenant id")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), CodeInvalidArgument) {
		t.Fatalf("malformed: code=%d body=%s", w.Code, w.Body.String())
	}
}

func TestTerminalResolvesTenantSelection(t *testing.T) {
	const route = "/api/v1/rlinf.io/v1alpha1/pods/worker/terminal"
	const a, b = "te-aaaaaaaaaaaaaaaa", "te-bbbbbbbbbbbbbbbb"
	f := newFakeTenancyStores()
	for _, id := range []string{a, b} {
		seedTenant(f, id, tenant.StatusActive, time.Now())
	}
	seedMembership(f, "alice", a, tenant.RoleMember)
	seedMembership(f, "alice", b, tenant.RoleMember)
	f.prefs["alice"] = tenant.Preferences{SubjectID: "alice", DefaultTenantID: a}
	g := newTenancyGateway(f)
	r := newTenantTestRouter(g, "alice", "user")
	for _, tc := range []struct{ path, header, want string }{
		{route + "?tenant=" + b, "", b},
		{route + "?tenant=" + b, a, a},
		{route, "", a},
		{"/read?tenant=" + b, "", a},
	} {
		w := doTenantRequest(t, r, http.MethodGet, tc.path, tc.header)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"current":"`+tc.want+`"`) {
			t.Errorf("%s header=%q: got %d %s, want %q", tc.path, tc.header, w.Code, w.Body.String(), tc.want)
		}
	}
	admin := newTenantTestRouter(g, "admin", "admin")
	if w := doTenantRequest(t, admin, http.MethodGet, route+"?tenant="+b, ""); w.Code != http.StatusForbidden {
		t.Errorf("platform admin terminal: %d %s", w.Code, w.Body.String())
	}
}

func TestResolveFallbackOrder(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	f := newFakeTenancyStores()
	seedTenant(f, "te-00000000000000aa", tenant.StatusActive, base)
	seedTenant(f, "te-00000000000000bb", tenant.StatusActive, base.Add(time.Hour))
	seedMembership(f, "alice", "te-00000000000000bb", tenant.RoleMember)
	seedMembership(f, "alice", "te-00000000000000aa", tenant.RoleMember)
	g := newTenancyGateway(f)
	r := newTenantTestRouter(g, "alice", "user")

	// No preferences: first by (created_at, id).
	w := doTenantRequest(t, r, http.MethodGet, "/read", "")
	if !strings.Contains(w.Body.String(), `"current":"te-00000000000000aa"`) {
		t.Fatalf("sorted fallback: body=%s", w.Body.String())
	}
	// last_tenant_id beats creation order.
	f.prefs["alice"] = tenant.Preferences{SubjectID: "alice", LastTenantID: "te-00000000000000bb"}
	g.InvalidateMemberships("alice")
	w = doTenantRequest(t, r, http.MethodGet, "/read", "")
	if !strings.Contains(w.Body.String(), `"current":"te-00000000000000bb"`) {
		t.Fatalf("last fallback: body=%s", w.Body.String())
	}
	// default_tenant_id beats last_tenant_id.
	f.prefs["alice"] = tenant.Preferences{SubjectID: "alice", DefaultTenantID: "te-00000000000000aa", LastTenantID: "te-00000000000000bb"}
	g.InvalidateMemberships("alice")
	w = doTenantRequest(t, r, http.MethodGet, "/read", "")
	if !strings.Contains(w.Body.String(), `"current":"te-00000000000000aa"`) {
		t.Fatalf("default fallback: body=%s", w.Body.String())
	}
}

func TestResolveUniqueTenantAndTenantRequired(t *testing.T) {
	f := newFakeTenancyStores()
	seedTenant(f, "te-1111111111111111", tenant.StatusActive, time.Now())
	seedMembership(f, "bob", "te-1111111111111111", tenant.RoleMember)
	g := newTenancyGateway(f)

	// Unique accessible tenant is chosen without preferences.
	r := newTenantTestRouter(g, "bob", "user")
	w := doTenantRequest(t, r, http.MethodGet, "/read", "")
	if !strings.Contains(w.Body.String(), `"current":"te-1111111111111111"`) {
		t.Fatalf("unique: body=%s", w.Body.String())
	}
	// No tenant at all: 403 TENANT_REQUIRED.
	f.users["carol"] = tenant.User{ID: "u-carol", Username: "carol", Status: tenant.UserStatusActive}
	r = newTenantTestRouter(g, "carol", "user")
	w = doTenantRequest(t, r, http.MethodGet, "/read", "")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), CodeTenantRequired) {
		t.Fatalf("tenant required: code=%d body=%s", w.Code, w.Body.String())
	}
}

func TestAdminResolution(t *testing.T) {
	f := newFakeTenancyStores()
	seedTenant(f, "te-aaaaaaaaaaaaaaaa", tenant.StatusActive, time.Now())
	g := newTenancyGateway(f)
	r := newTenantTestRouter(g, "root", "admin")

	// No header: cross-tenant read-only view with empty current.
	w := doTenantRequest(t, r, http.MethodGet, "/read", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"current":""`) {
		t.Fatalf("admin read: code=%d body=%s", w.Code, w.Body.String())
	}
	// Writes in the cross-tenant view must name a tenant explicitly.
	w = doTenantRequest(t, r, http.MethodPost, "/write", "")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), CodeInvalidArgument) {
		t.Fatalf("admin write no header: code=%d body=%s", w.Code, w.Body.String())
	}
	// Explicit header without membership works for the platform admin.
	w = doTenantRequest(t, r, http.MethodPost, "/write", "te-aaaaaaaaaaaaaaaa")
	if w.Code != http.StatusOK {
		t.Fatalf("admin write explicit: code=%d body=%s", w.Code, w.Body.String())
	}
}

func TestSuspendedTenantGating(t *testing.T) {
	f := newFakeTenancyStores()
	seedTenant(f, "te-5555555555555555", tenant.StatusSuspended, time.Now())
	seedMembership(f, "alice", "te-5555555555555555", tenant.RoleTenantOwner)
	g := newTenancyGateway(f)
	r := newTenantTestRouter(g, "alice", "user")

	// Reads stay allowed in a suspended tenant.
	w := doTenantRequest(t, r, http.MethodGet, "/read", "te-5555555555555555")
	if w.Code != http.StatusOK {
		t.Fatalf("suspended read: code=%d body=%s", w.Code, w.Body.String())
	}
	// Writes and executes are refused with TENANT_SUSPENDED.
	for _, path := range []string{"/write", "/exec"} {
		w = doTenantRequest(t, r, http.MethodPost, path, "te-5555555555555555")
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), CodeTenantSuspended) {
			t.Fatalf("suspended %s: code=%d body=%s", path, w.Code, w.Body.String())
		}
	}
	// The platform admin is not exempt from the suspension gate.
	ra := newTenantTestRouter(g, "root", "admin")
	w = doTenantRequest(t, ra, http.MethodPost, "/write", "te-5555555555555555")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), CodeTenantSuspended) {
		t.Fatalf("suspended admin write: code=%d body=%s", w.Code, w.Body.String())
	}
}

func TestViewerWriteForbidden(t *testing.T) {
	f := newFakeTenancyStores()
	seedTenant(f, "te-aaaaaaaaaaaaaaaa", tenant.StatusActive, time.Now())
	seedMembership(f, "eve", "te-aaaaaaaaaaaaaaaa", tenant.RoleViewer)
	g := newTenancyGateway(f)
	r := newTenantTestRouter(g, "eve", "user")

	w := doTenantRequest(t, r, http.MethodPost, "/write", "te-aaaaaaaaaaaaaaaa")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), CodeForbidden) {
		t.Fatalf("viewer write: code=%d body=%s", w.Code, w.Body.String())
	}
}

func TestStoreOutageIs503AndRecovers(t *testing.T) {
	f := newFakeTenancyStores()
	seedTenant(f, "te-aaaaaaaaaaaaaaaa", tenant.StatusActive, time.Now())
	seedMembership(f, "alice", "te-aaaaaaaaaaaaaaaa", tenant.RoleMember)
	g := newTenancyGateway(f)
	r := newTenantTestRouter(g, "alice", "user")

	f.setFailing(true)
	w := doTenantRequest(t, r, http.MethodGet, "/read", "te-aaaaaaaaaaaaaaaa")
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), CodeServiceUnavailable) {
		t.Fatalf("outage: code=%d body=%s", w.Code, w.Body.String())
	}
	var decoded ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("outage: decode body: %v", err)
	}
	if reason := decoded.Details["reason"]; reason != "store_unavailable" {
		t.Fatalf("outage: details.reason=%v want store_unavailable", reason)
	}
	// A failed lookup is not cached; recovery serves normally again.
	f.setFailing(false)
	w = doTenantRequest(t, r, http.MethodGet, "/read", "te-aaaaaaaaaaaaaaaa")
	if w.Code != http.StatusOK {
		t.Fatalf("recovery: code=%d body=%s", w.Code, w.Body.String())
	}
}

func TestNoTenancyStoreKeepsLegacyBehavior(t *testing.T) {
	// Single-tenant members can read and write without resolving a tenant header.
	g := &Gateway{tenants: coretenant.StaticProvider{}}
	r := newTenantTestRouter(g, "alice", "user")
	for _, header := range []string{"", "te-aaaaaaaaaaaaaaaa", "garbage"} {
		if w := doTenantRequest(t, r, http.MethodGet, "/read", header); w.Code != http.StatusOK {
			t.Fatalf("legacy read header=%q: code=%d", header, w.Code)
		}
		if w := doTenantRequest(t, r, http.MethodPost, "/write", header); w.Code != http.StatusOK {
			t.Fatalf("legacy write header=%q: code=%d", header, w.Code)
		}
	}
}

func TestMembershipCacheTTLAndInvalidate(t *testing.T) {
	f := newFakeTenancyStores()
	seedMembership(f, "alice", "te-aaaaaaaaaaaaaaaa", tenant.RoleMember)
	cache := newMembershipCache(f, 2*time.Second)
	now := time.Now()
	cache.now = func() time.Time { return now }

	if _, err := cache.Memberships(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Memberships(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	if f.lists != 1 {
		t.Fatalf("expected 1 store read within TTL, got %d", f.lists)
	}
	// After the TTL the cache refreshes.
	now = now.Add(3 * time.Second)
	if _, err := cache.Memberships(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	if f.lists != 2 {
		t.Fatalf("expected refresh after TTL, got %d reads", f.lists)
	}
	// Invalidate forces the next read through to the store.
	cache.Invalidate("alice")
	if _, err := cache.Memberships(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	if f.lists != 3 {
		t.Fatalf("expected read after invalidate, got %d reads", f.lists)
	}
}

func TestLastTenantRecorderThrottle(t *testing.T) {
	f := newFakeTenancyStores()
	rec := newLastTenantRecorder(f, 30*time.Second)
	now := time.Now()
	rec.now = func() time.Time { return now }
	var writes []string
	rec.write = func(subject, tenantID string) { writes = append(writes, subject+"/"+tenantID) }

	rec.Record("alice", "te-aaaaaaaaaaaaaaaa") // first observation writes
	rec.Record("alice", "te-aaaaaaaaaaaaaaaa") // unchanged: skipped
	rec.Record("alice", "te-bbbbbbbbbbbbbbbb") // changed but throttled within 30s
	if len(writes) != 1 || writes[0] != "alice/te-aaaaaaaaaaaaaaaa" {
		t.Fatalf("unexpected writes: %v", writes)
	}
	now = now.Add(31 * time.Second)
	rec.Record("alice", "te-bbbbbbbbbbbbbbbb") // throttle window passed
	if len(writes) != 2 || writes[1] != "alice/te-bbbbbbbbbbbbbbbb" {
		t.Fatalf("unexpected writes: %v", writes)
	}
}

// --- UsageBindingStore ------------------------------------------------------

// CreateUsageBinding enforces the same exclusivity and duplicate contracts as
// the PostgreSQL store so that handler tests exercise the real error mapping.
func (f *fakeTenancyStores) CreateUsageBinding(_ context.Context, b tenant.UsageBinding) (*tenant.UsageBinding, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing {
		return nil, errFakeOutage
	}
	for _, existing := range f.bindings {
		if existing.ResourceKind != b.ResourceKind || existing.ResourceName != b.ResourceName {
			continue
		}
		if existing.TenantID == b.TenantID {
			return nil, tenant.ErrConflict
		}
		if existing.BindingType == tenant.BindingTypeExclusive || b.BindingType == tenant.BindingTypeExclusive {
			return nil, tenant.ErrConflict
		}
	}
	f.bindingSeq++
	created := b
	created.ID = fmt.Sprintf("ub-%d", f.bindingSeq)
	created.CreatedAt = time.Now()
	if len(created.AllowedOperations) == 0 {
		created.AllowedOperations = []string{tenant.BindingOperationUse}
	}
	f.bindings = append(f.bindings, created)
	return &created, nil
}

func (f *fakeTenancyStores) ReleaseNode(ctx context.Context, id string, check func(context.Context) error) error {
	if err := check(ctx); err != nil {
		return err
	}
	return f.DeleteUsageBinding(ctx, id)
}
func (f *fakeTenancyStores) DeleteUsageBinding(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing {
		return errFakeOutage
	}
	for i, existing := range f.bindings {
		if existing.ID == id {
			f.bindings = append(f.bindings[:i], f.bindings[i+1:]...)
			return nil
		}
	}
	return tenant.ErrNotFound
}

func (f *fakeTenancyStores) NodeSchedulingGrants(ctx context.Context, owner string) (map[string]bool, error) {
	bindings, err := f.ListUsageBindings(ctx, tenant.ListUsageBindingsOptions{ResourceKind: "Node"})
	if err != nil {
		return nil, err
	}
	now := time.Now()
	grants := make(map[string]bool)
	for _, b := range bindings {
		if b.ResourceKind != "Node" || (b.ExpiresAt != nil && !b.ExpiresAt.After(now)) {
			continue
		}
		if b.TenantID != owner && b.BindingType == tenant.BindingTypeExclusive {
			grants[b.ResourceName] = false
		} else if b.TenantID == owner && slices.Contains(b.AllowedOperations, tenant.BindingOperationSchedule) {
			if _, reserved := grants[b.ResourceName]; !reserved {
				grants[b.ResourceName] = true
			}
		}
	}
	for name, allowed := range grants {
		if !allowed {
			delete(grants, name)
		}
	}
	return grants, nil
}

func (f *fakeTenancyStores) ListUsageBindings(_ context.Context, opt tenant.ListUsageBindingsOptions) ([]tenant.UsageBinding, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing {
		return nil, errFakeOutage
	}
	var out []tenant.UsageBinding
	for _, b := range f.bindings {
		if opt.ResourceKind != "" && b.ResourceKind != opt.ResourceKind {
			continue
		}
		if opt.ResourceName != "" && b.ResourceName != opt.ResourceName {
			continue
		}
		if opt.TenantID != "" && b.TenantID != opt.TenantID {
			continue
		}
		out = append(out, b)
	}
	return out, nil
}

func TestTenantResolutionForExistingUsernameJWT(t *testing.T) {
	const preferred = "te-bbbbbbbbbbbbbbbb"
	const username = "user"
	const subjectID = tenant.ReservedUserUserID
	f := newFakeTenancyStores()
	for _, id := range []string{"te-aaaaaaaaaaaaaaaa", preferred} {
		seedTenant(f, id, tenant.StatusActive, time.Unix(0, 0))
		f.memberships = append(f.memberships, tenant.Membership{
			TenantID: id, SubjectID: subjectID, Roles: []string{tenant.RoleMember}, Status: tenant.MembershipStatusActive,
		})
	}
	f.users[username] = tenant.User{ID: subjectID, Username: username, PlatformRole: "user", Status: tenant.UserStatusActive}
	f.prefs[subjectID] = tenant.Preferences{SubjectID: subjectID, DefaultTenantID: preferred}
	g := newTenancyGateway(f)
	g.jwtSigningKey = []byte("01234567890123456789012345678901")
	token, _, err := g.issueJWT(username, "", "user")
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.GET("/read", g.requireJWT(), g.tenantGuard(tenant.CapabilityResourceRead), func(c *gin.Context) {
		tc, _ := g.resolveTenantContext(c)
		c.String(http.StatusOK, tc.current.ID)
	})
	request := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/read", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	if w := request(); w.Code != http.StatusOK || w.Body.String() != preferred {
		t.Fatalf("user session: %d %s", w.Code, w.Body)
	}
	if f.lastTenant[subjectID] != preferred || len(f.lastTenant) != 1 {
		t.Fatalf("last tenant recorded for wrong identity: %v", f.lastTenant)
	}
	// The stable subject keeps its membership across a rename, even if a
	// different login name happens to equal the ID.
	token, _, err = g.issueJWT(subjectID, username, "user")
	if err != nil {
		t.Fatal(err)
	}
	renamed := f.users[username]
	renamed.Username = "renamed"
	delete(f.users, username)
	f.users[renamed.Username] = renamed
	f.users[subjectID] = tenant.User{ID: "other-id", Username: subjectID, PlatformRole: "user", Status: tenant.UserStatusActive}
	if w := request(); w.Code != http.StatusOK || w.Body.String() != preferred {
		t.Fatalf("renamed session: %d %s", w.Code, w.Body)
	}
	// A cached membership must not outlive a directory identity.
	delete(f.users, renamed.Username)
	if w := request(); w.Code != http.StatusUnauthorized {
		t.Fatalf("missing identity: %d %s", w.Code, w.Body)
	}
}

func (f *fakeTenancyStores) RecordStorageDownload(_ context.Context, tenantID, subjectID, classID, objectKey string, ttlSeconds int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing {
		return errFakeOutage
	}
	payload, err := json.Marshal(map[string]any{"storageClass": classID, "objectKey": objectKey, "expiresIn": ttlSeconds})
	if err != nil {
		return err
	}
	f.events = append(f.events, tenant.Event{TenantID: tenantID, Actor: subjectID, Type: "StorageDownloadIssued", Payload: payload})
	return nil
}
