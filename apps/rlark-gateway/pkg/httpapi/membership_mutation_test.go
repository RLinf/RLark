package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

func TestAddingExistingMemberDoesNotChangeRoles(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	seedMembership(f, "founder", testTenantA, tenant.RoleTenantOwner)
	seedMembership(f, "owner", testTenantA, tenant.RoleTenantOwner)
	seedMembership(f, "manager", testTenantA, tenant.RoleTenantAdmin)
	router := newAdminTestRouter(newAdminGateway(f), "manager", "user", false)
	response := doJSONWithHeaders(t, router, http.MethodPost, "/api/v1/tenants/"+testTenantA+"/members",
		map[string]any{"username": "owner", "roles": []string{tenant.RoleMember}}, nil)
	require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
	require.Equal(t, []string{tenant.RoleTenantOwner}, f.memberships[1].Roles)
	require.EqualValues(t, 1, f.memberships[1].Revision)
}

type staleMemberSnapshot struct {
	*fakeTenancyStores
	previous tenant.Membership
}

// A concurrent promotion commits between reading the target and authorizing a write.
func (f staleMemberSnapshot) ListMemberships(ctx context.Context, opt tenant.ListMembershipsOptions) ([]tenant.Membership, error) {
	rows, err := f.fakeTenancyStores.ListMemberships(ctx, opt)
	if err == nil && opt.TenantID == f.previous.TenantID && opt.SubjectID == "" {
		for i := range rows {
			if rows[i].ID == f.previous.ID {
				rows[i] = f.previous
			}
		}
	}
	return rows, err
}

func TestMemberMutationUsesAuthorizedRevision(t *testing.T) {
	for _, method := range []string{http.MethodPatch, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			f := newFakeTenancyStores()
			seedActiveTenant(f, testTenantA)
			seedMembership(f, "manager", testTenantA, tenant.RoleTenantAdmin)
			seedMembership(f, "target", testTenantA, tenant.RoleMember)
			f.memberships[1].ID = "tm-target"
			previous := f.memberships[1]
			f.memberships[1].Roles = []string{tenant.RoleTenantOwner}
			f.memberships[1].Revision++
			g := newAdminGateway(f)
			g.tenancy.stores = staleMemberSnapshot{f, previous}
			router := newAdminTestRouter(g, "manager", "user", false)
			response := doJSONWithHeaders(t, router, method, "/api/v1/tenants/"+testTenantA+"/members/tm-target",
				map[string]any{"roles": []string{tenant.RoleViewer}}, nil)
			require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
			require.Equal(t, CodeConflict, decodeError(t, response).Code)
			require.Len(t, f.memberships, 2)
			require.Equal(t, []string{tenant.RoleTenantOwner}, f.memberships[1].Roles)
			require.Equal(t, previous.Revision+1, f.memberships[1].Revision)
		})
	}
}

func TestMemberUpdateHonorsIfMatch(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	seedMembership(f, "target", testTenantA, tenant.RoleMember)
	f.memberships[0].ID = "tm-target"
	r := newAdminTestRouter(newAdminGateway(f), "operator", roleAdmin, false)
	body := map[string]any{"roles": []string{tenant.RoleViewer}}
	for _, tt := range []struct {
		header string
		status int
	}{{"invalid", http.StatusBadRequest}, {"2", http.StatusConflict}, {`"1"`, http.StatusOK}} {
		w := doJSONWithHeaders(t, r, http.MethodPatch, "/api/v1/tenants/"+testTenantA+"/members/tm-target",
			body, map[string]string{"If-Match": tt.header})
		require.Equal(t, tt.status, w.Code, w.Body.String())
	}
	require.EqualValues(t, 2, f.memberships[0].Revision)
	require.Equal(t, []string{tenant.RoleViewer}, f.memberships[0].Roles)
}

type ownerTransferRecorder struct {
	*fakeTenancyStores
	target tenant.Membership
	actor  string
}

func (f *ownerTransferRecorder) TransferOwner(_ context.Context, tenantID, subjectID, actor string) (*tenant.Membership, []string, error) {
	f.target = tenant.Membership{TenantID: tenantID, SubjectID: subjectID, Roles: []string{tenant.RoleTenantOwner}}
	f.actor = actor
	return &f.target, []string{"former"}, nil
}

func TestTransferOwnerCommitsBeforeInvalidatingMemberships(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	seedMembership(f, "former", testTenantA, tenant.RoleTenantOwner)
	seedUser(f, "u-next", "next", "user")
	g := newAdminGateway(f)
	store := &ownerTransferRecorder{fakeTenancyStores: f}
	g.tenancy.stores = store

	g.tenancy.cache.ttl = time.Minute
	for _, subject := range []string{"former", "u-next", "next"} {
		_, err := g.tenancy.cache.Memberships(t.Context(), subject)
		require.NoError(t, err)
	}
	router := newAdminTestRouter(g, "operator", roleAdmin, false)
	r := doJSONWithHeaders(t, router, http.MethodPost, "/api/v1/tenants/"+testTenantA+"/owner",
		map[string]string{"username": "next"}, nil)
	require.Equal(t, http.StatusOK, r.Code, r.Body.String())
	var updated tenant.Membership
	decodeBody(t, r, &updated)
	require.Equal(t, testTenantA, updated.TenantID)
	require.Equal(t, "u-next", updated.SubjectID)
	require.Equal(t, "operator", store.actor)
	before := f.lists
	for _, subject := range []string{"former", "u-next", "next"} {
		_, err := g.tenancy.cache.Memberships(t.Context(), subject)
		require.NoError(t, err)
	}
	require.Equal(t, before+3, f.lists)
}
