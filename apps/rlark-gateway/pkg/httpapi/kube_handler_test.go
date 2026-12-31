package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

func TestGatewayNodeMatchesSelectorUsesAnnotations(t *testing.T) {
	node := &rlarkiov1alpha1.Node{
		ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
			"rlark.io/node-category-cloud": "true",
		}},
		Status: rlarkiov1alpha1.NodeStatus{
			ObservedNodeLabels: map[string]string{"rlark.io/gpu-model": "A100"},
		},
	}
	if !gatewayNodeMatchesSelector(node, map[string]string{
		"rlark.io/node-category-cloud": "true",
		"rlark.io/gpu-model":           "A100",
	}) {
		t.Fatal("expected selector to match the observed label and managed annotation")
	}
	if gatewayNodeMatchesSelector(node, map[string]string{"rlark.io/node-category-cloud": "false"}) {
		t.Fatal("expected selector with a different annotation value not to match")
	}
}

func TestValidateTaskCreateNamespaceRejectsIneligibleClusters(t *testing.T) {
	for _, tt := range []struct {
		name    string
		cluster rlarkiov1alpha1.Cluster
	}{
		{name: "cordoned", cluster: rlarkiov1alpha1.Cluster{Spec: rlarkiov1alpha1.ClusterSpec{Cordoned: true}}},
		{name: "draining", cluster: rlarkiov1alpha1.Cluster{Spec: rlarkiov1alpha1.ClusterSpec{Draining: true}}},
		{name: "delisted", cluster: rlarkiov1alpha1.Cluster{Spec: rlarkiov1alpha1.ClusterSpec{Delisted: true}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.cluster.Name = "cluster"
			tt.cluster.Spec.AgentNamespace = "agent"
			g := &Gateway{kubeClient: clientset.NewSimpleClientset(&tt.cluster)}
			if err := g.validateTaskCreateNamespace(context.Background(), nil, "agent", languageEnglish); err == nil {
				t.Fatal("expected Task create rejection")
			} else if err.Error() != `cluster "cluster" does not accept new tasks` {
				t.Fatalf("message = %q, want the English wording only", err.Error())
			}
		})
	}
}

func TestValidateTaskCreateNamespaceAllowsEligibleCluster(t *testing.T) {
	cluster := &rlarkiov1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
		Spec:       rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent"},
	}
	g := &Gateway{kubeClient: clientset.NewSimpleClientset(cluster)}
	if err := g.validateTaskCreateNamespace(context.Background(), nil, "agent", languageChinese); err != nil {
		t.Fatal(err)
	}
}

func TestUniversalPodTaskCreateAndResumeRequireNodeOnlyContract(t *testing.T) {
	api := rlarkiov1alpha1.Task{Spec: rlarkiov1alpha1.TaskSpec{Runtime: rlarkiov1alpha1.TaskRuntimeSpec{Kind: "Docker"}, Workload: rlarkiov1alpha1.TaskWorkloadSpec{Kind: "rlinf.io/universal-pod", Version: "v1", Carrier: rlarkiov1alpha1.TaskWorkloadCarrier{Type: "rlinf.io/universal-pod", Version: "v1"}}}}
	cluster := &rlarkiov1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster"}, Spec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent", ManagementMode: rlarkiov1alpha1.ClusterManagementModeNodeOnly}}
	g := &Gateway{kubeClient: clientset.NewSimpleClientset(cluster)}
	if err := g.validateTaskCreateNamespace(context.Background(), &api, "agent", languageEnglish); err != nil {
		t.Fatal(err)
	}
	if err := g.validateTaskUnsuspendNamespace(context.Background(), &api, "agent", languageEnglish); err != nil {
		t.Fatal(err)
	}
	api.Spec.Workload.Carrier.Type = "unsupported"
	if g.validateTaskCreateNamespace(context.Background(), &api, "agent", languageEnglish) == nil {
		t.Fatal("unsupported Docker carrier admitted")
	}
	api.Spec.Runtime.Kind = "Raw"
	if g.validateTaskUnsuspendNamespace(context.Background(), &api, "agent", languageEnglish) == nil {
		t.Fatal("Raw execution admitted")
	}
}

func TestTaskCreateRejectsIneligibleClusterButExistingTaskWritesAreAllowed(t *testing.T) {
	for _, tt := range []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
	}{
		{name: "create", method: http.MethodPost, path: "/tasks?namespace=agent", body: `{"metadata":{"name":"task","namespace":"agent"}}`, wantStatus: http.StatusConflict},
		{name: "update", method: http.MethodPut, path: "/tasks/task?namespace=agent", body: `{"metadata":{"name":"task","namespace":"agent"}}`, wantStatus: http.StatusOK},
		{name: "patch", method: http.MethodPatch, path: "/tasks/task?namespace=agent", body: `{"spec":{"suspended":false}}`, wantStatus: http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			client := clientset.NewSimpleClientset(
				&rlarkiov1alpha1.Cluster{
					ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
					Spec:       rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent", Cordoned: true},
				},
				&rlarkiov1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "task", Namespace: "agent"}},
			)
			g := &Gateway{kubeClient: client, accessors: registerAccessors(client)}
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Params = gin.Params{{Key: "name", Value: "task"}}
			ctx.Set(authRoleKey, roleAdmin)
			ctx.Request = httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))

			switch tt.method {
			case http.MethodPost:
				g.handleKubeCreate("tasks")(ctx)
			case http.MethodPut:
				g.handleKubeUpdate("tasks")(ctx)
			case http.MethodPatch:
				g.handleKubePatch("tasks")(ctx)
			}

			if recorder.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, tt.wantStatus, recorder.Body.String())
			}
			if tt.wantStatus == http.StatusConflict {
				var response ErrorResponse
				if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
					t.Fatal(err)
				}
				if response.Code != CodeResourceConflict {
					t.Fatalf("code = %q, want %q", response.Code, CodeResourceConflict)
				}
			}
		})
	}
}

