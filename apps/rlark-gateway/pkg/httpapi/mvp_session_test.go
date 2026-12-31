package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/stretchr/testify/require"
)

type accountRenameRecorder struct {
	*fakeTenancyStores
	subject, tenant, alias string
}

func (s *accountRenameRecorder) RenameAccount(_ context.Context, subject, tenantID, alias string) error {
	s.subject, s.tenant, s.alias = subject, tenantID, alias
	return nil
}

func TestRenameUsesAuthenticatedMembership(t *testing.T) {
	const first = "te-aaaaaaaaaaaaaaaa"
	const second = "te-bbbbbbbbbbbbbbbb"
	const subject = "u-account"
	f := newFakeTenancyStores()
	seedTenant(f, first, tenant.StatusActive, time.Now())
	seedMembership(f, subject, first, tenant.RoleMember)
	seedTenant(f, second, tenant.StatusActive, time.Now())
	g := newAdminGateway(f)
	s := &accountRenameRecorder{fakeTenancyStores: f}
	g.SetTenancy(s)
	r := gin.New()
	g.RegisterRoutes(r)
	for _, tc := range []struct {
		name, bound, selected, wantTenant string
		status                            int
	}{
		{"bound", first, "", first, 200},
		{"other tenant on bound session", first, second, "", 404},
		{"explicit member", "", first, first, 200},
		{"explicit nonmember", "", second, "", 404},
		{"directory", "", "", "", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g.config.TenantMVP = tc.bound != ""
			s.subject, s.tenant, s.alias = "", "", ""
			token, _, err := access.IssueSessionToken(g.jwtSigningKey, time.Hour, subject, "directory", "user", false, tc.bound)
			require.NoError(t, err)
			w := doJSONWithHeaders(t, r, http.MethodPatch, "/api/v1/users/me", map[string]string{"username": "newName"},
				map[string]string{"Authorization": "Bearer " + token, tenantHeader: tc.selected})
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.status == http.StatusOK {
				require.Equal(t, subject, s.subject)
				require.Equal(t, tc.wantTenant, s.tenant)
				require.Equal(t, "newName", s.alias)
			} else {
				require.Empty(t, s.subject)
			}
		})
	}
}

type mvpRoleRecorder struct {
	*fakeTenancyStores
	err error
}

