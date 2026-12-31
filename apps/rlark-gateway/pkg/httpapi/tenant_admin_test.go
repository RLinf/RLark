package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/stretchr/testify/require"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// newAdminTestRouter mounts the user and tenant administration routes behind a
// stub authenticator so the tests exercise the real middleware chain
// (must-change-password restriction and admin gate) instead of calling the
// handlers directly.
func newAdminTestRouter(g *Gateway, subject, role string, mustChange bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(log.RequestIDMiddleware())
	r.Use(func(c *gin.Context) {
		c.Set(authSubjectKey, subject)
		c.Set(authRoleKey, role)
		c.Set(authMustChangeKey, mustChange)
	})

	api := r.Group("/api/v1", restrictMustChangePassword())
	adminAPI := api.Group("", requireAdmin())

	users := api.Group("/users")
	{
		users.GET("/me", g.handleGetUser)
		users.PATCH("/me/password", g.handleChangePassword)
		users.PUT("/me/default-tenant", g.handleSetDefaultTenant)
		users.GET("/:id", g.handleGetUser)
	}
	adminAPI.GET("/users", g.handleListUsers)
	adminAPI.POST("/users/:username/reset-password", g.handleResetPassword)
	adminAPI.POST("/users/by-id/:userId/reset-password", g.handleResetPassword)

	tenants := api.Group("/tenants")
	{
		tenants.GET("", g.handleListTenants)
		tenants.POST("", g.handleCreateTenant)
		tenants.GET("/:id", g.handleGetTenant)
		tenants.PATCH("/:id", g.handleUpdateTenant)
		tenants.POST("/:id/suspend", g.handleSuspendTenant)
		tenants.POST("/:id/resume", g.handleResumeTenant)
		tenants.GET("/:id/overview", g.handleTenantOverview)
		tenants.GET("/:id/events", g.handleTenantEvents)
		tenants.GET("/:id/members", g.handleListMembers)
		tenants.POST("/:id/members", g.handleAddMember)
		tenants.PATCH("/:id/members/:memberId", g.handleUpdateMember)
		tenants.DELETE("/:id/members/:memberId", g.handleDeleteMember)
		tenants.POST("/:id/owner", g.handleTransferOwner)
	}
	return r
}

// newAdminGateway builds a gateway with a tenancy store plus the JWT settings
// the password endpoints need.
func newAdminGateway(f *fakeTenancyStores) *Gateway {
	g := newTenancyGateway(f)
	g.config = Config{JWTTokenTTL: time.Hour}
	g.jwtSigningKey = []byte("0123456789abcdef0123456789abcdef")
	return g
}

// seedUser registers a user whose subject ID differs from the username so the
// tests can prove that the stable ID, not the name, is stored on memberships.
func seedUser(f *fakeTenancyStores, id, username, platformRole string) {
	f.users[username] = tenant.User{ID: id, Username: username, DisplayName: username, PlatformRole: platformRole, Status: tenant.UserStatusActive}
}

// doJSONWithHeaders sends an optional JSON body with extra request headers.
func doJSONWithHeaders(t *testing.T, r *gin.Engine, method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(t, json.NewEncoder(&buf).Encode(body))
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decodeBody(t *testing.T, w *httptest.ResponseRecorder, out any) {
	t.Helper()
	require.NoError(t, json.NewDecoder(w.Body).Decode(out))
}

func decodeError(t *testing.T, w *httptest.ResponseRecorder) ErrorResponse {
	t.Helper()
	var resp ErrorResponse
	decodeBody(t, w, &resp)
	return resp
}

func TestCreateTenantRequiresPlatformAdmin(t *testing.T) {
	f := newFakeTenancyStores()
	g := newAdminGateway(f)
	r := newAdminTestRouter(g, "alice", "user", false)

	w := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/tenants",
		map[string]any{"displayName": "TeamA", "ownerUsername": "alice"}, nil)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Equal(t, CodeForbidden, decodeError(t, w).Code)
}