func TestTaskUnsuspendRejectedOnIneligibleCluster(t *testing.T) {
	for _, tt := range []struct {
		name        string
		method      string
		body        string
		clusterSpec rlarkiov1alpha1.ClusterSpec
		taskSpec    rlarkiov1alpha1.TaskSpec
		wantStatus  int
	}{
		{
			name:        "update unsuspend on cordoned cluster rejected",
			method:      http.MethodPut,
			body:        `{"metadata":{"name":"task","namespace":"agent"},"spec":{"suspended":false}}`,
			clusterSpec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent", Cordoned: true},
			taskSpec:    rlarkiov1alpha1.TaskSpec{Suspended: true},
			wantStatus:  http.StatusConflict,
		},
		{
			name:        "update unsuspend on draining cluster rejected",
			method:      http.MethodPut,
			body:        `{"metadata":{"name":"task","namespace":"agent"},"spec":{"suspended":false}}`,
			clusterSpec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent", Draining: true},
			taskSpec:    rlarkiov1alpha1.TaskSpec{Suspended: true},
			wantStatus:  http.StatusConflict,
		},
		{
			name:        "update unsuspend on delisted cluster rejected",
			method:      http.MethodPut,
			body:        `{"metadata":{"name":"task","namespace":"agent"},"spec":{"suspended":false}}`,
			clusterSpec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent", Delisted: true},
			taskSpec:    rlarkiov1alpha1.TaskSpec{Suspended: true},
			wantStatus:  http.StatusConflict,
		},
		{
			name:        "update unsuspend on eligible cluster allowed",
			method:      http.MethodPut,
			body:        `{"metadata":{"name":"task","namespace":"agent"},"spec":{"suspended":false}}`,
			clusterSpec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent"},
			taskSpec:    rlarkiov1alpha1.TaskSpec{Suspended: true},
			wantStatus:  http.StatusOK,
		},
		{
			name:        "update suspend on cordoned cluster allowed",
			method:      http.MethodPut,
			body:        `{"metadata":{"name":"task","namespace":"agent"},"spec":{"suspended":true}}`,
			clusterSpec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent", Cordoned: true},
			taskSpec:    rlarkiov1alpha1.TaskSpec{Suspended: false},
			wantStatus:  http.StatusOK,
		},
		{
			name:        "update no-op suspended false on cordoned cluster allowed",
			method:      http.MethodPut,
			body:        `{"metadata":{"name":"task","namespace":"agent"},"spec":{"suspended":false}}`,
			clusterSpec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent", Cordoned: true},
			taskSpec:    rlarkiov1alpha1.TaskSpec{Suspended: false},
			wantStatus:  http.StatusOK,
		},
		{
			name:        "patch unsuspend on cordoned cluster rejected",
			method:      http.MethodPatch,
			body:        `{"spec":{"suspended":false}}`,
			clusterSpec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent", Cordoned: true},
			taskSpec:    rlarkiov1alpha1.TaskSpec{Suspended: true},
			wantStatus:  http.StatusConflict,
		},
		{
			name:        "patch unsuspend on eligible cluster allowed",
			method:      http.MethodPatch,
			body:        `{"spec":{"suspended":false}}`,
			clusterSpec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent"},
			taskSpec:    rlarkiov1alpha1.TaskSpec{Suspended: true},
			wantStatus:  http.StatusOK,
		},
		{
			name:        "patch no-op suspended false on cordoned cluster allowed",
			method:      http.MethodPatch,
			body:        `{"spec":{"suspended":false}}`,
			clusterSpec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent", Cordoned: true},
			taskSpec:    rlarkiov1alpha1.TaskSpec{Suspended: false},
			wantStatus:  http.StatusOK,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			client := clientset.NewSimpleClientset(
				&rlarkiov1alpha1.Cluster{
					ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
					Spec:       tt.clusterSpec,
				},
				&rlarkiov1alpha1.Task{
					ObjectMeta: metav1.ObjectMeta{Name: "task", Namespace: "agent"},
					Spec:       tt.taskSpec,
				},
			)
			g := &Gateway{kubeClient: client, accessors: registerAccessors(client)}
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Params = gin.Params{{Key: "name", Value: "task"}}
			ctx.Set(authRoleKey, roleAdmin)
			path := "/tasks/task?namespace=agent"
			ctx.Request = httptest.NewRequest(tt.method, path, strings.NewReader(tt.body))

			switch tt.method {
			case http.MethodPut:
				g.handleKubeUpdate("tasks")(ctx)
			case http.MethodPatch:
				g.handleKubePatch("tasks")(ctx)
			}

			if recorder.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, tt.wantStatus, recorder.Body.String())
			}
			if tt.wantStatus == http.StatusConflict {
				var response ErrorResponse
				if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
					t.Fatal(err)
				}
				if response.Code != CodeResourceConflict {
					t.Fatalf("code = %q, want %q", response.Code, CodeResourceConflict)
				}
			}
		})
	}
}