func (r *mvpRoleRecorder) SetAdministrator(_ context.Context, target tenant.Membership, administrator bool, _ string) (*tenant.Membership, []string, error) {
	if r.err != nil {
		return nil, nil, r.err
	}
	if administrator {
		target.Roles = []string{tenant.RoleTenantAdmin}
	} else {
		target.Roles = []string{tenant.RoleMember}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, m := range r.memberships {
		if m.ID == target.ID {
			r.memberships[i].Roles = target.Roles
			break
		}
	}
	return &target, []string{target.SubjectID}, nil
}

func TestTenantMVPSameNameAdministrators(t *testing.T) {
	f := newFakeTenancyStores()
	for _, a := range []struct{ team, password string }{{"Alpha", "TeamA_initial1"}, {"Beta", "TeamB_initial2"}} {
		id := "u-" + a.team
		seedTenant(f, a.team, tenant.StatusActive, time.Now())
		seedMembership(f, id, a.team, tenant.RoleTenantOwner)
		f.users[id] = tenant.User{ID: id, Username: "directory" + a.team, LoginTenantID: a.team, PlatformRole: "user", Status: tenant.UserStatusActive}
		f.memberships[len(f.memberships)-1].Username = "lead"
		hash, err := access.HashPassword(a.password)
		require.NoError(t, err)
		require.NoError(t, f.SetCredential(t.Context(), id, hash, false))
	}
	g := newAdminGateway(f)
	g.config.TenantMVP = true
	r := gin.New()
	r.POST("/api/v1/auth/login", g.handleLogin)
	for _, tc := range []struct{ login, password, team string }{
		{"lead@Alpha", "TeamA_initial1", "Alpha"}, {"lead@Beta", "TeamB_initial2", "Beta"},
		{"lead@Alpha", "TeamB_initial2", ""}, {"lead@Beta", "TeamA_initial1", ""}, {"lead", "TeamA_initial1", ""},
	} {
		w := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/auth/login", map[string]string{"username": tc.login, "password": tc.password}, nil)
		if tc.team == "" {
			require.Equal(t, http.StatusUnauthorized, w.Code)
			require.Empty(t, w.Result().Cookies())
			continue
		}
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var result struct{ Token string }
		decodeBody(t, w, &result)
		claims, ok := access.VerifyToken(g.jwtSigningKey, result.Token)
		require.True(t, ok)
		require.Equal(t, "u-"+tc.team, claims.Subject)
		require.False(t, claims.MustChangePassword)
		require.NotContains(t, w.Body.String(), "mustChangePassword")
		require.Equal(t, tc.team, claims.TenantID)
	}
}

func TestTenantMVPPasswordLogin(t *testing.T) {
	const team = "te-aaaaaaaaaaaaaaaa"
	const password = "LoginTest123!"
	hash, err := access.HashPassword(password)
	require.NoError(t, err)
	f := newFakeTenancyStores()
	seedTenant(f, tenant.DefaultID, tenant.StatusActive, time.Now())
	f.tenants[team] = tenant.Tenant{ID: team, DisplayName: "Robotics", Status: tenant.StatusActive}
	for _, account := range []struct{ id, name, role string }{
		{"u-member", "member", tenant.RoleMember},
		{"u-lead", "lead", tenant.RoleTenantAdmin},
		{tenant.ReservedUserUserID, "user", tenant.RoleMember},
	} {
		seedUser(f, account.id, account.name, "user")
		seedMembership(f, account.id, team, account.role)
		f.memberships[len(f.memberships)-1].Username = account.name
		require.NoError(t, f.SetCredential(t.Context(), account.id, hash, false))
	}
	seedMembership(f, tenant.ReservedUserUserID, tenant.DefaultID, tenant.RoleMember)
	f.memberships[len(f.memberships)-1].Username = "user"
	seedUser(f, tenant.ReservedAdminUserID, "admin", roleAdmin)
	require.NoError(t, f.SetCredential(t.Context(), tenant.ReservedAdminUserID, hash, false))
	g := newAdminGateway(f)
	g.config.TenantMVP = true
	r := gin.New()
	r.POST("/api/v1/auth/login", g.handleLogin)

	for _, tc := range []struct {
		login, password string
		status          int
		tenantID        string
	}{
		{"member", password, http.StatusUnauthorized, ""},
		{"lead", password, http.StatusUnauthorized, ""},
		{"member@Robotics", password, http.StatusOK, team},
		{"lead@" + team, password, http.StatusOK, team},
		{"member@default", password, http.StatusUnauthorized, ""},
		{"user", password, http.StatusOK, tenant.DefaultID},
		{"user@default", password, http.StatusOK, tenant.DefaultID},
		{"user@Robotics", password, http.StatusOK, team},
		{"user", "wrong", http.StatusUnauthorized, ""},
		{"admin", password, http.StatusOK, ""},
		{"admin@default", password, http.StatusUnauthorized, ""},
	} {
		t.Run(tc.login, func(t *testing.T) {
			w := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/auth/login", map[string]string{"username": tc.login, "password": tc.password}, nil)
			require.Equal(t, tc.status, w.Code)
			var result struct{ Token string }
			decodeBody(t, w, &result)
			if tc.status != http.StatusOK {
				require.Empty(t, result.Token)
				require.Empty(t, w.Result().Cookies())
				return
			}
			claims, ok := access.VerifyToken(g.jwtSigningKey, result.Token)
			require.True(t, ok)
			require.Equal(t, tc.tenantID, claims.TenantID)
		})
	}
}

func TestLegacySessionRequiresDirectoryUsername(t *testing.T) {
	f := newFakeTenancyStores()
	seedUser(f, "u-existing", "directory", "user")
	seedMembership(f, "u-existing", tenant.DefaultID, tenant.RoleMember)
	f.memberships[0].Username = "localOnly"
	g := newAdminGateway(f)
	r := gin.New()
	r.GET("/whoami", g.requireJWT(), func(c *gin.Context) { c.String(http.StatusOK, c.GetString(authSubjectKey)) })
	for _, tc := range []struct {
		name string
		code int
	}{
		{"directory", http.StatusOK},
		{"localOnly", http.StatusUnauthorized},
	} {
		token, _, err := access.IssueToken(g.jwtSigningKey, time.Hour, tc.name, "", "user")
		require.NoError(t, err)
		w := doJSONWithHeaders(t, r, http.MethodGet, "/whoami", nil, map[string]string{"Authorization": "Bearer " + token})
		require.Equal(t, tc.code, w.Code)
		if tc.code == http.StatusOK {
			require.Equal(t, "u-existing", w.Body.String())
		}
	}
}

func TestTenantMVPDirectoryAndSessionScope(t *testing.T) {
	f := newFakeTenancyStores()
	const first = "te-aaaaaaaaaaaaaaaa"
	const second = "te-bbbbbbbbbbbbbbbb"
	seedTenant(f, first, tenant.StatusActive, time.Now())
	seedTenant(f, second, tenant.StatusActive, time.Now())
	for id, name := range map[string]string{first: "Robotics", second: "Simulation"} {
		record := f.tenants[id]
		record.DisplayName = name
		f.tenants[id] = record
	}
	seedUser(f, "u-person", "u-person", "user")
	seedUser(f, "u-ops", "u-ops", "admin")
	for id, u := range f.users {
		u.Status = tenant.UserStatusActive
		f.users[id] = u
	}
	seedMembership(f, "u-person", first, tenant.RoleTenantOwner)
	seedMembership(f, "u-person", second, tenant.RoleTenantOwner)
	f.memberships[0].Username = "lead"
	f.memberships[1].Username = "otherLead"
	g := newAdminGateway(f)
	roleStore := &mvpRoleRecorder{fakeTenancyStores: f, err: tenant.ErrLastAdministrator}
	g.SetTenancy(roleStore)
	g.config.TenantMVP = true
	g.jwtSigningKey = []byte(strings.Repeat("a", 32))
	r := gin.New()
	g.RegisterRoutes(r)
	token, _, err := access.IssueSessionToken(g.jwtSigningKey, time.Hour, "u-person", "person", "user", false, first)
	require.NoError(t, err)
	headers := map[string]string{"Authorization": "Bearer " + token}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	id, ok := g.loginTenant(c, "u-person", "user", "person@Robotics")
	require.True(t, ok)
	require.Equal(t, first, id)
	_, ok = g.loginTenant(c, "u-person", "user", "person")
	require.False(t, ok)
	me := doJSONWithHeaders(t, r, "GET", "/api/v1/users/me", nil, headers)
	require.Equal(t, 200, me.Code, me.Body.String())
	require.Contains(t, me.Body.String(), first)
	require.Contains(t, me.Body.String(), `"tenantUsername":"lead"`)
	require.Contains(t, me.Body.String(), `"username":"lead"`)
	require.Contains(t, me.Body.String(), `"username":"u-person"`)
	require.NotContains(t, me.Body.String(), "otherLead")
	require.NotContains(t, me.Body.String(), second)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/tenants/" + second + "/members"}, {"PATCH", "/tenants/" + first}, {"POST", "/tenants/" + first + "/suspend"}, {"POST", "/tenants/" + first + "/resume"}, {"GET", "/tenants/" + first + "/overview"}, {"GET", "/tenants/" + first + "/events"}, {"POST", "/tenants/" + first + "/owner"}, {"DELETE", "/tenants/" + first + "/members/u-other"}, {"PUT", "/users/me/default-tenant"},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			w := doJSONWithHeaders(t, r, tc.method, "/api/v1"+tc.path, nil, headers)
			require.Equal(t, 404, w.Code, w.Body.String())
		})
	}
	w := doJSONWithHeaders(t, r, "POST", "/api/v1/tenants/"+first+"/members", map[string]any{"username": "person", "roles": []string{"Member"}}, headers)
	require.Equal(t, 400, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "initialPassword")
	w = doJSONWithHeaders(t, r, "POST", "/api/v1/tenants/"+first+"/members", map[string]any{"username": "fresh", "roles": []string{tenant.RoleTenantOwner}, "initialPassword": "Testing123!"}, headers)
	require.Equal(t, 400, w.Code)
	// Administrator role changes use the same endpoint as an ownership update in full mode.
	f.memberships[0].ID = "mb-owner"
	require.Contains(t, me.Body.String(), `"peerAdminManagement":true`)
	require.NotContains(t, me.Body.String(), tenant.RoleTenantOwner)
	require.NotContains(t, me.Body.String(), string(tenant.CapabilityMemberWriteOwner))
	for _, roles := range [][]string{{tenant.RoleTenantOwner}, {tenant.RoleTenantAdmin, tenant.RoleMember}, {tenant.RoleViewer}} {
		w = doJSONWithHeaders(t, r, "PATCH", "/api/v1/tenants/"+first+"/members/mb-owner", map[string]any{"roles": roles}, headers)
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	}
	w = doJSONWithHeaders(t, r, "GET", "/api/v1/tenants/"+first+"/members?role=TenantAdmin", nil, headers)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "mb-owner")
	require.NotContains(t, w.Body.String(), tenant.RoleTenantOwner)
	w = doJSONWithHeaders(t, r, "PATCH", "/api/v1/tenants/"+first+"/members/mb-owner", map[string]any{"roles": []string{tenant.RoleMember}}, headers)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "last_admin")
	roleStore.err = nil
	w = doJSONWithHeaders(t, r, "PATCH", "/api/v1/tenants/"+first+"/members/mb-owner", map[string]any{"roles": []string{tenant.RoleTenantAdmin}}, headers)
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), tenant.RoleTenantOwner)
	// Even a replica with an older cache entry sees role changes on the next request.
	_, err = g.tenancy.cache.Memberships(t.Context(), "u-person")
	require.NoError(t, err)
	f.mu.Lock()
	f.memberships[0].Roles = []string{tenant.RoleMember}
	f.mu.Unlock()
	w = doJSONWithHeaders(t, r, "GET", "/api/v1/users/me", nil, headers)
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), string(tenant.CapabilityMemberWriteAdmin))
	w = doJSONWithHeaders(t, r, "PATCH", "/api/v1/tenants/"+first+"/members/mb-owner", map[string]any{"roles": []string{tenant.RoleTenantAdmin}}, headers)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	f.mu.Lock()
	f.memberships[0].Roles = []string{tenant.RoleTenantOwner}
	f.mu.Unlock()
	hash, err := access.HashPassword("BeforeChange123!")
	require.NoError(t, err)
	require.NoError(t, f.SetCredential(c.Request.Context(), "u-person", hash, true))
	w = doJSONWithHeaders(t, r, "PATCH", "/api/v1/users/me/password", map[string]string{"oldPassword": "BeforeChange123!", "newPassword": "AfterChange123!"}, headers)
	require.Equal(t, 200, w.Code, w.Body.String())
	var changed struct{ Token string }
	decodeBody(t, w, &changed)
	renewed, valid := access.VerifyToken(g.jwtSigningKey, changed.Token)
	require.True(t, valid)
	require.Equal(t, first, renewed.TenantID)
	headers[tenantHeader] = second
	w = doJSONWithHeaders(t, r, "GET", "/api/v1/tenants/"+first+"/members", nil, headers)
	require.Equal(t, 404, w.Code)
	delete(headers, tenantHeader)
	old, _, err := access.IssueToken(g.jwtSigningKey, time.Hour, "u-person", "person", "user")
	require.NoError(t, err)
	headers["Authorization"] = "Bearer " + old
	w = doJSONWithHeaders(t, r, "GET", "/api/v1/users/me", nil, headers)
	require.Equal(t, 401, w.Code)
	admin, _, err := access.IssueToken(g.jwtSigningKey, time.Hour, "u-ops", "ops", "admin")
	require.NoError(t, err)
	headers["Authorization"] = "Bearer " + admin
	w = doJSONWithHeaders(t, r, "POST", "/api/v1/tenants", map[string]string{"displayName": "NewTenant", "ownerUsername": "person"}, headers)
	require.Equal(t, 400, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "initialPassword")
}