func TestCreateTenantRejectsClientSuppliedIdentifier(t *testing.T) {
	for _, field := range []string{"id", "name"} {
		t.Run(field, func(t *testing.T) {
			f := newFakeTenancyStores()
			seedUser(f, "u-alice", "alice", tenant.RoleTenantOwner)
			g := newAdminGateway(f)
			r := newAdminTestRouter(g, "admin", roleAdmin, false)

			w := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/tenants",
				map[string]any{"displayName": "TeamA", "ownerUsername": "alice", field: "te-aaaaaaaaaaaaaaaa"}, nil)
			require.Equal(t, http.StatusBadRequest, w.Code)
			resp := decodeError(t, w)
			require.Equal(t, CodeInvalidArgument, resp.Code)
			require.Equal(t, field, resp.Details["field"])
		})
	}
}

type conflictingTenantProvisioner struct{ *fakeTenancyStores }

func (s conflictingTenantProvisioner) CreateTenantWithAccount(context.Context, tenant.Tenant, string, string) (*tenant.Tenant, error) {
	return nil, fmt.Errorf("provision: %w", tenant.ErrTenantNameTaken)
}

func TestCreateTenantIdentifiesDuplicateDisplayName(t *testing.T) {
	store := newFakeTenancyStores()
	g := newAdminGateway(store)
	g.tenancy.stores = conflictingTenantProvisioner{store}
	r := newAdminTestRouter(g, "admin", roleAdmin, false)
	w := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/tenants", map[string]any{
		"displayName": "Team", "ownerUsername": "lead", "initialPassword": "Team_initial1",
	}, nil)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	response := decodeError(t, w)
	require.Equal(t, CodeConflict, response.Code)
	require.Equal(t, "tenant_name_taken", response.Details["reason"])
	require.Equal(t, "displayName", response.Details["field"])
}

func TestCreateTenantAssignsOwnerMembershipBySubjectID(t *testing.T) {
	f := newFakeTenancyStores()
	seedUser(f, "u-alice", "alice", tenant.RoleMember)
	g := newAdminGateway(f)
	r := newAdminTestRouter(g, "admin", roleAdmin, false)

	w := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/tenants",
		map[string]any{"displayName": "TeamA", "ownerUsername": "alice"}, nil)
	require.Equal(t, http.StatusCreated, w.Code)

	var created tenant.Tenant
	decodeBody(t, w, &created)
	require.Equal(t, tenant.StatusActive, created.Status)
	require.NotEmpty(t, created.ID)
	require.Equal(t, "admin", created.CreatedBy)

	var owner tenant.Membership
	found := false
	for _, m := range f.memberships {
		if m.TenantID == created.ID {
			owner, found = m, true
		}
	}
	require.True(t, found, "owner membership must be created with the tenant")
	require.Equal(t, "u-alice", owner.SubjectID)
	require.Equal(t, []string{tenant.RoleTenantOwner}, owner.Roles)
}

func TestTenantDescriptionLimitOnCreateAndEdit(t *testing.T) {
	f := newFakeTenancyStores()
	seedUser(f, "u-alice", "alice", tenant.RoleMember)
	r := newAdminTestRouter(newAdminGateway(f), "admin", roleAdmin, false)
	const path = "/api/v1/tenants"
	limit := strings.Repeat("测", 199) + "🌿"
	tooLong := limit + "a"
	create := func(description string) *httptest.ResponseRecorder {
		return doJSONWithHeaders(t, r, http.MethodPost, path, map[string]string{
			"displayName": "TeamA", "ownerUsername": "alice", "description": description,
		}, nil)
	}
	w := create(tooLong)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Equal(t, CodeInvalidArgument, decodeError(t, w).Code)
	require.Empty(t, f.tenants)
	require.Empty(t, f.memberships)

	w = create(limit)
	require.Equal(t, http.StatusCreated, w.Code)
	var created tenant.Tenant
	decodeBody(t, w, &created)
	require.Equal(t, limit, created.Description)
	patch := func(body map[string]string) *httptest.ResponseRecorder {
		return doJSONWithHeaders(t, r, http.MethodPatch, path+"/"+created.ID, body, nil)
	}
	w = patch(map[string]string{"description": tooLong})
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Equal(t, CodeInvalidArgument, decodeError(t, w).Code)
	require.Equal(t, created.Revision, f.tenants[created.ID].Revision)

	// A legacy description can be preserved on rename, replaced at the limit, or cleared.
	created.Description = tooLong
	f.tenants[created.ID] = created
	require.Equal(t, http.StatusOK, patch(map[string]string{"displayName": "Renamed"}).Code)
	require.Equal(t, tooLong, f.tenants[created.ID].Description)
	for _, description := range []string{limit, ""} {
		require.Equal(t, http.StatusOK, patch(map[string]string{"description": description}).Code)
		require.Equal(t, description, f.tenants[created.ID].Description)
	}
}

