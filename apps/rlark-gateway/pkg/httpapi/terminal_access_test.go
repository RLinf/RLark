package httpapi

import (
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	ca "github.com/rlinf/rlark/apps/rlark-gateway/pkg/clusteraccess"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

func TestTerminalAccessRechecksOriginalTenant(t *testing.T) {
	s := newFakeTenancyStores()
	g := &Gateway{}
	g.SetTenancy(s)
	s.users["alice"] = tenant.User{ID: "alice", Status: tenant.UserStatusActive, PlatformRole: "user"}
	s.memberships = []tenant.Membership{{SubjectID: "alice", TenantID: "other", Status: tenant.MembershipStatusActive, Roles: []string{tenant.RoleMember}}, {SubjectID: "alice", TenantID: "target", Status: tenant.MembershipStatusActive, Roles: []string{tenant.RoleMember}}}
	check := func(want error) {
		t.Helper()
		if err := g.checkTerminalAccess(t.Context(), "alice", "target"); !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	active := tenant.Tenant{ID: "target", Status: tenant.StatusActive}
	s.tenants["target"] = active
	check(nil)
	for _, status := range []tenant.Status{tenant.StatusSuspended, tenant.StatusDeleting, tenant.StatusDeleted} {
		s.tenants["target"] = tenant.Tenant{ID: "target", Status: status}
		check(ca.ErrConflict)
	}
	s.tenants["target"] = active
	s.memberships[1].Roles = []string{tenant.RoleViewer}
	check(ca.ErrConflict)
	s.memberships[1].Roles = []string{tenant.RoleMember}
	s.setFailing(true)
	check(errFakeOutage)
	s.setFailing(false)
	check(nil)
	s.memberships = s.memberships[:1]
	check(ca.ErrConflict)
}

func TestClusterAccessRemoteErrors(t *testing.T) {
	for err, status := range map[error]int{ca.ErrPermission: 422, ca.ErrTargetUnavailable: 502, ca.ErrConflict: 409, ca.ErrInvalid: 400, errFakeOutage: 503} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/", nil)
		accessError(c, err)
		if w.Code != status {
			t.Errorf("%v: got %d, want %d", err, w.Code, status)
		}
	}
}