func TestMVPPeerAdministratorUpdatesFounder(t *testing.T) {
	const id = "te-aaaaaaaaaaaaaaaa"
	f := newFakeTenancyStores()
	seedTenant(f, id, tenant.StatusActive, time.Now())
	seedUser(f, "u-first", "first", "user")
	seedUser(f, "u-peer", "peer", "user")
	seedMembership(f, "u-first", id, tenant.RoleTenantOwner)
	seedMembership(f, "u-peer", id, tenant.RoleTenantAdmin)
	f.memberships[0].ID = "mb-first"
	g := newAdminGateway(f)
	g.config.TenantMVP = true
	g.SetTenancy(&mvpRoleRecorder{fakeTenancyStores: f})
	peer := newAdminTestRouter(g, "u-peer", "user", false)
	resp := doJSONWithHeaders(t, peer, http.MethodPatch, "/api/v1/tenants/"+id+"/members/mb-first",
		map[string]any{"roles": []string{tenant.RoleMember}}, nil)
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	require.Equal(t, []string{tenant.RoleMember}, f.memberships[0].Roles)
	founder := newAdminTestRouter(g, "u-first", "user", false)
	resp = doJSONWithHeaders(t, founder, http.MethodPatch, "/api/v1/tenants/"+id+"/members/mb-first",
		map[string]any{"roles": []string{tenant.RoleTenantAdmin}}, nil)
	require.Equal(t, http.StatusForbidden, resp.Code, resp.Body.String())
}