func TestPrepareJobForCreateGeneratesResourceName(t *testing.T) {
	body := []byte(`{"apiVersion":"rlinf.io/v1alpha1","kind":"Job","metadata":{"name":"Readable Job"}}`)

	prepared, err := prepareJobForCreate(body)
	if err != nil {
		t.Fatal(err)
	}

	var job rlarkiov1alpha1.Job
	if err := json.Unmarshal(prepared, &job); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^jo-[0-9a-f]{16}$`).MatchString(job.Name) {
		t.Fatalf("generated job name %q does not match expected format", job.Name)
	}
	if got := job.Annotations[jobDisplayNameAnnotation]; got != "Readable Job" {
		t.Fatalf("display name = %q, want %q", got, "Readable Job")
	}
}

func TestPrepareJobForCreatePreservesDisplayNameAnnotation(t *testing.T) {
	body := []byte(`{"metadata":{"name":"client-name","annotations":{"rlark.io/display-name":"Training Run","rlark.io/original-created-at":"2026-12-01T08:00:00Z"}}}`)

	prepared, err := prepareJobForCreate(body)
	if err != nil {
		t.Fatal(err)
	}

	var job rlarkiov1alpha1.Job
	if err := json.Unmarshal(prepared, &job); err != nil {
		t.Fatal(err)
	}
	if got := job.Annotations[jobDisplayNameAnnotation]; got != "Training Run" {
		t.Fatalf("display name = %q, want %q", got, "Training Run")
	}
	if _, ok := job.Annotations[rlarkiov1alpha1.JobOriginalCreatedAtAnnotation]; ok {
		t.Fatal("new Job inherited the submitted original creation time")
	}
}

func TestJobWritesProtectOriginalCreationTime(t *testing.T) {
	const original = "2026-12-01T08:00:00Z"
	const override = `{"metadata":{"annotations":{"rlark.io/original-created-at":"2026-12-24T08:00:00Z"}}}`
	for _, tc := range []struct{ name, method, stored, body string }{
		{"replace annotations", "PUT", original, `{"metadata":{"annotations":{"note":"edit"}}}`},
		{"patch annotation", "PATCH", original, override},
		{"remove annotations", "PATCH", original, `{"metadata":{"annotations":null}}`},
		{"add annotation to new job", "PATCH", "", override},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := &rlarkiov1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "saved", UID: "new", ResourceVersion: "10", Labels: map[string]string{tenant.IDLabel: "a"}}}
			if tc.stored != "" {
				job.Annotations = map[string]string{rlarkiov1alpha1.JobOriginalCreatedAtAnnotation: tc.stored}
			}
			client := clientset.NewSimpleClientset(job)
			g := NewGateway(DefaultConfig())
			g.kubeClient, g.accessors = client, registerAccessors(client)
			g.users = stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{"a"}}}
			w, c := newArchiveContext(tc.body)
			c.Request.Method = tc.method
			c.Params = gin.Params{{Key: "name", Value: job.Name}}
			if tc.method == http.MethodPut {
				g.handleKubeUpdate("jobs")(c)
			} else {
				g.handleKubePatch("jobs")(c)
			}
			if w.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			stored, err := client.RlinfV1alpha1().Jobs().Get(t.Context(), job.Name, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := stored.Annotations[rlarkiov1alpha1.JobOriginalCreatedAtAnnotation]; got != tc.stored || ok != (tc.stored != "") {
				t.Fatalf("original creation time changed: %v", stored.Annotations)
			}
		})
	}
}

func TestPrepareJobForCreateRejectsLongDisplayName(t *testing.T) {
	body := []byte(`{"metadata":{"name":"client-name","annotations":{"rlark.io/display-name":"123456789012345678901234567890123456789012345678901"}}}`)

	if _, err := prepareJobForCreate(body); err == nil {
		t.Fatal("expected error for a job name longer than 50 characters")
	}
}

func TestPrepareJobForCreatePreservesFrontendJobRequest(t *testing.T) {
	body := []byte(`{
		"apiVersion":"rlinf.io/v1alpha1",
		"kind":"Job",
		"metadata":{"name":"jo-7bdbef36d2624b03","annotations":{"rlark.io/display-name":"tagtest"}},
		"spec":{
			"domain":"lky-test-domain",
			"tags":[{"key":"user","values":["tang","yanhan"]},{"key":"usage","values":["test","tag"]}],
			"tasks":[{
				"name":"actor","head":true,"role":"Actor",
				"placement":{"nodeSelector":{"kubernetes.io/hostname":"hgx-049"}},
				"runtime":{"kind":"Kubernetes"},
				"workload":{"kind":"rlinf.io/ray","version":"v1","parameters":{"role":"head","prepare":{"inline":"sleep 600"},"run":{"inline":"python train.py"}},"carrier":{"type":"rlinf.io/kubernetes-statefulset","version":"v1","parameters":{"replicas":1}},"template":{"spec":{"containers":[{"name":"main","image":"example.com/rlark:latest","env":[{"name":"RLARK_TASK_ROLE","value":"Actor"}],"resources":{"requests":{},"limits":{}}}],"volumes":[]}}}
			}]
		}
	}`)

	prepared, err := prepareJobForCreate(body)
	if err != nil {
		t.Fatal(err)
	}

	var job rlarkiov1alpha1.Job
	if err := json.Unmarshal(prepared, &job); err != nil {
		t.Fatal(err)
	}
	if job.Spec.Domain != "lky-test-domain" {
		t.Fatalf("domain = %q, want lky-test-domain", job.Spec.Domain)
	}
	if len(job.Spec.Tags) != 2 || job.Spec.Tags[0].Key != "user" || len(job.Spec.Tags[0].Values) != 2 {
		t.Fatalf("tags = %#v, want frontend tags preserved", job.Spec.Tags)
	}
	if len(job.Spec.Tasks) != 1 {
		t.Fatalf("tasks = %#v, want one task", job.Spec.Tasks)
	}
	task := job.Spec.Tasks[0]
	if task.Runtime.Kind != rlarkiov1alpha1.RuntimeKindKubernetes || task.Role != rlarkiov1alpha1.TaskRoleActor {
		t.Fatalf("task = %#v, want Kubernetes Actor task", task)
	}
	if task.Workload.Kind != "rlinf.io/ray" || task.Workload.Carrier.Type != "rlinf.io/kubernetes-statefulset" {
		t.Fatalf("workload = %#v, want Ray on StatefulSet", task.Workload)
	}
	var carrier struct {
		Replicas int32 `json:"replicas"`
	}
	if err := json.Unmarshal(task.Workload.Carrier.Parameters.Raw, &carrier); err != nil || carrier.Replicas != 1 {
		t.Fatalf("carrier parameters = %s, error = %v", task.Workload.Carrier.Parameters.Raw, err)
	}
	if got := job.Annotations[jobDisplayNameAnnotation]; got != "tagtest" {
		t.Fatalf("display name = %q, want tagtest", got)
	}
}

func kubeListOptionsForQuery(t *testing.T, query string) (metav1.ListOptions, error) {
	t.Helper()

	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "/probe?"+query, nil)
	return parseKubeListOptions(ctx)
}

func TestHandleListNodesFiltersNamespacesNotOwnedByClusters(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := clientset.NewSimpleClientset(
		&rlarkiov1alpha1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: "cluster-a"},
			Spec:       rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent-cluster-a"},
		},
		&rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "owned-node", Namespace: "agent-cluster-a"}},
		&rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "orphan-node", Namespace: "rlark-poc"}},
	)
	g := &Gateway{kubeClient: client, accessors: registerAccessors(client)}

	response := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(response)
	// The namespace filter under test is independent of tenant visibility, and
	// an administrator keeps the list free of a tenant restriction.
	ctx.Set(authRoleKey, roleAdmin)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/nodes", nil)
	g.handleListNodes(ctx)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	var result rlarkiov1alpha1.NodeList
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].Name != "owned-node" {
		t.Fatalf("items = %#v, want only owned-node", result.Items)
	}
}

func TestHandleListNodesHidesDelistedClusterNodesFromNonAdmins(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := clientset.NewSimpleClientset(
		&rlarkiov1alpha1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: "active-cluster"},
			Spec:       rlarkiov1alpha1.ClusterSpec{AgentNamespace: "active-agent"},
		},
		&rlarkiov1alpha1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: "delisted-cluster"},
			Spec:       rlarkiov1alpha1.ClusterSpec{AgentNamespace: "delisted-agent", Delisted: true},
		},
		&rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "active-node", Namespace: "active-agent"}},
		&rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "delisted-node", Namespace: "delisted-agent"}},
	)
	g := &Gateway{
		kubeClient: client,
		accessors:  registerAccessors(client),
		users:      stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{tenant.DefaultID}}},
	}

	response := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(response)
	ctx.Set(authSubjectKey, "user")
	ctx.Request = httptest.NewRequest(http.MethodGet, "/nodes", nil)
	g.handleListNodes(ctx)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	var result rlarkiov1alpha1.NodeList
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].Name != "active-node" {
		t.Fatalf("items = %#v, want only active-node", result.Items)
	}
}

func TestHandleListNodesShowsDelistedClusterNodesToAdmins(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := clientset.NewSimpleClientset(
		&rlarkiov1alpha1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: "delisted-cluster"},
			Spec:       rlarkiov1alpha1.ClusterSpec{AgentNamespace: "delisted-agent", Delisted: true},
		},
		&rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "delisted-node", Namespace: "delisted-agent"}},
	)
	g := &Gateway{kubeClient: client, accessors: registerAccessors(client)}

	response := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(response)
	ctx.Set(authRoleKey, "admin")
	ctx.Request = httptest.NewRequest(http.MethodGet, "/nodes", nil)
	g.handleListNodes(ctx)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	var result rlarkiov1alpha1.NodeList
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].Name != "delisted-node" {
		t.Fatalf("items = %#v, want delisted-node", result.Items)
	}
}

func TestHandleListNodesExcludesAnExplicitOrphanNamespace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := clientset.NewSimpleClientset(
		&rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "orphan-node", Namespace: "rlark-poc"}},
	)
	g := &Gateway{kubeClient: client, accessors: registerAccessors(client)}

	response := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(response)
	ctx.Set(authRoleKey, roleAdmin)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/nodes?namespace=rlark-poc", nil)
	g.handleListNodes(ctx)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	var result rlarkiov1alpha1.NodeList
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Items == nil || len(result.Items) != 0 {
		t.Fatalf("items = %#v, want a non-nil empty Node list", result.Items)
	}
	var envelope map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if _, ok := envelope["metadata"]; ok {
		t.Fatalf("response metadata = %#v, want no envelope metadata", envelope["metadata"])
	}
}

func TestHandleListNodesPassesBoundedLimitToNamespaces(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := clientset.NewSimpleClientset(
		&rlarkiov1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster-a"}, Spec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent-a"}},
		&rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "agent-a"}},
	)
	var gotLimit int64
	g := &Gateway{
		kubeClient: client,
		accessors:  registerAccessors(client),
		nodeLister: nodeListerFunc(func(_ context.Context, _ string, opts metav1.ListOptions) (*rlarkiov1alpha1.NodeList, error) {
			gotLimit = opts.Limit
			return &rlarkiov1alpha1.NodeList{Items: []rlarkiov1alpha1.Node{{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "agent-a"}}}}, nil
		}),
	}

	response := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(response)
	ctx.Set(authRoleKey, roleAdmin)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/nodes?limit=1", nil)
	g.handleListNodes(ctx)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	if gotLimit != 2 {
		t.Fatalf("downstream limit = %d, want 2", gotLimit)
	}
}

func TestHandleListNodesFiltersBeforePagination(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := clientset.NewSimpleClientset(
		&rlarkiov1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster-a"}, Spec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent-a"}},
		&rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "orphan", Namespace: "orphan"}},
		&rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "agent-a"}},
		&rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "agent-a"}},
	)
	g := &Gateway{kubeClient: client, accessors: registerAccessors(client)}

	response := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(response)
	ctx.Set(authRoleKey, roleAdmin)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/nodes?limit=1", nil)
	g.handleListNodes(ctx)
	if response.Code != http.StatusOK {
		t.Fatalf("first page status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	var first rlarkiov1alpha1.NodeList
	if err := json.Unmarshal(response.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if len(first.Items) != 1 || first.Items[0].Name != "a" || first.Continue == "" {
		t.Fatalf("first page = %#v, want Node a and continue", first)
	}

	response = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(response)
	ctx.Set(authRoleKey, roleAdmin)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/nodes?limit=1&continue="+first.Continue, nil)
	g.handleListNodes(ctx)
	if response.Code != http.StatusOK {
		t.Fatalf("second page status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	var second rlarkiov1alpha1.NodeList
	if err := json.Unmarshal(response.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if len(second.Items) != 1 || second.Items[0].Name != "b" || second.Continue != "" {
		t.Fatalf("second page = %#v, want final Node b", second)
	}
}

func TestHandleListNodesPaginatesAcrossLimitedNamespaceLists(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := clientset.NewSimpleClientset(
		&rlarkiov1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster-a"}, Spec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent-a"}},
		&rlarkiov1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster-b"}, Spec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent-b"}},
	)
	nodesByNamespace := map[string][]rlarkiov1alpha1.Node{
		"agent-a": {
			{ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "agent-a"}},
			{ObjectMeta: metav1.ObjectMeta{Name: "a2", Namespace: "agent-a"}},
			{ObjectMeta: metav1.ObjectMeta{Name: "a3", Namespace: "agent-a"}},
			{ObjectMeta: metav1.ObjectMeta{Name: "a4", Namespace: "agent-a"}},
			{ObjectMeta: metav1.ObjectMeta{Name: "a5", Namespace: "agent-a"}},
		},
		"agent-b": {{ObjectMeta: metav1.ObjectMeta{Name: "b1", Namespace: "agent-b"}}},
	}
	g := &Gateway{
		kubeClient: client,
		accessors:  registerAccessors(client),
		nodeLister: nodeListerFunc(func(_ context.Context, namespace string, opts metav1.ListOptions) (*rlarkiov1alpha1.NodeList, error) {
			start := 0
			if opts.Continue != "" {
				var err error
				start, err = strconv.Atoi(opts.Continue)
				if err != nil {
					return nil, err
				}
			}
			end := min(start+int(opts.Limit), len(nodesByNamespace[namespace]))
			result := &rlarkiov1alpha1.NodeList{Items: nodesByNamespace[namespace][start:end]}
			if end < len(nodesByNamespace[namespace]) {
				result.Continue = strconv.Itoa(end)
			}
			return result, nil
		}),
	}

	var names []string
	continueToken := ""
	for {
		response := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(response)
		ctx.Set(authRoleKey, roleAdmin)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/nodes?limit=2&continue="+continueToken, nil)
		g.handleListNodes(ctx)
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
		}
		var page rlarkiov1alpha1.NodeList
		if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			names = append(names, item.Name)
		}
		if page.Continue == "" {
			break
		}
		continueToken = page.Continue
	}
	if want := []string{"a1", "a2", "a3", "a4", "a5", "b1"}; !slices.Equal(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
}

// A single page must not read every Node of every selected namespace: the
// aggregation stops as soon as it holds one item more than the requested limit.
func TestHandleListNodesStopsReadingOnceLimitIsReached(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := clientset.NewSimpleClientset(
		&rlarkiov1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster-a"}, Spec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent-a"}},
		&rlarkiov1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster-b"}, Spec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent-b"}},
	)
	nodesByNamespace := map[string][]rlarkiov1alpha1.Node{"agent-a": {}, "agent-b": {}}
	for i := range 100 {
		nodesByNamespace["agent-a"] = append(nodesByNamespace["agent-a"], rlarkiov1alpha1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("a%03d", i), Namespace: "agent-a"},
		})
		nodesByNamespace["agent-b"] = append(nodesByNamespace["agent-b"], rlarkiov1alpha1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("b%03d", i), Namespace: "agent-b"},
		})
	}
	var listCalls int
	queried := map[string]int{}
	g := &Gateway{
		kubeClient: client,
		accessors:  registerAccessors(client),
		nodeLister: nodeListerFunc(func(_ context.Context, namespace string, opts metav1.ListOptions) (*rlarkiov1alpha1.NodeList, error) {
			listCalls++
			queried[namespace]++
			start := 0
			if opts.Continue != "" {
				var err error
				start, err = strconv.Atoi(opts.Continue)
				if err != nil {
					return nil, err
				}
			}
			end := min(start+int(opts.Limit), len(nodesByNamespace[namespace]))
			result := &rlarkiov1alpha1.NodeList{Items: nodesByNamespace[namespace][start:end]}
			if end < len(nodesByNamespace[namespace]) {
				result.Continue = strconv.Itoa(end)
			}
			return result, nil
		}),
	}

	response := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(response)
	ctx.Set(authRoleKey, roleAdmin)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/nodes?limit=5", nil)
	g.handleListNodes(ctx)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	var page rlarkiov1alpha1.NodeList
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 5 || page.Items[0].Name != "a000" || page.Items[4].Name != "a004" {
		t.Fatalf("items = %v, want a000..a004", page.Items)
	}
	if page.Continue == "" {
		t.Fatal("continue token is empty, want more pages")
	}
	if listCalls != 1 {
		t.Fatalf("list calls = %d, want a single bounded request", listCalls)
	}
	if queried["agent-b"] != 0 {
		t.Fatalf("agent-b was listed %d times, want 0 before the limit is exhausted", queried["agent-b"])
	}
}

func TestHandleListNodesDeduplicatesDuplicateAgentNamespace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := clientset.NewSimpleClientset(
		&rlarkiov1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster-a"}, Spec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent-a"}},
		&rlarkiov1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster-b"}, Spec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent-a"}},
		&rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "owned-node", Namespace: "agent-a"}},
	)
	g := &Gateway{kubeClient: client, accessors: registerAccessors(client)}

	response := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(response)
	ctx.Set(authRoleKey, roleAdmin)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/nodes", nil)
	g.handleListNodes(ctx)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	var result rlarkiov1alpha1.NodeList
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].Name != "owned-node" {
		t.Fatalf("items = %#v, want owned-node", result.Items)
	}
}

func TestParseKubeListOptionsBoundsAnOmittedLimit(t *testing.T) {
	opts, err := kubeListOptionsForQuery(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if opts.Limit != maxListLimit {
		t.Fatalf("limit = %d, want the bounded default %d", opts.Limit, maxListLimit)
	}
}

func TestParseKubeListOptionsKeepsAnExplicitLimit(t *testing.T) {
	opts, err := kubeListOptionsForQuery(t, "limit=2")
	if err != nil {
		t.Fatal(err)
	}
	if opts.Limit != 2 {
		t.Fatalf("limit = %d, want 2", opts.Limit)
	}
}

func TestParseKubeListOptionsRejectsUnusableLimit(t *testing.T) {
	for _, query := range []string{"limit=abc", "limit=0", "limit=-1", "limit=501"} {
		if _, err := kubeListOptionsForQuery(t, query); err == nil {
			t.Fatalf("query %q was accepted, want rejection", query)
		}
	}
}

func TestParseKubeListOptionsRejectsOffset(t *testing.T) {
	// The management API has no offset. Silently ignoring it would return the
	// first page while the caller believes it skipped ahead.
	for _, query := range []string{"offset=1", "limit=1&offset=1", "offset=0"} {
		_, err := kubeListOptionsForQuery(t, query)
		var invalid *invalidQueryParam
		if !errors.As(err, &invalid) {
			t.Fatalf("query %q error = %v, want an invalid query parameter", query, err)
		}
		if invalid.Param != "offset" {
			t.Fatalf("query %q rejected parameter %q, want offset", query, invalid.Param)
		}
	}
}

func TestHandleListJobTagsKubeRefusesForeignTenantFilter(t *testing.T) {
	// The Kubernetes fallback aggregates the same vocabulary as the database
	// path, so it has to refuse a filter pointing outside the caller scope the
	// same way a Job list does.
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/probe?tenant=team-b", nil)
	ctx.Set(authSubjectKey, "user")

	g := &Gateway{
		accessors: registerAccessors(clientset.NewSimpleClientset()),
		users:     stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{"team-a"}}},
	}
	g.handleListJobTagsKube(ctx)

	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d (body %s)", recorder.Code, http.StatusForbidden, recorder.Body.String())
	}
}

func TestHandleListJobTagsKubeRestrictsVocabularyToCallerScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/probe", nil)
	ctx.Set(authSubjectKey, "user")

	client := clientset.NewSimpleClientset(
		&rlarkiov1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "mine", Namespace: "ns", Labels: map[string]string{tenant.IDLabel: "team-a"}},
			Spec:       rlarkiov1alpha1.JobSpec{Tags: []rlarkiov1alpha1.JobTag{{Key: "owner", Values: []string{"team-a"}}}},
		},
		&rlarkiov1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "theirs", Namespace: "ns", Labels: map[string]string{tenant.IDLabel: "team-b"}},
			Spec:       rlarkiov1alpha1.JobSpec{Tags: []rlarkiov1alpha1.JobTag{{Key: "secret", Values: []string{"team-b"}}}},
		},
	)
	g := &Gateway{
		accessors: registerAccessors(client),
		users:     stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{"team-a"}}},
	}
	g.handleListJobTagsKube(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", recorder.Code, http.StatusOK, recorder.Body.String())
	}
	var payload struct {
		Items []jobTag `json:"items"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Items) != 1 || payload.Items[0].Key != "owner" {
		t.Fatalf("tags = %#v, want only the tags of the caller tenant", payload.Items)
	}
}