func TestInitialPasswordValidationBeforeProvisioning(t *testing.T) {
	f := newFakeTenancyStores()
	seedUser(f, "u-alice", "alice", tenant.RoleMember)
	const tenantID = "te-00000000000000aa"
	seedTenant(f, tenantID, tenant.StatusActive, time.Now())
	r := newAdminTestRouter(newAdminGateway(f), "admin", roleAdmin, false)
	for _, password := range []string{"", "Abcdef1?"} {
		create := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/tenants",
			map[string]any{"displayName": "TeamA", "ownerUsername": "alice", "initialPassword": password}, nil)
		add := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/tenants/"+tenantID+"/members",
			map[string]any{"username": "alice", "roles": []string{tenant.RoleMember}, "initialPassword": password}, nil)
		for _, w := range []*httptest.ResponseRecorder{create, add} {
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			require.Equal(t, CodeInvalidArgument, decodeError(t, w).Code)
		}
	}
	require.Len(t, f.tenants, 1)
	require.Empty(t, f.memberships)
}

func TestUpdateTenantRejectsDeprecatedOrImmutableFields(t *testing.T) {
	for _, field := range []string{"name", "id"} {
		t.Run(field, func(t *testing.T) {
			f := newFakeTenancyStores()
			const tenantID = "te-00000000000000dd"
			f.tenants[tenantID] = tenant.Tenant{ID: tenantID, Status: tenant.StatusActive, Revision: 1}
			g := newAdminGateway(f)
			r := newAdminTestRouter(g, "admin", roleAdmin, false)

			w := doJSONWithHeaders(t, r, http.MethodPatch, "/api/v1/tenants/"+tenantID,
				map[string]any{"displayName": "Renamed", field: "something"}, nil)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			resp := decodeError(t, w)
			require.Equal(t, CodeInvalidArgument, resp.Code)
			require.Equal(t, field, resp.Details["field"])
		})
	}
}

func TestUpdateTenantHonorsIfMatch(t *testing.T) {
	f := newFakeTenancyStores()
	const tenantID = "te-00000000000000aa"
	f.tenants[tenantID] = tenant.Tenant{ID: tenantID, Status: tenant.StatusActive, Revision: 3}
	g := newAdminGateway(f)
	r := newAdminTestRouter(g, "admin", roleAdmin, false)

	stale := doJSONWithHeaders(t, r, http.MethodPatch, "/api/v1/tenants/"+tenantID,
		map[string]any{"displayName": "Renamed"}, map[string]string{"If-Match": "2"})
	require.Equal(t, http.StatusConflict, w2Code(stale), stale.Body.String())

	ok := doJSONWithHeaders(t, r, http.MethodPatch, "/api/v1/tenants/"+tenantID,
		map[string]any{"displayName": "Renamed"}, map[string]string{"If-Match": "3"})
	require.Equal(t, http.StatusOK, ok.Code, ok.Body.String())

	var updated tenant.Tenant
	decodeBody(t, ok, &updated)
	require.Equal(t, "Renamed", updated.DisplayName)
	require.EqualValues(t, 4, updated.Revision)
	require.EqualValues(t, 3, f.tenants[tenantID].Revision-1)
}

// w2Code keeps the assertion readable while still reporting the body.
func w2Code(w *httptest.ResponseRecorder) int { return w.Code }