func TestMVPDirectoryWriteRoutes(t *testing.T) {
	for _, mvp := range []bool{true, false} {
		g := newAdminGateway(newFakeTenancyStores())
		g.config.TenantMVP = mvp
		router := gin.New()
		g.RegisterRoutes(router)
		registered := map[string]bool{}
		for _, route := range router.Routes() {
			registered[route.Method+" "+route.Path] = true
		}
		require.Equal(t, !mvp, registered["POST /api/v1/users"])
		require.Equal(t, !mvp, registered["DELETE /api/v1/users/:username"])
		require.True(t, registered["POST /api/v1/tenants/:id/members"])
		require.True(t, registered["POST /api/v1/users/by-id/:userId/reset-password"])
	}
}

func TestExternalEmailWithTenantStore(t *testing.T) {
	for _, tc := range []struct {
		name        string
		mvp         bool
		memberships int
		want        int
		tenantID    string
	}{
		{"directory", false, 2, 200, ""}, {"single", true, 1, 200, "te-aaaaaaaaaaaaaaaa"},
		{"none", true, 0, 401, ""}, {"ambiguous", true, 2, 401, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeTenancyStores()
			g := newAdminGateway(f)
			g.config.TenantMVP = tc.mvp
			account := &user{ID: "ext-alice", Username: "alice@example.com", Role: "user"}
			g.usersAuthoritative = true
			g.users = emailLoginProvider{stubUserProvider{caller: account}}
			for _, id := range []string{"te-aaaaaaaaaaaaaaaa", "te-bbbbbbbbbbbbbbbb"}[:tc.memberships] {
				seedTenant(f, id, tenant.StatusActive, time.Now())
				seedMembership(f, account.ID, id, tenant.RoleMember)
			}
			r := gin.New()
			r.POST("/login", g.handleLogin)
			resp := doJSONWithHeaders(t, r, http.MethodPost, "/login", map[string]string{"username": account.Username, "password": "fixture"}, nil)
			require.Equal(t, tc.want, resp.Code)
			if tc.want != 200 {
				require.Empty(t, resp.Result().Cookies())
				return
			}
			var body struct{ Token string }
			decodeBody(t, resp, &body)
			claims, ok := access.VerifyToken(g.jwtSigningKey, body.Token)
			require.True(t, ok)
			require.Equal(t, account.ID, claims.Subject)
			require.Equal(t, tc.tenantID, claims.TenantID)
		})
	}
}