func TestWithListEnvelopeReportsTheAppliedWindow(t *testing.T) {
	normalized := map[string]any{
		"items":    []any{map[string]any{"metadata": map[string]any{"name": "a"}}},
		"metadata": map[string]any{"continue": "token", "remainingItemCount": float64(4)},
	}

	root, ok := withListEnvelope(normalized, maxListLimit).(map[string]any)
	if !ok {
		t.Fatalf("envelope type = %T, want map", withListEnvelope(normalized, maxListLimit))
	}
	if root["limit"] != maxListLimit {
		t.Fatalf("limit = %v, want %d", root["limit"], maxListLimit)
	}
	if root["hasMore"] != true {
		t.Fatalf("hasMore = %v, want true", root["hasMore"])
	}
	if root["total"] != 5 {
		t.Fatalf("total = %v, want 5", root["total"])
	}
}

// The typed client clears TypeMeta, so a Kubernetes-backed single-object read
// would answer without apiVersion and kind while the database-backed read keeps
// them. Both must report the same shape.
func TestWithRestoredTypeMetaStampsApiVersionAndKind(t *testing.T) {
	domain := &rlarkiov1alpha1.Domain{ObjectMeta: metav1.ObjectMeta{Name: "dom"}}

	restored, ok := withRestoredTypeMeta(domain).(*rlarkiov1alpha1.Domain)
	if !ok {
		t.Fatalf("restored value = %T, want *Domain", withRestoredTypeMeta(domain))
	}
	if restored.APIVersion != "rlinf.io/v1alpha1" {
		t.Errorf("apiVersion = %q, want rlinf.io/v1alpha1", restored.APIVersion)
	}
	if restored.Kind != "Domain" {
		t.Errorf("kind = %q, want Domain", restored.Kind)
	}

	// The accessor may hand back a pointer other readers share, so the original
	// object must not be stamped in place.
	if domain.Kind != "" || domain.APIVersion != "" {
		t.Errorf("source object was mutated: %+v", domain.TypeMeta)
	}

	body, err := json.Marshal(normalizedTenantObject(restored))
	if err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatal(err)
	}
	if response["kind"] != "Domain" || response["apiVersion"] != "rlinf.io/v1alpha1" {
		t.Errorf("response = %s, want apiVersion and kind present", body)
	}
}

