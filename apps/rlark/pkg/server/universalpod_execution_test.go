package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/node"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/node/docker"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodeplacement"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestUniversalPodSessionScopeAndPublication(t *testing.T) {
	now := time.Now()
	token := strings.Repeat("a", 64)
	digest := nodeSessionDigest(token)
	controller := true
	cluster := &api.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "rlark-lab", UID: "cluster"}, Spec: api.ClusterSpec{AgentNamespace: "rlark-lab", ManagementMode: api.ClusterManagementModeNodeOnly}}
	tenant.SetIdentity(cluster, tenant.DefaultID, "", "")
	n := &api.Node{ObjectMeta: metav1.ObjectMeta{Name: nodeServiceName("machine"), Namespace: "rlark-lab", UID: "node", Generation: 1, OwnerReferences: []metav1.OwnerReference{{APIVersion: api.GroupVersion.String(), Kind: "Cluster", Name: cluster.Name, UID: cluster.UID}}}, Spec: api.NodeSpec{Identity: api.NodeIdentity{ID: "machine", Tenant: tenant.DefaultID}, Runtime: api.NodeRuntimeReference{Type: api.AgentTypeDocker}}, Status: api.NodeStatus{NodeServiceSessionID: digest, AgentService: &api.NodeAgentService{ExecutionSupported: true, ExecutionReason: "UniversalPodDockerPreview", SessionID: digest, ReceivedAt: metav1.NewTime(now)}}}
	tenant.SetIdentity(n, tenant.DefaultID, "", "")
	p := &api.UniversalPod{ObjectMeta: metav1.ObjectMeta{Name: "unit", Namespace: n.Namespace, UID: "pod", Generation: 1, ResourceVersion: "1", OwnerReferences: []metav1.OwnerReference{{APIVersion: api.GroupVersion.String(), Kind: "Task", Name: "task", UID: "task", Controller: &controller}}}, Spec: api.UniversalPodSpec{Task: api.UniversalPodTaskReference{Namespace: n.Namespace, Name: "task", UID: "task", Generation: 1}, Unit: "replica-0", Node: api.UniversalPodNodeReference{TenantID: tenant.DefaultID, ClusterID: "lab", ClusterUID: "cluster", NodeID: "machine", NodeUID: "node"}, Runtime: api.UniversalPodRuntimeReference{ID: "control-plane/Docker", Kind: "Docker", Workload: "rlinf.io/universal-pod", Version: "v1"}, Execution: api.UniversalPodExecution{ID: "run", Version: 1}}}
	tenant.SetIdentity(p, tenant.DefaultID, "", "")
	duration := nodeSessionDuration
	lease := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: "node-heartbeat-" + n.Name, Namespace: n.Namespace, OwnerReferences: []metav1.OwnerReference{{APIVersion: api.GroupVersion.String(), Kind: "Node", Name: n.Name, UID: n.UID}}}, Spec: coordinationv1.LeaseSpec{HolderIdentity: &digest, RenewTime: &metav1.MicroTime{Time: now}, LeaseDurationSeconds: &duration}}
	n.ResourceVersion = "1" // Node observation publication tests the API-server CAS field.
	management := clientset.NewSimpleClientset(cluster, n, p)
	s := &Server{rlarkClient: management, kubeClient: fake.NewSimpleClientset(lease, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: n.Namespace}}), nodeServiceNow: func() time.Time { return now }}
	request := func(session string, body any, handler gin.HandlerFunc) *httptest.ResponseRecorder {
		refreshNodeScopeTestCache(t, s)
		data, err := json.Marshal(body)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/agent/node/universalpods/unit", bytes.NewReader(data))
		c.Request.Header.Set(apis.NodeSessionHeader, session)
		c.Params = gin.Params{{Key: "name", Value: "unit"}}
		c.Set(ContextKeyCertMeta, map[string]string{apis.MetaCertRole: apis.NodeServiceRole, apis.MetaAgentID: "lab", apis.MetaNodeID: "machine", apis.MetaNodeRuntime: "Docker", apis.MetaNodeTenantID: tenant.DefaultID})
		handler(c)
		c.Writer.WriteHeaderNow()
		return w
	}
	require.Equal(t, http.StatusUnauthorized, request(strings.Repeat("b", 64), nil, s.handleUniversalPodTargets).Code)
	w := request(token, nil, s.handleUniversalPodTargets)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var targets apis.UniversalPodTargets
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &targets))
	require.Len(t, targets.Items, 1)
	w = request(token, nil, func(c *gin.Context) {
		c.Request.URL.RawQuery = "view=references"
		s.handleUniversalPodTargets(c)
	})
	var refs apis.UniversalPodTargets
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &refs))
	require.Len(t, refs.Items, 1)
	require.Equal(t, p.UID, refs.Items[0].UID)
	require.Equal(t, p.Name, refs.Items[0].Name)
	require.Empty(t, refs.Items[0].Spec.Execution.ID)
	if endpoint := os.Getenv("RLARK_TEST_DOCKER_ENDPOINT"); endpoint != "" {
		image := os.Getenv("RLARK_TEST_DOCKER_IMAGE")
		require.NotEmpty(t, image)
		p.Spec.Template.Spec = corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{Name: "main", Image: image, Command: []string{"/bin/sh", "-c"}, Args: []string{"sleep 30"}}}}
		p.Spec.Execution.ID = "server-" + time.Now().Format("20060102150405.000000000")
		_, err := management.RlinfV1alpha1().UniversalPods(p.Namespace).Update(context.Background(), p, metav1.UpdateOptions{})
		require.NoError(t, err)
		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Set(ContextKeyCertMeta, map[string]string{apis.MetaCertRole: apis.NodeServiceRole, apis.MetaAgentID: "lab", apis.MetaNodeID: "machine", apis.MetaNodeRuntime: "Docker", apis.MetaNodeTenantID: tenant.DefaultID})
		})
		router.GET("/universalpods", s.handleUniversalPodTargets)
		router.GET("/universalpods/:name", s.handleUniversalPodTarget)
		router.PUT("/universalpods/:name/observation", s.handleUniversalPodObservation)
		httpServer := httptest.NewServer(router)
		defer httpServer.Close()
		access := serverExecutionAccess{url: httpServer.URL, session: token, client: httpServer.Client()}
		engine, err := docker.NewClient(endpoint)
		require.NoError(t, err)
		defer engine.Close()
		driver := &docker.Driver{Engine: engine, OwnerToken: p.Spec.Execution.ID}
		cleanupPod := p.DeepCopy()
		defer func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cleanupPod.Spec.Execution.Stopped = true
			_, cleanupErr := driver.Reconcile(cleanupCtx, cleanupPod)
			require.NoError(t, cleanupErr)
		}()
		runner := node.Runner{Access: access, Driver: driver, Node: p.Spec.Node}
		require.NoError(t, runner.Reconcile(context.Background()))
		observed, err := access.Get(context.Background(), p.Name)
		require.NoError(t, err)
		require.Equal(t, api.PodPhaseRunning, observed.Status.Observation.Phase)
		require.Len(t, observed.Status.Observation.Members, 1)
		observed.Spec.Execution.Stopped = true
		observed.Spec.Execution.Version++
		observed.Generation++
		_, err = management.RlinfV1alpha1().UniversalPods(p.Namespace).Update(context.Background(), observed, metav1.UpdateOptions{})
		require.NoError(t, err)
		require.NoError(t, runner.Reconcile(context.Background()))
		observed, err = access.Get(context.Background(), p.Name)
		require.NoError(t, err)
		require.True(t, observed.Status.Observation.Absent)
		// Restore the fixture for independent publication fencing assertions.
		p.Status.Observation = nil
		p.Spec.Execution.ID = "run"
		p.Spec.Execution.Stopped = false
		_, err = management.RlinfV1alpha1().UniversalPods(p.Namespace).Update(context.Background(), p, metav1.UpdateOptions{})
		require.NoError(t, err)
	}
	o := api.UniversalPodObservation{ObjectUID: "pod", ExecutionID: "run", Version: 1, ObservedGeneration: 1, Phase: api.PodPhaseRunning}
	w = request(token, o, s.handleUniversalPodObservation)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	current, err := management.RlinfV1alpha1().UniversalPods(p.Namespace).Get(context.Background(), p.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, now, current.Status.Observation.ReceivedAt.Time)
	o.Version = 2
	require.Equal(t, http.StatusConflict, request(token, o, s.handleUniversalPodObservation).Code)
	current.Spec.Node.NodeUID = "foreign"
	_, err = management.RlinfV1alpha1().UniversalPods(p.Namespace).Update(context.Background(), current, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, request(token, nil, s.handleUniversalPodTarget).Code)
	eligible := func() error {
		currentNode, err := management.RlinfV1alpha1().Nodes(n.Namespace).Get(t.Context(), n.Name, metav1.GetOptions{})
		require.NoError(t, err)
		return nodeplacement.UniversalPodEligible(currentNode, cluster, now)
	}
	require.NoError(t, eligible())
	require.Equal(t, http.StatusNoContent, request(token, nil, s.handleNodeSessionEnd).Code)
	now = now.Add(5 * time.Second)
	require.Equal(t, http.StatusUnauthorized, request(token, nil, s.handleUniversalPodTargets).Code)
	require.Error(t, eligible())
	next := strings.Repeat("b", 64)
	require.Equal(t, http.StatusOK, request("", apis.NodeSessionRequest{InstanceID: next}, s.handleNodeSession).Code)
	require.Error(t, eligible())
	report := apis.NodeObservation{UID: string(n.UID), Generation: n.Generation, Sequence: 1, Service: *n.Status.AgentService, Backend: api.NodeBackendObservation{Type: api.AgentTypeDocker, State: "Available"}}
	require.Equal(t, http.StatusNoContent, request(next, report, s.handleNodeObservation).Code)
	require.Equal(t, http.StatusUnauthorized, request(token, nil, s.handleNodeSessionEnd).Code)
	require.NoError(t, eligible())
}

type serverExecutionAccess struct {
	url, session string
	client       *http.Client
}

func (a serverExecutionAccess) request(ctx context.Context, method, path string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, a.url+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set(apis.NodeSessionHeader, a.session)
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("node execution HTTP %d", resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}
func (a serverExecutionAccess) List(ctx context.Context) ([]api.UniversalPod, error) {
	var out apis.UniversalPodTargets
	err := a.request(ctx, http.MethodGet, "/universalpods", nil, &out)
	return out.Items, err
}
func (a serverExecutionAccess) Get(ctx context.Context, name string) (*api.UniversalPod, error) {
	var out api.UniversalPod
	err := a.request(ctx, http.MethodGet, "/universalpods/"+name, nil, &out)
	return &out, err
}
func (a serverExecutionAccess) Publish(ctx context.Context, name string, o api.UniversalPodObservation) error {
	return a.request(ctx, http.MethodPut, "/universalpods/"+name+"/observation", o, nil)
}