func TestMemberCannotWriteMembership(t *testing.T) {
	f := newFakeTenancyStores()
	const tenantID = "te-00000000000000bb"
	seedTenant(f, tenantID, tenant.StatusActive, time.Now())
	seedUser(f, "u-bob", "bob", tenant.RoleMember)
	seedMembership(f, "bob", tenantID, tenant.RoleMember)
	g := newAdminGateway(f)
	r := newAdminTestRouter(g, "bob", "user", false)

	w := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/tenants/"+tenantID+"/members",
		map[string]any{"username": "bob", "roles": []string{tenant.RoleMember}}, nil)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	require.Equal(t, CodeForbidden, decodeError(t, w).Code)
}

func TestLastOwnerCannotBeThemDemotedOrRemoved(t *testing.T) {
	const tenantID = "te-00000000000000cc"

	t.Run("demote", func(t *testing.T) {
		f := newFakeTenancyStores()
		seedTenant(f, tenantID, tenant.StatusActive, time.Now())
		seedMembership(f, "alice", tenantID, tenant.RoleTenantOwner)
		f.memberships[0].ID = "tm-owner"
		g := newAdminGateway(f)
		r := newAdminTestRouter(g, "alice", "user", false)

		w := doJSONWithHeaders(t, r, http.MethodPatch, "/api/v1/tenants/"+tenantID+"/members/tm-owner",
			map[string]any{"roles": []string{tenant.RoleMember}}, nil)
		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		resp := decodeError(t, w)
		require.Equal(t, CodeConflict, resp.Code)
		require.Equal(t, "last_owner", resp.Details["reason"])
	})

	t.Run("remove", func(t *testing.T) {
		f := newFakeTenancyStores()
		seedTenant(f, tenantID, tenant.StatusActive, time.Now())
		seedMembership(f, "alice", tenantID, tenant.RoleTenantOwner)
		f.memberships[0].ID = "tm-owner"
		g := newAdminGateway(f)
		r := newAdminTestRouter(g, "alice", "user", false)

		w := doJSONWithHeaders(t, r, http.MethodDelete, "/api/v1/tenants/"+tenantID+"/members/tm-owner", nil, nil)
		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		require.Equal(t, "last_owner", decodeError(t, w).Details["reason"])
	})
}

func TestRemovingMemberInvalidatesMembershipCache(t *testing.T) {
	f := newFakeTenancyStores()
	const tenantID = "te-00000000000000dd"
	seedTenant(f, tenantID, tenant.StatusActive, time.Now())
	seedUser(f, "u-bob", "bob", tenant.RoleMember)
	g := newAdminGateway(f)
	r := newAdminTestRouter(g, "admin", roleAdmin, false)

	add := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/tenants/"+tenantID+"/members",
		map[string]any{"username": "bob", "roles": []string{tenant.RoleMember}}, nil)
	require.Equal(t, http.StatusCreated, add.Code, add.Body.String())

	// Populate the cache for the target so the invalidation below is observable.
	// The cache is keyed by the membership subject ID, not the username.
	cached, err := g.tenancy.cache.Memberships(context.Background(), "u-bob")
	require.NoError(t, err)
	require.Len(t, cached, 1)
	memberID := cached[0].ID
	require.NotEmpty(t, memberID)

	del := doJSONWithHeaders(t, r, http.MethodDelete, "/api/v1/tenants/"+tenantID+"/members/"+memberID, nil, nil)
	require.Equal(t, http.StatusNoContent, del.Code, del.Body.String())

	after, err := g.tenancy.cache.Memberships(context.Background(), "u-bob")
	require.NoError(t, err)
	require.Empty(t, after, "membership cache must be invalidated after the write")
}