// handleGetKube has to restore TypeMeta inside the tenant normalization:
// normalizedTenantObject turns its argument into a plain map and
// withRestoredTypeMeta only recognizes a runtime.Object, so a swapped nesting
// order would silently answer without a kind again. Asserting both the kind and
// the normalized tenant label on the handler response is what pins the order
// down; the unit tests above pass either way.
func TestHandleGetKubeReportsKindAndTheNormalizedTenant(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/probe", nil)
	ctx.Params = gin.Params{{Key: "name", Value: "legacy"}}
	ctx.Set(authSubjectKey, "user")

	// A Job created before tenant labelling, read by a non-admin caller: the
	// scope has to admit it as the default tenant, so the response passes
	// through the tenant authorization branch and not an admin shortcut.
	client := clientset.NewSimpleClientset(&rlarkiov1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "legacy"},
	})
	g := &Gateway{
		accessors: registerAccessors(client),
		users:     stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{tenant.DefaultID}}},
	}
	g.handleGetKube(ctx, "jobs")

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", recorder.Code, http.StatusOK, recorder.Body.String())
	}
	var response struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
		Metadata   struct {
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if want := rlarkiov1alpha1.GroupVersion.String(); response.APIVersion != want || response.Kind != "Job" {
		t.Errorf("apiVersion/kind = %q/%q, want %q/Job", response.APIVersion, response.Kind, want)
	}
	if got := response.Metadata.Labels[tenant.IDLabel]; got != tenant.DefaultID {
		t.Errorf("tenant label = %q, want %q", got, tenant.DefaultID)
	}
}

