package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func TestSelectedTenantResourceAndDirectoryRoutes(t *testing.T) {
	const a, b, c = "te-aaaaaaaaaaaaaaaa", "te-bbbbbbbbbbbbbbbb", "te-cccccccccccccccc"
	f := newFakeTenancyStores()
	for _, id := range []string{a, b, c} {
		seedTenant(f, id, tenant.StatusActive, time.Now())
	}
	seedMembership(f, "alice", a, tenant.RoleMember)
	seedMembership(f, "alice", b, tenant.RoleViewer)
	f.bindings = []tenant.UsageBinding{{TenantID: a, ResourceKind: "Domain", ResourceName: "shared", AllowedOperations: []string{tenant.BindingOperationUse}}}
	objects := []runtime.Object{}
	for _, id := range []string{a, b} {
		objects = append(objects, &api.Job{ObjectMeta: metav1.ObjectMeta{Name: id, UID: "uid", ResourceVersion: "1", Labels: map[string]string{coretenant.IDLabel: id}}})
	}
	objects = append(objects, &api.Domain{ObjectMeta: metav1.ObjectMeta{Name: "shared", Labels: map[string]string{coretenant.IDLabel: b}}}, &api.Domain{ObjectMeta: metav1.ObjectMeta{Name: "private", Labels: map[string]string{coretenant.IDLabel: b}}})
	client := clientset.NewSimpleClientset(objects...)
	g := newTenancyGateway(f)
	g.kubeClient, g.accessors = client, registerAccessors(client)
	g.jwtSigningKey = []byte("01234567890123456789012345678901")
	r := gin.New()
	g.RegisterRoutes(r)
	token, _, err := g.issueJWT("alice", "alice", "user")
	require.NoError(t, err)
	request := func(method, path, body, selected string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(tenantHeader, selected)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, want, w.Code, "%s %s: %s", method, path, w.Body)
		return w
	}
	directory := request("GET", "/tenants", "", a, 200).Body.String()
	require.Contains(t, directory, a)
	require.Contains(t, directory, b)
	require.NotContains(t, directory, c)
	request("GET", "/tenants/"+b, "", a, 200)
	request("GET", "/tenants/"+c, "", a, 404)
	request("GET", "/tenants", "", c, 404)
	const collection = "/rlinf.io/v1alpha1"
	request("GET", collection+"/domains/shared", "", a, 200)
	request("GET", collection+"/domains/private", "", a, 404)
	require.Contains(t, request("GET", collection+"/domains", "", a, 200).Body.String(), "shared")
	for _, method := range []string{"GET", "PUT", "PATCH", "DELETE"} {
		request(method, collection+"/jobs/"+b, "{}", a, 404)
	}
	request("POST", collection+"/jobs/"+b+"/start", "", a, 404)
	request("POST", collection+"/jobs", `{"metadata":{"labels":{"rlark.io/tenant-id":"`+b+`"}}}`, a, 403)
	request("PATCH", collection+"/jobs/"+b, "{}", b, 403)
	request("GET", collection+"/jobs/"+b, "", b, 200)
	// A missing read capability also applies to the snapshot query endpoint.
	f.memberships[0].Roles = []string{"Unknown"}
	g.InvalidateMemberships("alice")
	require.NotContains(t, request("GET", "/tenants", "", b, 200).Body.String(), a)
	request("GET", "/tenants/"+a, "", b, 404)
	request("POST", "/snapshots/query", `{"kind":"jobs","view":"latest","filters":{"limit":1}}`, a, 403)
}

func TestTenantPodPatchPreservesIdentityAndExplicitUpdate(t *testing.T) {
	obj := &api.Pod{ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "cluster", UID: "worker-uid", ResourceVersion: "17",
		Labels: map[string]string{coretenant.IDLabel: "a", "removable": "x"}, Annotations: map[string]string{coretenant.CreatedByAnnotation: "u-1", coretenant.CreatedByUsernameAnnotation: "alice", "removable": "x"}}}
	wire, desired, err := tenantMergePatch(obj, []byte(`{"metadata":{"labels":null,"annotations":null},"spec":{"largeInteger":9007199254740993}}`))
	require.NoError(t, err)
	var result api.Pod
	require.NoError(t, json.Unmarshal(desired, &result))
	require.Equal(t, map[string]string{coretenant.IDLabel: "a"}, result.Labels)
	require.Equal(t, map[string]string{coretenant.CreatedByAnnotation: "u-1", coretenant.CreatedByUsernameAnnotation: "alice"}, result.Annotations)
	require.JSONEq(t, `{"metadata":{"labels":{"removable":null},"annotations":{"removable":null},"uid":"worker-uid","resourceVersion":"17"},"spec":{"largeInteger":9007199254740993}}`, string(wire))
	require.Contains(t, string(wire), "9007199254740993")
	require.Contains(t, string(desired), "9007199254740993")
	require.Equal(t, "x", obj.Labels["removable"])
	job := &api.Job{ObjectMeta: obj.ObjectMeta}
	wire, _, err = tenantMergePatch(job, []byte(`{"spec":{"suspended":false}}`))
	require.NoError(t, err)
	require.Contains(t, string(wire), `"suspended":false`)
}