func TestSuspendedTenantRefusesWritesButAllowsReads(t *testing.T) {
	f := newFakeTenancyStores()
	const tenantID = "te-00000000000000ee"
	seedTenant(f, tenantID, tenant.StatusActive, time.Now())
	seedUser(f, "u-bob", "bob", tenant.RoleMember)
	g := newAdminGateway(f)
	r := newAdminTestRouter(g, "admin", roleAdmin, false)

	before := f.tenants[tenantID].Revision
	suspend := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/tenants/"+tenantID+"/suspend", nil, nil)
	require.Equal(t, http.StatusOK, suspend.Code, suspend.Body.String())
	require.Equal(t, tenant.StatusSuspended, f.tenants[tenantID].Status)
	require.Equal(t, before+1, f.tenants[tenantID].Revision)
	require.Equal(t, tenant.SuspendPolicyLetRunningFinish, f.tenants[tenantID].Settings["suspendPolicy"])

	repeat := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/tenants/"+tenantID+"/suspend",
		map[string]string{"suspendPolicy": tenant.SuspendPolicyStopRunning}, nil)
	require.Equal(t, http.StatusConflict, repeat.Code)
	require.Equal(t, "invalid_transition", decodeError(t, repeat).Details["reason"])
	require.Equal(t, tenant.SuspendPolicyLetRunningFinish, f.tenants[tenantID].Settings["suspendPolicy"])
	require.Equal(t, before+1, f.tenants[tenantID].Revision)

	write := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/tenants/"+tenantID+"/members",
		map[string]any{"username": "bob", "roles": []string{tenant.RoleMember}}, nil)
	require.Equal(t, http.StatusForbidden, write.Code, write.Body.String())
	resp := decodeError(t, write)
	require.Equal(t, CodeTenantSuspended, resp.Code)
	require.Equal(t, tenantID, resp.Details["tenant"])

	read := doJSONWithHeaders(t, r, http.MethodGet, "/api/v1/tenants/"+tenantID, nil, nil)
	require.Equal(t, http.StatusOK, read.Code, read.Body.String())
}

func TestSuspendTenantReadsPolicyFromStreamedBody(t *testing.T) {
	f := newFakeTenancyStores()
	const id = "te-00000000000000ee"
	seedTenant(f, id, tenant.StatusActive, time.Now())
	r := newAdminTestRouter(newAdminGateway(f), "admin", roleAdmin, false)
	for _, tc := range []struct {
		body string
		code int
	}{
		{`{"suspendPolicy":`, http.StatusBadRequest},
		{`{"suspendPolicy":"unknown"}`, http.StatusBadRequest},
		{`{"suspendPolicy":"StopRunning","reason":"maintenance"}`, http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/"+id+"/suspend", strings.NewReader(tc.body))
		req.ContentLength = -1
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, tc.code, w.Code, w.Body.String())
	}
	require.Equal(t, tenant.SuspendPolicyStopRunning, f.tenants[id].Settings["suspendPolicy"])
	require.Equal(t, "maintenance", f.tenants[id].StatusReason)
}

type unavailableAccountPreferences struct{ TenancyStores }

func (unavailableAccountPreferences) Preferences(context.Context, string) (*tenant.Preferences, error) {
	return nil, errFakeOutage
}

func TestAccountProfileFailsWhenDefaultTenantCannotBeRead(t *testing.T) {
	f := newFakeTenancyStores()
	seedUser(f, "u-alice", "alice", tenant.RoleMember)
	g := newAdminGateway(f)
	g.tenancy.stores = unavailableAccountPreferences{f}
	r := newAdminTestRouter(g, "u-alice", "user", false)
	w := doJSONWithHeaders(t, r, http.MethodGet, "/api/v1/users/me", nil, nil)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
}

