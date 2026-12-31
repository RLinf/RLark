package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	rlarkfake "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// 6.5.1 脚手架：隔离矩阵用例共用的网关、种子数据与路由装配。
//
// 该矩阵验证的是服务端强制的租户边界：调用方只能看到自己所属租户拥有的对象，
// 跨租户的单对象访问必须表现为"不存在"而不是"禁止"，请求体里携带的租户归属
// 永远不被信任。

const (
	matrixSubjectA = writeTestSubject // alice：仅 A 租户成员
	matrixSubjectB = "bob"            // bob：A、B 两个租户成员
	matrixOutsider = "nobody"         // nobody：无任何成员关系
)

// newMatrixGateway 构造一个同时接入租户存储与伪管理 API 的网关。
// newWriteIdentityGateway 不设置 kubeClient / accessors，这里补齐，
// 以便走管理 API 读写路径。
func newMatrixGateway(t *testing.T, stores *fakeTenancyStores, objs ...runtime.Object) *Gateway {
	t.Helper()
	g := newWriteIdentityGateway(t, stores)
	client := rlarkfake.NewSimpleClientset(objs...)
	g.kubeClient = client
	g.accessors = registerAccessors(client)
	g.images = make(map[imageHistoryKey]imageUsage)
	return g
}

// seedMatrixTenants 注册 A、B 两个 Active 租户以及三类调用方的成员关系。
func seedMatrixTenants(stores *fakeTenancyStores) {
	seedActiveTenant(stores, testTenantA)
	seedActiveTenant(stores, testTenantB)

	stores.users[matrixSubjectA] = tenant.User{ID: "tu-aaaaaaaaaaaaaaaa", Username: matrixSubjectA, Status: tenant.UserStatusActive}
	stores.users[matrixSubjectB] = tenant.User{ID: "tu-bbbbbbbbbbbbbbbb", Username: matrixSubjectB, Status: tenant.UserStatusActive}
	stores.users[matrixOutsider] = tenant.User{ID: "tu-cccccccccccccccc", Username: matrixOutsider, Status: tenant.UserStatusActive}

	seedMembership(stores, matrixSubjectA, testTenantA, tenant.RoleMember)
	seedMembership(stores, matrixSubjectB, testTenantA, tenant.RoleMember)
	seedMembership(stores, matrixSubjectB, testTenantB, tenant.RoleMember)
}

// matrixWorkflow 构造一个带租户归属标签的集群级 Workflow。
func matrixWorkflow(name, tenantID string) *rlarkiov1alpha1.Workflow {
	return &rlarkiov1alpha1.Workflow{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Labels:      map[string]string{coretenant.IDLabel: tenantID},
			Annotations: map[string]string{coretenant.CreatedByAnnotation: writeTestUserID},
		},
	}
}

// newMatrixRouter 挂载隔离矩阵需要的最小只读与写入路由，并按生产路由的方式
// 分别施加读、写能力守卫。
func newMatrixRouter(t *testing.T, g *Gateway, subject, role string) http.Handler {
	t.Helper()
	return tenantWriteTestRouter(t, g, subject, role, func(r *gin.Engine) {
		api := r.Group("/api/v1/rlinf.io/v1alpha1")

		workflows := api.Group("/workflows", g.tenantGuard(tenant.CapabilityResourceRead))
		workflows.GET("", func(c *gin.Context) { g.handleListKube(c, "workflows") })
		workflows.GET("/:name", func(c *gin.Context) { g.handleGetKube(c, "workflows") })
		write := workflows.Group("", g.tenantGuard(tenant.CapabilityWorkloadWrite))
		write.POST("", g.handleKubeCreate("workflows"))
		write.PATCH("/:name", g.handleKubePatch("workflows"))
		write.DELETE("/:name", g.handleKubeDelete("workflows"))

		nodes := api.Group("/nodes", g.tenantGuard(tenant.CapabilityResourceRead))
		nodes.GET("", g.handleListNodes)
	})
}