func TestWithRestoredTypeMetaKeepsExistingKindAndUnknownValues(t *testing.T) {
	pod := &rlarkiov1alpha1.Pod{
		TypeMeta:   metav1.TypeMeta{APIVersion: "rlinf.io/v1alpha1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{Name: "p1"},
	}
	if restored := withRestoredTypeMeta(pod); restored != any(pod) {
		t.Error("an object that already carries its kind must be returned untouched")
	}

	value := map[string]any{"kind": "Domain"}
	if restored := withRestoredTypeMeta(value); !reflect.DeepEqual(restored, value) {
		t.Errorf("restored = %#v, want the non-Kubernetes value unchanged", restored)
	}
}

// flakyCreatorUserProvider succeeds on the first lookup and fails afterwards.
// The tenant scope is resolved once per request, so the failure lands on the
// second lookup that stamps the creator identity on a created object.
type flakyCreatorUserProvider struct {
	caller *user
	calls  int
}

func (p *flakyCreatorUserProvider) List(context.Context) ([]user, error) { return nil, nil }

func (p *flakyCreatorUserProvider) Get(_ context.Context, id string) (*user, error) {
	p.calls++
	if p.calls > 1 {
		return nil, errors.New("identity store unavailable")
	}
	if p.caller == nil || p.caller.ID != id {
		return nil, fmt.Errorf("user %q not found", id)
	}
	return p.caller, nil
}

func (p *flakyCreatorUserProvider) Authenticate(context.Context, string, string) (*user, error) {
	return p.caller, nil
}

// A created object cannot be stamped with an owner the server failed to look
// up. Falling back to the token subject would record a login identifier where
// ownership expects the stable user ID, so the create is refused instead.
func TestHandleKubeCreateRefusesUnresolvableCreatorIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := clientset.NewSimpleClientset()
	g := &Gateway{
		kubeClient: client,
		accessors:  registerAccessors(client),
		users: access.NewUserSystemProvider(&flakyCreatorUserProvider{
			caller: &user{ID: "user", Username: "alice", TenantIDs: []string{tenant.DefaultID}},
		}),
		tenants: tenant.StaticProvider{},
	}

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Set(authSubjectKey, "user")
	ctx.Request = httptest.NewRequest(http.MethodPost, "/jobs", strings.NewReader(`{
		"metadata":{"name":"job-a"},
		"spec":{"suspended":true,"tasks":[{"name":"worker"}]}
	}`))
	g.handleKubeCreate("jobs")(ctx)

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d (body %s)", recorder.Code, http.StatusInternalServerError, recorder.Body.String())
	}
	var response ErrorResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Code != CodeInternalError {
		t.Fatalf("code = %q, want %q", response.Code, CodeInternalError)
	}
	jobs, err := client.RlinfV1alpha1().Jobs().List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs.Items) != 0 {
		t.Fatalf("created %d Jobs despite an unresolvable creator identity", len(jobs.Items))
	}
}

// A Pod is stamped by the agent that derives it from a Task, so its ownership
// is never carried by the request. A patch must resolve the stored object and
// report another tenant's Pod as missing rather than forbidden.
func TestHandleKubePatchRefusesPodOwnedByAnotherTenant(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := clientset.NewSimpleClientset(&rlarkiov1alpha1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pod-a",
			Namespace: "agent",
			Labels:    map[string]string{tenant.IDLabel: "team-b"},
		},
	})
	g := &Gateway{
		kubeClient: client,
		accessors:  registerAccessors(client),
		users:      stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{"team-a"}}},
	}

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Params = gin.Params{{Key: "name", Value: "pod-a"}}
	ctx.Set(authSubjectKey, "user")
	ctx.Request = httptest.NewRequest(http.MethodPatch, "/pods/pod-a?namespace=agent",
		strings.NewReader(`{"metadata":{"annotations":{"rlark.io/created-by-username":"mallory"}}}`))
	g.handleKubePatch("pods")(ctx)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d (body %s)", recorder.Code, http.StatusNotFound, recorder.Body.String())
	}
	var response ErrorResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Code != CodeResourceNotFound {
		t.Fatalf("code = %q, want %q", response.Code, CodeResourceNotFound)
	}
	stored, err := client.RlinfV1alpha1().Pods("agent").Get(context.Background(), "pod-a", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := stored.Annotations["rlark.io/created-by-username"]; ok {
		t.Fatalf("annotations = %#v, want an object refused before the patch reached the store", stored.Annotations)
	}
}

// Ownership must survive an ordinary patch: a caller may edit the Pod, but the
// tenant label and both creator annotations keep their stored values.
func TestHandleKubePatchKeepsPodOwnershipIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := clientset.NewSimpleClientset(&rlarkiov1alpha1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pod-a",
			Namespace: "agent",
			Labels:    map[string]string{tenant.IDLabel: "team-a"},
			Annotations: map[string]string{
				tenant.CreatedByAnnotation:         "u-1",
				tenant.CreatedByUsernameAnnotation: "alice",
			},
		},
	})
	g := &Gateway{
		kubeClient: client,
		accessors:  registerAccessors(client),
		users:      stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{"team-a"}}},
	}

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Params = gin.Params{{Key: "name", Value: "pod-a"}}
	ctx.Set(authSubjectKey, "user")
	ctx.Request = httptest.NewRequest(http.MethodPatch, "/pods/pod-a?namespace=agent", strings.NewReader(`{
		"metadata":{
			"labels":{"rlark.io/tenant-id":"team-b"},
			"annotations":{"rlark.io/created-by":"u-2","rlark.io/created-by-username":"mallory","note":"kept"}
		}
	}`))
	g.handleKubePatch("pods")(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", recorder.Code, http.StatusOK, recorder.Body.String())
	}
	stored, err := client.RlinfV1alpha1().Pods("agent").Get(context.Background(), "pod-a", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := stored.Labels[tenant.IDLabel]; got != "team-a" {
		t.Errorf("tenant label = %q, want the stored %q", got, "team-a")
	}
	if got := stored.Annotations[tenant.CreatedByAnnotation]; got != "u-1" {
		t.Errorf("created-by = %q, want the stored %q", got, "u-1")
	}
	if got := stored.Annotations[tenant.CreatedByUsernameAnnotation]; got != "alice" {
		t.Errorf("created-by-username = %q, want the stored %q", got, "alice")
	}
	if got := stored.Annotations["note"]; got != "kept" {
		t.Errorf("note = %q, want the patched value to be applied", got)
	}
}

// TestParseTagSelectorsGroupsPairsByKey pins the grouping that turns the flat
// query parameter into the per-key value sets the matcher consumes.
func TestParseTagSelectorsGroupsPairsByKey(t *testing.T) {
	selectors := parseTagSelectors("env=prod,env=staging,team=infra,broken,=v,k=")
	if len(selectors) != 2 {
		t.Fatalf("selectors = %#v, want only the two well-formed keys", selectors)
	}
	if len(selectors["env"]) != 2 {
		t.Errorf("env values = %#v, want prod and staging", selectors["env"])
	}
	if _, ok := selectors["team"]["infra"]; !ok {
		t.Errorf("team values = %#v, want infra", selectors["team"])
	}
}