func TestBoundAccountProfileDoesNotDependOnDefaultTenantPreferences(t *testing.T) {
	const subject = "u-alice"
	const bound = "te-00000000000000ff"
	f := newFakeTenancyStores()
	seedUser(f, subject, "alice", tenant.RoleMember)
	seedTenant(f, bound, tenant.StatusActive, time.Now())
	seedMembership(f, subject, bound, tenant.RoleMember)
	f.memberships[0].Username = "local-alice"
	g := newAdminGateway(f)
	g.tenancy.stores = unavailableAccountPreferences{f}
	r := gin.New()
	r.GET("/api/v1/users/me", func(c *gin.Context) {
		c.Set(authSubjectKey, subject)
		c.Set(authTenantKey, bound)
		c.Set(authRoleKey, "user")
	}, g.handleGetUser)
	w := doJSONWithHeaders(t, r, http.MethodGet, "/api/v1/users/me", nil, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var result map[string]any
	decodeBody(t, w, &result)
	require.Equal(t, "local-alice", result["tenantUsername"])
	require.NotContains(t, result, "defaultTenantId")
}

func TestAccountProfileShowsOnlyAnAccessibleDefaultTenant(t *testing.T) {
	const subject = "u-alice"
	const active = "te-00000000000000ff"
	const other = "te-00000000000000aa"
	for _, tc := range []struct {
		name, preferred, expected string
		status                    tenant.Status
	}{
		{"explicit default", active, active, tenant.StatusActive},
		{"suspended remains readable", active, active, tenant.StatusSuspended},
		{"other tenant", other, "", tenant.StatusActive},
		{"deleting tenant", active, "", tenant.StatusDeleting},
		{"no preference", "", "", tenant.StatusActive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeTenancyStores()
			seedUser(f, subject, "alice", tenant.RoleMember)
			seedTenant(f, active, tc.status, time.Now())
			seedMembership(f, subject, active, tenant.RoleMember)
			if tc.preferred != "" {
				require.NoError(t, f.SetDefaultTenant(context.Background(), subject, tc.preferred))
			}
			r := newAdminTestRouter(newAdminGateway(f), subject, "user", false)
			w := doJSONWithHeaders(t, r, http.MethodGet, "/api/v1/users/me", nil, nil)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var result map[string]any
			decodeBody(t, w, &result)
			if tc.expected == "" {
				require.NotContains(t, result, "defaultTenantId")
			} else {
				require.Equal(t, tc.expected, result["defaultTenantId"])
			}
		})
	}
}

func TestGetMeReturnsTenantsAndCapabilities(t *testing.T) {
	f := newFakeTenancyStores()
	const tenantID = "te-00000000000000ff"
	f.tenants[tenantID] = tenant.Tenant{ID: tenantID, DisplayName: "TeamA", Status: tenant.StatusActive}
	seedUser(f, "u-alice", "alice", tenant.RoleMember)
	seedMembership(f, "alice", tenantID, tenant.RoleTenantAdmin)
	g := newAdminGateway(f)
	r := newAdminTestRouter(g, "alice", "user", false)

	w := doJSONWithHeaders(t, r, http.MethodGet, "/api/v1/users/me", nil, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp struct {
		ID      string           `json:"id"`
		Tenants []userTenantView `json:"tenants"`
	}
	decodeBody(t, w, &resp)
	require.Equal(t, "u-alice", resp.ID)
	require.Len(t, resp.Tenants, 1)
	require.Equal(t, tenantID, resp.Tenants[0].ID)
	require.Equal(t, "TeamA", resp.Tenants[0].DisplayName)
	require.Equal(t, tenant.RoleTenantAdmin, resp.Tenants[0].Role)
	require.Contains(t, resp.Tenants[0].Capabilities, tenant.CapabilityMemberWriteAdmin)
}

func TestChangePasswordRejectsWeakPassword(t *testing.T) {
	f := newFakeTenancyStores()
	seedUser(f, "u-alice", "alice", tenant.RoleMember)
	g := newAdminGateway(f)
	r := newAdminTestRouter(g, "alice", "user", false)

	w := doJSONWithHeaders(t, r, http.MethodPatch, "/api/v1/users/me/password",
		map[string]any{"oldPassword": "whatever", "newPassword": "short"}, nil)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Equal(t, CodeInvalidArgument, decodeError(t, w).Code)
}

func TestMustChangePasswordRestrictsThenAllowsChange(t *testing.T) {
	f := newFakeTenancyStores()
	seedUser(f, "u-alice", "alice", tenant.RoleMember)
	oldHash, err := access.HashPassword("OldPassw0rd!")
	require.NoError(t, err)
	f.creds["u-alice"] = tenant.Credential{SubjectID: "u-alice", PasswordHash: oldHash, MustChangePassword: true}
	g := newAdminGateway(f)
	r := newAdminTestRouter(g, "u-alice", "user", true)

	blocked := doJSONWithHeaders(t, r, http.MethodGet, "/api/v1/tenants", nil, nil)
	require.Equal(t, http.StatusForbidden, blocked.Code, blocked.Body.String())
	require.Equal(t, "password_change_required", decodeError(t, blocked).Details["reason"])

	me := doJSONWithHeaders(t, r, http.MethodGet, "/api/v1/users/me", nil, nil)
	require.Equal(t, http.StatusOK, me.Code, me.Body.String())

	changed := doJSONWithHeaders(t, r, http.MethodPatch, "/api/v1/users/me/password",
		map[string]any{"oldPassword": "OldPassw0rd!", "newPassword": "NewPassw0rd!"}, nil)
	require.Equal(t, http.StatusOK, changed.Code, changed.Body.String())

	cred := f.creds["u-alice"]
	require.False(t, cred.MustChangePassword)
	require.True(t, access.CheckPassword(cred.PasswordHash, "NewPassw0rd!"))
	require.False(t, access.CheckPassword(cred.PasswordHash, "OldPassw0rd!"))
}

func TestResetPasswordRejectsInactiveAccounts(t *testing.T) {
	for _, status := range []tenant.UserStatus{"Deleted", tenant.UserStatusDisabled} {
		t.Run(string(status), func(t *testing.T) {
			f := newFakeTenancyStores()
			f.users["bob"] = tenant.User{ID: "u-bob", Username: "bob", Status: status}
			r := newAdminTestRouter(newAdminGateway(f), "admin", roleAdmin, false)
			for _, target := range []string{"bob", "by-id/u-bob"} {
				w := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/users/"+target+"/reset-password", nil, nil)
				require.Equal(t, http.StatusNotFound, w.Code)
				require.NotContains(t, w.Body.String(), "temporaryPassword")
				require.Empty(t, f.creds)
			}
		})
	}
}

func TestResetPasswordIssuesTemporaryPassword(t *testing.T) {
	f := newFakeTenancyStores()
	seedUser(f, "u-bob", "bob", tenant.RoleMember)
	g := newAdminGateway(f)
	r := newAdminTestRouter(g, "admin", roleAdmin, false)

	w := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/users/bob/reset-password", nil, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp struct {
		TemporaryPassword  string `json:"temporaryPassword"`
		MustChangePassword bool   `json:"mustChangePassword"`
	}
	decodeBody(t, w, &resp)
	require.NotEmpty(t, resp.TemporaryPassword)
	require.True(t, resp.MustChangePassword)

	cred := f.creds["u-bob"]
	require.True(t, cred.MustChangePassword)
	require.True(t, access.CheckPassword(cred.PasswordHash, resp.TemporaryPassword))
}