// matrixListNames 解析列表响应里的对象名集合。
func matrixListNames(t *testing.T, body []byte) []string {
	t.Helper()
	var parsed struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(body, &parsed))
	names := make([]string, 0, len(parsed.Items))
	for _, item := range parsed.Items {
		names = append(names, item.Metadata.Name)
	}
	return names
}

// matrixObjectLabels 解析单对象响应里的 metadata.labels。
func matrixObjectLabels(t *testing.T, body []byte) map[string]string {
	t.Helper()
	var parsed struct {
		Metadata struct {
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
	}
	require.NoError(t, json.Unmarshal(body, &parsed))
	return parsed.Metadata.Labels
}

// 6.5.2 LIST 隔离：成员只看到本租户对象；管理员看到全部。
func TestTenantIsolationMatrixListIsScopedToMembership(t *testing.T) {
	stores := newFakeTenancyStores()
	seedMatrixTenants(stores)
	g := newMatrixGateway(t, stores, matrixWorkflow("wf-a", testTenantA), matrixWorkflow("wf-b", testTenantB))

	t.Run("member sees only owned objects", func(t *testing.T) {
		r := newMatrixRouter(t, g, matrixSubjectA, "user")
		w := performJSONRequestWithTenant(t, r, http.MethodGet, "/api/v1/rlinf.io/v1alpha1/workflows", nil, testTenantA)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, []string{"wf-a"}, matrixListNames(t, w.Body.Bytes()))
	})

	t.Run("member sees only the selected tenant", func(t *testing.T) {
		r := newMatrixRouter(t, g, matrixSubjectB, "user")
		for _, tc := range []struct{ tenant, name string }{{testTenantA, "wf-a"}, {testTenantB, "wf-b"}} {
			w := performJSONRequestWithTenant(t, r, http.MethodGet, "/api/v1/rlinf.io/v1alpha1/workflows", nil, tc.tenant)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, []string{tc.name}, matrixListNames(t, w.Body.Bytes()))
		}
	})

	t.Run("admin sees every tenant", func(t *testing.T) {
		r := newMatrixRouter(t, g, "admin-1", roleAdmin)
		w := performJSONRequestWithTenant(t, r, http.MethodGet, "/api/v1/rlinf.io/v1alpha1/workflows", nil, "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.ElementsMatch(t, []string{"wf-a", "wf-b"}, matrixListNames(t, w.Body.Bytes()))
	})

	t.Run("cross tenant query parameter is refused", func(t *testing.T) {
		r := newMatrixRouter(t, g, matrixSubjectA, "user")
		w := performJSONRequestWithTenant(t, r, http.MethodGet,
			"/api/v1/rlinf.io/v1alpha1/workflows?tenant="+testTenantB, nil, testTenantA)
		require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		require.Equal(t, CodeForbidden, decodeErrorCode(t, w.Body.Bytes()))
	})

	t.Run("caller without membership is refused", func(t *testing.T) {
		r := newMatrixRouter(t, g, matrixOutsider, "user")
		w := performJSONRequestWithTenant(t, r, http.MethodGet, "/api/v1/rlinf.io/v1alpha1/workflows", nil, "")
		require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		require.Equal(t, CodeTenantRequired, decodeErrorCode(t, w.Body.Bytes()))
	})
}

// 6.5.3 GET 隔离：跨租户单对象读取报告 404，不泄露对象是否存在。
func TestTenantIsolationMatrixGetHidesForeignObjects(t *testing.T) {
	stores := newFakeTenancyStores()
	seedMatrixTenants(stores)
	g := newMatrixGateway(t, stores, matrixWorkflow("wf-a", testTenantA), matrixWorkflow("wf-b", testTenantB))
	r := newMatrixRouter(t, g, matrixSubjectA, "user")

	t.Run("owned object is readable", func(t *testing.T) {
		w := performJSONRequestWithTenant(t, r, http.MethodGet, "/api/v1/rlinf.io/v1alpha1/workflows/wf-a", nil, testTenantA)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	})

	t.Run("foreign object is reported as missing", func(t *testing.T) {
		w := performJSONRequestWithTenant(t, r, http.MethodGet, "/api/v1/rlinf.io/v1alpha1/workflows/wf-b", nil, testTenantA)
		require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		require.Equal(t, CodeResourceNotFound, decodeErrorCode(t, w.Body.Bytes()))
	})

	t.Run("unknown object is indistinguishable from a foreign one", func(t *testing.T) {
		w := performJSONRequestWithTenant(t, r, http.MethodGet, "/api/v1/rlinf.io/v1alpha1/workflows/wf-missing", nil, testTenantA)
		require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	})
}