// TestJobMatchesTagSelectorsAndsKeysAndOrsValues pins the filter semantics the
// console surfaces in the tag filter popover: selecting several values of one
// key widens the result, while selecting several keys narrows it.
func TestJobMatchesTagSelectorsAndsKeysAndOrsValues(t *testing.T) {
	job := rlarkiov1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j1"},
		Spec: rlarkiov1alpha1.JobSpec{
			Tags: []rlarkiov1alpha1.JobTag{
				{Key: "env", Values: []string{"prod"}},
				{Key: "team", Values: []string{"infra", "platform"}},
			},
		},
	}

	for _, tc := range []struct {
		name  string
		raw   string
		match bool
	}{
		{"no selector keeps everything", "", true},
		{"single pair hits", "env=prod", true},
		{"unknown value misses", "env=dev", false},
		{"values of one key are ORed", "env=dev,env=prod", true},
		{"every value of one key may hit", "team=infra,team=platform", true},
		{"different keys are ANDed", "env=prod,team=infra", true},
		{"a missing key fails the whole selector", "env=prod,region=cn", false},
		{"a wrong value of one key fails the whole selector", "env=prod,team=qa", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := jobMatchesTagSelectors(job, parseTagSelectors(tc.raw)); got != tc.match {
				t.Errorf("jobMatchesTagSelectors(%q) = %t, want %t", tc.raw, got, tc.match)
			}
		})
	}
}

// placementJob builds a Job whose single task template selects the given Node
// labels, so validateJobPlacement can be driven directly.
func placementJob(selector map[string]string, podSpec *corev1.PodSpec) *rlarkiov1alpha1.Job {
	template := &rlarkiov1alpha1.JobTaskTemplate{
		Name: "actor",
		TaskSpec: rlarkiov1alpha1.TaskSpec{
			Placement: rlarkiov1alpha1.TaskPlacementSpec{NodeSelector: selector},
			Workload:  rlarkiov1alpha1.TaskWorkloadSpec{Kind: "rlinf.io/ray"},
		},
	}
	if podSpec != nil {
		template.Workload.Template = &corev1.PodTemplateSpec{Spec: *podSpec}
	}
	return &rlarkiov1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-a"},
		Spec:       rlarkiov1alpha1.JobSpec{Tasks: []rlarkiov1alpha1.JobTaskTemplate{*template}},
	}
}

func placementNode(name string, observedLabels map[string]string) *rlarkiov1alpha1.Node {
	return &rlarkiov1alpha1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "agent-a"},
		Status:     rlarkiov1alpha1.NodeStatus{ObservedNodeLabels: observedLabels},
	}
}

// A Node whose status.observedNodeLabels was never persisted (an outdated Node
// CRD silently prunes it) must be reported as a CRD/Agent problem rather than a
// selector mismatch, and the wording must follow the requested language.
func TestValidateJobPlacementReportsMissingObservedNodeLabels(t *testing.T) {
	client := clientset.NewSimpleClientset(placementNode("gpu-a", nil))
	g := &Gateway{kubeClient: client}
	job := placementJob(map[string]string{"kubernetes.io/hostname": "gpu-a"}, nil)

	cases := map[string]struct {
		lang string
		want string
	}{
		"chinese": {
			lang: languageChinese,
			want: `任务模板 "actor" 的节点选择无法判定：本租户有 1 个节点（gpu-a）未上报 status.observedNodeLabels，通常是 Node CRD 未升级或数据面 Agent 尚未上报；请执行 "rlarkadm upgrade" 升级 CRD 后重试`,
		},
		"english": {
			lang: languageEnglish,
			want: `placement of task template "actor" cannot be evaluated: 1 Nodes in this tenant (gpu-a) have not reported status.observedNodeLabels, which usually means the Node CRD is outdated or the Agent has not reported yet; run "rlarkadm upgrade" to upgrade the CRD and retry`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := g.validateJobPlacement(context.Background(), job, nil, tc.lang)
			if err == nil {
				t.Fatal("expected a placement error")
			}
			if err.Error() != tc.want {
				t.Fatalf("message = %q, want %q", err.Error(), tc.want)
			}
		})
	}
}

// Nodes that reported labels but do not satisfy the selector must be reported as
// a selector mismatch with the selector and candidate count, not as a missing
// field.
func TestValidateJobPlacementReportsSelectorMismatch(t *testing.T) {
	client := clientset.NewSimpleClientset(
		placementNode("gpu-a", map[string]string{"kubernetes.io/hostname": "gpu-a"}),
		placementNode("gpu-b", map[string]string{"kubernetes.io/hostname": "gpu-b"}),
	)
	g := &Gateway{kubeClient: client}
	job := placementJob(map[string]string{"kubernetes.io/hostname": "gpu-z"}, nil)

	err := g.validateJobPlacement(context.Background(), job, nil, languageChinese)
	if err == nil {
		t.Fatal("expected a placement error")
	}
	want := `任务模板 "actor" 的 nodeSelector {kubernetes.io/hostname=gpu-z} 未匹配到任何节点：本租户候选节点 2 个，匹配 0 个；请核对 nodeSelector 与节点标签`
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
}

// A Node that satisfies the selector but is rejected by native Pod constraints
// must say so, so an operator looks at resources/affinity rather than the CRD.
func TestValidateJobPlacementReportsNativePodConstraint(t *testing.T) {
	client := clientset.NewSimpleClientset(
		placementNode("gpu-a", map[string]string{"kubernetes.io/hostname": "gpu-a"}),
	)
	g := &Gateway{kubeClient: client}
	podSpec := &corev1.PodSpec{NodeSelector: map[string]string{"kubernetes.io/hostname": "gpu-b"}}
	job := placementJob(map[string]string{"kubernetes.io/hostname": "gpu-a"}, podSpec)

	err := g.validateJobPlacement(context.Background(), job, nil, languageEnglish)
	if err == nil {
		t.Fatal("expected a placement error")
	}
	want := `the nodeSelector {kubernetes.io/hostname=gpu-a} of task template "actor" matched 1 Nodes (gpu-a), but all were excluded by native Pod constraints (nodeName, host labels, resources, GPU, or affinity); check the Pod template resources and affinity`
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
}

// A tenant-local Node that reports labels and satisfies both the selector and
// the Pod constraints must pass without any error.
func TestValidateJobPlacementAcceptsMatchingNode(t *testing.T) {
	node := placementNode("gpu-a", map[string]string{"kubernetes.io/hostname": "gpu-a"})
	node.Status.Conditions = []metav1.Condition{{Type: rlarkiov1alpha1.ConditionTypeSchedulable, Status: metav1.ConditionTrue}}
	cluster := &rlarkiov1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster-a"},
		Spec:       rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent-a"},
		Status:     rlarkiov1alpha1.ClusterStatus{Phase: rlarkiov1alpha1.ClusterOnline},
	}
	client := clientset.NewSimpleClientset(node, cluster)
	g := &Gateway{kubeClient: client}
	job := placementJob(map[string]string{"kubernetes.io/hostname": "gpu-a"}, nil)

	if err := g.validateJobPlacement(context.Background(), job, nil, languageEnglish); err != nil {
		t.Fatalf("unexpected placement error: %v", err)
	}
}