func TestResetPasswordForSameNameAdministrators(t *testing.T) {
	f := newFakeTenancyStores()
	ctx := t.Context()
	const first = "u-0000000000000001"
	const second = "u-0000000000000002"
	for id, team := range map[string]string{first: "te-alpha", second: "te-beta"} {
		f.users[id] = tenant.User{ID: id, Username: "directory" + id, LoginTenantID: team, Status: tenant.UserStatusActive}
		seedMembership(f, id, team, tenant.RoleTenantOwner)
		f.memberships[len(f.memberships)-1].Username = "lead"
		require.NoError(t, f.SetCredential(ctx, id, "original-"+id, false))
	}
	before := maps.Clone(f.creds)
	g := newAdminGateway(f)
	admin := newAdminTestRouter(g, "u-admin", roleAdmin, false)
	member := newAdminTestRouter(g, first, "user", false)
	reset := func(r *gin.Engine, target string) *httptest.ResponseRecorder {
		return doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/users/"+target+"/reset-password", nil, nil)
	}
	w := reset(admin, "lead")
	require.Equal(t, http.StatusConflict, w.Code)
	require.Equal(t, "ambiguous_username", decodeError(t, w).Details["reason"])
	f.memberships[0].Username = "localOnly"
	require.Equal(t, http.StatusNotFound, reset(admin, "localOnly").Code)
	require.Equal(t, http.StatusNotFound, reset(admin, "by-id/u-0000000000000003").Code)
	require.Equal(t, http.StatusNotFound, reset(admin, "by-id/lead").Code)
	require.Equal(t, http.StatusForbidden, reset(member, "by-id/"+second).Code)
	f.failing = true
	require.Equal(t, http.StatusServiceUnavailable, reset(admin, "by-id/"+first).Code)
	f.failing = false
	require.Equal(t, before, f.creds)

	w = reset(admin, "by-id/"+second)
	require.Equal(t, http.StatusOK, w.Code)
	var response struct{ TemporaryPassword string }
	decodeBody(t, w, &response)
	require.NotEmpty(t, response.TemporaryPassword)
	require.True(t, access.CheckPassword(f.creds[second].PasswordHash, response.TemporaryPassword))
	require.True(t, f.creds[second].MustChangePassword)
	require.Equal(t, before[first], f.creds[first])

	change := func(subject string) *httptest.ResponseRecorder {
		r := newAdminTestRouter(g, subject, "user", true)
		return doJSONWithHeaders(t, r, http.MethodPatch, "/api/v1/users/me/password",
			map[string]string{"oldPassword": response.TemporaryPassword, "newPassword": "Chosen_Secret42!"}, nil)
	}
	require.Equal(t, http.StatusForbidden, change(first).Code)
	require.Equal(t, http.StatusOK, change(second).Code)
	require.False(t, f.creds[second].MustChangePassword)
	require.True(t, access.CheckPassword(f.creds[second].PasswordHash, "Chosen_Secret42!"))
	require.Equal(t, before[first], f.creds[first])
}