// 6.5.4 PATCH 隔离：跨租户写入报告 404；本租户写入无法篡改归属标签。
func TestTenantIsolationMatrixPatchRejectsOwnershipTampering(t *testing.T) {
	stores := newFakeTenancyStores()
	seedMatrixTenants(stores)
	g := newMatrixGateway(t, stores, matrixWorkflow("wf-a", testTenantA), matrixWorkflow("wf-b", testTenantB))
	r := newMatrixRouter(t, g, matrixSubjectA, "user")

	t.Run("foreign object patch is reported as missing", func(t *testing.T) {
		body := map[string]any{"metadata": map[string]any{"labels": map[string]any{"env": "prod"}}}
		w := performJSONRequestWithTenant(t, r, http.MethodPatch, "/api/v1/rlinf.io/v1alpha1/workflows/wf-b", body, testTenantA)
		require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		require.Equal(t, CodeResourceNotFound, decodeErrorCode(t, w.Body.Bytes()))
	})

	t.Run("tenant label in the body is dropped", func(t *testing.T) {
		body := map[string]any{"metadata": map[string]any{"labels": map[string]any{
			coretenant.IDLabel: testTenantB,
			"env":              "prod",
		}}}
		w := performJSONRequestWithTenant(t, r, http.MethodPatch, "/api/v1/rlinf.io/v1alpha1/workflows/wf-a", body, testTenantA)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		labels := matrixObjectLabels(t, w.Body.Bytes())
		require.Equal(t, testTenantA, labels[coretenant.IDLabel], "归属标签必须保持服务端解析的租户")
		require.Equal(t, "prod", labels["env"], "非归属字段的修改应当生效")
	})
}

// 6.5.5 DELETE 隔离：跨租户删除报告 404 且不触碰对象。
func TestTenantIsolationMatrixDeleteIsScoped(t *testing.T) {
	stores := newFakeTenancyStores()
	seedMatrixTenants(stores)
	g := newMatrixGateway(t, stores, matrixWorkflow("wf-a", testTenantA), matrixWorkflow("wf-b", testTenantB))
	r := newMatrixRouter(t, g, matrixSubjectA, "user")

	t.Run("foreign object delete is reported as missing", func(t *testing.T) {
		w := performJSONRequestWithTenant(t, r, http.MethodDelete, "/api/v1/rlinf.io/v1alpha1/workflows/wf-b", nil, testTenantA)
		require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		require.Equal(t, CodeResourceNotFound, decodeErrorCode(t, w.Body.Bytes()))

		// 对象未被删除：B 租户成员仍然能够读取。
		rb := newMatrixRouter(t, g, matrixSubjectB, "user")
		get := performJSONRequestWithTenant(t, rb, http.MethodGet, "/api/v1/rlinf.io/v1alpha1/workflows/wf-b", nil, testTenantB)
		require.Equal(t, http.StatusOK, get.Code, get.Body.String())
	})

	t.Run("owned object delete succeeds", func(t *testing.T) {
		w := performJSONRequestWithTenant(t, r, http.MethodDelete, "/api/v1/rlinf.io/v1alpha1/workflows/wf-a", nil, testTenantA)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	})
}