// Nodes owned by another tenant must not be counted as candidates or as
// missing-field Nodes when classifying a zero-match failure.
func TestValidateJobPlacementIgnoresOtherTenantNodes(t *testing.T) {
	other := placementNode("gpu-a", nil)
	other.Labels = map[string]string{tenant.IDLabel: "team-b"}
	client := clientset.NewSimpleClientset(other)
	g := &Gateway{kubeClient: client}
	job := placementJob(map[string]string{"kubernetes.io/hostname": "gpu-a"}, nil)

	err := g.validateJobPlacement(context.Background(), job, nil, languageChinese)
	if err == nil {
		t.Fatal("expected a placement error")
	}
	want := `任务模板 "actor" 的 nodeSelector {kubernetes.io/hostname=gpu-a} 未匹配到任何节点：本租户候选节点 0 个，匹配 0 个；请核对 nodeSelector 与节点标签`
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
}

// Description keys resolve from administrator annotations, so a Node that never
// reported observedNodeLabels must still be judged normally: a miss is a real
// selector mismatch, not a CRD upgrade problem.
func TestValidateJobPlacementDescriptionSelectorDoesNotBlameCRD(t *testing.T) {
	node := placementNode("gpu-a", nil)
	node.Annotations = map[string]string{"rlark.io/city": "beijing"}
	client := clientset.NewSimpleClientset(node)
	g := &Gateway{kubeClient: client}
	job := placementJob(map[string]string{"rlark.io/city": "shenzhen"}, nil)

	err := g.validateJobPlacement(context.Background(), job, nil, languageChinese)
	if err == nil {
		t.Fatal("expected a placement error")
	}
	want := `任务模板 "actor" 的 nodeSelector {rlark.io/city=shenzhen} 未匹配到任何节点：本租户候选节点 1 个，匹配 0 个；请核对 nodeSelector 与节点标签`
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
	if strings.Contains(err.Error(), "rlarkadm upgrade") {
		t.Fatalf("message %q must not blame the CRD for a description-key mismatch", err.Error())
	}
}

// A description selector satisfied only by an annotation must place without an
// error even though the Node reports no observedNodeLabels.
func TestValidateJobPlacementDescriptionSelectorMatchesAnnotation(t *testing.T) {
	node := placementNode("gpu-a", nil)
	node.Annotations = map[string]string{"rlark.io/city": "beijing"}
	node.Status.Conditions = []metav1.Condition{{Type: rlarkiov1alpha1.ConditionTypeSchedulable, Status: metav1.ConditionTrue}}
	cluster := &rlarkiov1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster-a"},
		Spec:       rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent-a"},
		Status:     rlarkiov1alpha1.ClusterStatus{Phase: rlarkiov1alpha1.ClusterOnline},
	}
	client := clientset.NewSimpleClientset(node, cluster)
	g := &Gateway{kubeClient: client}
	job := placementJob(map[string]string{"rlark.io/city": "beijing"}, nil)

	if err := g.validateJobPlacement(context.Background(), job, nil, languageEnglish); err != nil {
		t.Fatalf("unexpected placement error: %v", err)
	}
}

func TestGatewayDomainIdentityLifecycle(t *testing.T) {
	const prefix = "/api/v1/rlinf.io/v1alpha1"
	k := clientset.NewSimpleClientset(&rlarkiov1alpha1.Domain{
		ObjectMeta: metav1.ObjectMeta{Name: "default", UID: "reserved"},
		Spec:       rlarkiov1alpha1.DomainSpec{ID: "default"},
	})
	g := &Gateway{
		kubeClient: k, accessors: registerAccessors(k), tenants: tenant.StaticProvider{},
		users: stubUserProvider{caller: &user{ID: "u-admin", Username: "admin"}},
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(authRoleKey, roleAdmin)
		c.Set(authSubjectKey, "u-admin")
		c.Next()
	})
	router.POST(prefix+"/domains", g.handleKubeCreate("domains"))
	router.PATCH(prefix+"/domains/:name", g.handleKubePatch("domains"))
	router.DELETE(prefix+"/domains/:name", g.handleKubeDelete("domains"))
	router.POST(prefix+"/jobs", g.handleKubeCreate("jobs"))
	request := func(method, path, data string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, prefix+path, strings.NewReader(data)))
		if w.Code != want {
			t.Fatalf("%s %s returned %d: %s", method, path, w.Code, w.Body.String())
		}
		return w
	}

	resp := request("POST", "/domains", `{"metadata":{"name":"Robot lab"},"spec":{"cidr":"10.245.0.0/24"}}`, 201)
	var d rlarkiov1alpha1.Domain
	if err := json.Unmarshal(resp.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.Name != d.Spec.ID || !regexp.MustCompile("^dm-[0-9a-f]{16}$").MatchString(d.Name) ||
		d.Annotations["rlark.io/display-name"] != "Robot lab" || d.Annotations[tenant.CreatedByAnnotation] != "u-admin" {
		t.Fatalf("unexpected Domain identity: name=%q metadata=%v", d.Name, d.Annotations)
	}
	request("PATCH", "/domains/"+d.Name, `{"metadata":{"annotations":{"rlark.io/display-name":"Field lab"}}}`, 200)
	storedDomain, err := k.RlinfV1alpha1().Domains().Get(t.Context(), d.Name, metav1.GetOptions{})
	if err != nil || storedDomain.Spec.ID != d.Name || storedDomain.Annotations["rlark.io/display-name"] != "Field lab" {
		t.Fatalf("display name update: %v, %v", storedDomain, err)
	}
	for _, legacy := range []string{"", "stale-display-name"} {
		resp = request("POST", "/jobs", fmt.Sprintf(`{"metadata":{"name":"Job"},"spec":{"suspended":true,"domainId":%q,"domain":%q}}`, d.Name, legacy), 201)
		var job rlarkiov1alpha1.Job
		if err := json.Unmarshal(resp.Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
		stored, err := k.RlinfV1alpha1().Jobs().Get(t.Context(), job.Name, metav1.GetOptions{})
		if err != nil || stored.Spec.DomainID != d.Name || stored.Spec.Domain != d.Name {
			t.Fatalf("stored Job network: %v, %v", stored, err)
		}
		if legacy != "" && resp.Header().Get("Warning") == "" {
			t.Fatal("conflicting legacy reference received no warning")
		}
	}
	request("POST", "/jobs", `{"metadata":{"name":"Job"},"spec":{"suspended":true,"domainId":"dm-0000000000000000"}}`, 400)
	resp = request("DELETE", "/domains/default", "", 409)
	if !strings.Contains(resp.Body.String(), "reserved") {
		t.Fatalf("missing deletion reason: %s", resp.Body.String())
	}
	global, err := k.RlinfV1alpha1().Domains().Get(t.Context(), "default", metav1.GetOptions{})
	if err != nil || global.UID != "reserved" || global.DeletionTimestamp != nil {
		t.Fatalf("reserved Domain changed: %v, %v", global, err)
	}
}