// TestMembershipStoreRefusalsAreMapped proves that the administrative-member
// limit and the platform-administrator protection reach the client as distinct
// refusals instead of a generic service error: a caller can tell "the tenant is
// full" (409 admin_limit) from "you do not govern this subject" (403).
func TestMembershipStoreRefusalsAreMapped(t *testing.T) {
	const tenantID = "te-00000000000000ee"

	for _, tc := range []struct {
		name       string
		storeErr   error
		wantStatus int
		wantCode   string
		wantReason string
	}{
		{
			name:       "username in use in this tenant",
			storeErr:   fmt.Errorf("insert membership: %w", tenant.ErrUsernameTaken),
			wantStatus: http.StatusConflict,
			wantCode:   CodeConflict,
			wantReason: "username_taken",
		},
		{
			name:       "administrative member limit",
			storeErr:   fmt.Errorf("%w: tenant %s", tenant.ErrAdminLimit, tenantID),
			wantStatus: http.StatusConflict,
			wantCode:   CodeConflict,
			wantReason: "admin_limit",
		},
		{
			name:       "protected platform administrator",
			storeErr:   fmt.Errorf("%w: subject u-admin", tenant.ErrProtectedSubject),
			wantStatus: http.StatusForbidden,
			wantCode:   CodeForbidden,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeTenancyStores()
			seedTenant(f, tenantID, tenant.StatusActive, time.Now())
			seedMembership(f, "alice", tenantID, tenant.RoleTenantOwner)
			seedUser(f, "u-bob", "bob", tenant.RoleMember)
			f.upsertErr = tc.storeErr
			g := newAdminGateway(f)
			r := newAdminTestRouter(g, "alice", "user", false)

			w := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/tenants/"+tenantID+"/members",
				map[string]any{"username": "bob", "roles": []string{tenant.RoleMember}}, nil)
			require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
			resp := decodeError(t, w)
			require.Equal(t, tc.wantCode, resp.Code)
			if tc.wantReason != "" {
				require.Equal(t, tc.wantReason, resp.Details["reason"])
			}
		})
	}
}

func TestTenantAdminEndpointsRequireConfiguredStore(t *testing.T) {
	g := &Gateway{tenants: coretenant.StaticProvider{}}
	r := newAdminTestRouter(g, "admin", roleAdmin, false)

	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/tenants", map[string]any{"displayName": "TeamA"}},
		{http.MethodPatch, "/api/v1/tenants/te-0000000000000001", map[string]any{"displayName": "TeamB"}},
		{http.MethodPost, "/api/v1/tenants/te-0000000000000001/suspend", nil},
	} {
		w := doJSONWithHeaders(t, r, tc.method, tc.path, tc.body, nil)
		require.Equal(t, http.StatusNotImplemented, w.Code, tc.path)
		require.Equal(t, CodeNotConfigured, decodeError(t, w).Code, tc.path)
	}
}