// 6.5.6 POST 归属：归属由服务端解析的当前租户决定，请求体声明的外部租户被拒绝。
func TestTenantIsolationMatrixCreateStampsResolvedTenant(t *testing.T) {
	t.Run("body tenant outside the caller scope is refused", func(t *testing.T) {
		stores := newFakeTenancyStores()
		seedMatrixTenants(stores)
		g := newMatrixGateway(t, stores)
		r := newMatrixRouter(t, g, matrixSubjectA, "user")

		body := map[string]any{
			"metadata": map[string]any{"name": "wf-new", "labels": map[string]any{coretenant.IDLabel: testTenantB}},
		}
		w := performJSONRequestWithTenant(t, r, http.MethodPost, "/api/v1/rlinf.io/v1alpha1/workflows", body, testTenantA)
		require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		require.Equal(t, CodeForbidden, decodeErrorCode(t, w.Body.Bytes()))
	})

	t.Run("object without a tenant label inherits the current tenant", func(t *testing.T) {
		stores := newFakeTenancyStores()
		seedMatrixTenants(stores)
		g := newMatrixGateway(t, stores)
		r := newMatrixRouter(t, g, matrixSubjectA, "user")

		body := map[string]any{"metadata": map[string]any{"name": "wf-new"}}
		w := performJSONRequestWithTenant(t, r, http.MethodPost, "/api/v1/rlinf.io/v1alpha1/workflows", body, testTenantA)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		require.Equal(t, testTenantA, matrixObjectLabels(t, w.Body.Bytes())[coretenant.IDLabel])
	})

	t.Run("body tenant inside the caller scope is accepted", func(t *testing.T) {
		stores := newFakeTenancyStores()
		seedMatrixTenants(stores)
		g := newMatrixGateway(t, stores)
		r := newMatrixRouter(t, g, matrixSubjectB, "user")

		body := map[string]any{
			"metadata": map[string]any{"name": "wf-owned", "labels": map[string]any{coretenant.IDLabel: testTenantB}},
		}
		w := performJSONRequestWithTenant(t, r, http.MethodPost, "/api/v1/rlinf.io/v1alpha1/workflows", body, testTenantB)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		require.Equal(t, testTenantB, matrixObjectLabels(t, w.Body.Bytes())[coretenant.IDLabel])
	})
}

// 6.5.7 Node 绑定可见性：基础设施资源默认不可见，使用绑定后对被授权租户可见。
func TestTenantIsolationMatrixNodeVisibilityFollowsBindings(t *testing.T) {
	// 绑定结果在进程内有缓存，每个子用例使用独立网关以免互相污染。
	matrixNodeObjects := func() []runtime.Object {
		return []runtime.Object{
			&rlarkiov1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster-a"},
				Spec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "default"}},
			&rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{
				Name: "n-a", Namespace: "default",
				Labels: map[string]string{coretenant.IDLabel: testTenantA}}},
			&rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{
				Name: "n-b", Namespace: "default",
				Labels: map[string]string{coretenant.IDLabel: testTenantB}}},
		}
	}

	t.Run("without a binding a foreign node stays hidden", func(t *testing.T) {
		stores := newFakeTenancyStores()
		seedMatrixTenants(stores)
		g := newMatrixGateway(t, stores, matrixNodeObjects()...)
		r := newMatrixRouter(t, g, matrixSubjectA, "user")

		w := performJSONRequestWithTenant(t, r, http.MethodGet, "/api/v1/rlinf.io/v1alpha1/nodes", nil, testTenantA)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, []string{}, matrixListNames(t, w.Body.Bytes()))
	})

	t.Run("a usage binding makes the node visible", func(t *testing.T) {
		stores := newFakeTenancyStores()
		seedMatrixTenants(stores)
		addBinding(stores, tenant.UsageBinding{
			TenantID: testTenantA, ResourceKind: "Node", ResourceName: "n-b",
			BindingType: tenant.BindingTypeShared,
		})
		g := newMatrixGateway(t, stores, matrixNodeObjects()...)
		r := newMatrixRouter(t, g, matrixSubjectA, "user")

		w := performJSONRequestWithTenant(t, r, http.MethodGet, "/api/v1/rlinf.io/v1alpha1/nodes", nil, testTenantA)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.ElementsMatch(t, []string{"n-b"}, matrixListNames(t, w.Body.Bytes()))
	})

	t.Run("selectors are refused on the aggregated node list", func(t *testing.T) {
		stores := newFakeTenancyStores()
		seedMatrixTenants(stores)
		g := newMatrixGateway(t, stores, matrixNodeObjects()...)
		r := newMatrixRouter(t, g, matrixSubjectA, "user")

		w := performJSONRequestWithTenant(t, r, http.MethodGet,
			"/api/v1/rlinf.io/v1alpha1/nodes?labelSelector=env%3Dprod", nil, testTenantA)
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Equal(t, CodeInvalidRequest, decodeErrorCode(t, w.Body.Bytes()))
	})
}

func TestSameTenantOwnerCannotMutateAnotherCreatorsJob(t *testing.T) {
	stores := newFakeTenancyStores()
	seedMatrixTenants(stores)
	seedMembership(stores, matrixSubjectB, testTenantA, tenant.RoleTenantOwner)
	job := &rlarkiov1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "training"}}
	coretenant.SetIdentity(job, testTenantA, writeTestUserID, matrixSubjectA)
	g := newMatrixGateway(t, stores, job)
	router := tenantWriteTestRouter(t, g, matrixSubjectB, "user", func(r *gin.Engine) {
		r.GET("/jobs/:name", func(c *gin.Context) { g.handleGetKube(c, "jobs") })
		r.POST("/jobs/:name/start", g.handleStartJob)
		r.PATCH("/jobs/:name", g.handleKubePatch("jobs"))
		r.PUT("/jobs/:name", g.handleKubeUpdate("jobs"))
		r.DELETE("/jobs/:name", g.handleKubeDelete("jobs"))
	})
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/jobs/training", 200}, {"POST", "/jobs/training/start", 403}, {"PATCH", "/jobs/training", 403}, {"PUT", "/jobs/training", 403}, {"DELETE", "/jobs/training", 403},
	} {
		w := performJSONRequestWithTenant(t, router, tc.method, tc.path, map[string]any{"spec": map[string]any{"suspended": true}}, testTenantA)
		require.Equal(t, tc.want, w.Code, tc.method+" "+w.Body.String())
	}
	updated, err := g.kubeClient.RlinfV1alpha1().Jobs().Get(context.Background(), job.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.False(t, updated.Spec.Suspended)
}

func TestDefaultTenantCreatorSurvivesAccountMigration(t *testing.T) {
	for _, tc := range []struct {
		subject, creator string
		want             int
	}{
		{tenant.ReservedAdminUserID, "admin", http.StatusOK},
		{tenant.ReservedUserUserID, "user", http.StatusOK},
		{tenant.ReservedUserUserID, "admin", http.StatusForbidden},
		{tenant.ReservedAdminUserID, "", http.StatusForbidden},
	} {
		stores := newFakeTenancyStores()
		seedActiveTenant(stores, tenant.DefaultID)
		seedMembership(stores, tc.subject, tenant.DefaultID, tenant.RoleMember)
		job := &rlarkiov1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "legacy"}}
		coretenant.SetIdentity(job, tenant.DefaultID, tc.creator, "")
		g := newMatrixGateway(t, stores, job)
		stores.users[tc.subject] = tenant.User{ID: tc.subject, Username: "display", Status: tenant.UserStatusActive}
		router := tenantWriteTestRouter(t, g, tc.subject, "user", func(r *gin.Engine) { r.PATCH("/jobs/:name", g.handleKubePatch("jobs")) })
		w := performJSONRequestWithTenant(t, router, http.MethodPatch, "/jobs/legacy", map[string]any{"spec": map[string]any{"suspended": true}}, tenant.DefaultID)
		require.Equal(t, tc.want, w.Code, "subject=%s creator=%s body=%s", tc.subject, tc.creator, w.Body.String())
	}
}
