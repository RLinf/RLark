package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	gocache "github.com/patrickmn/go-cache"
	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	"github.com/rlinf/rlark/api/kubeclients/informers/externalversions"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	rlarkenvtest "github.com/rlinf/rlark/apps/rlark/pkg/testutil/envtest"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
)

// This is transport/API acceptance, not deployed Agent/UI acceptance. In
// particular the API server, mTLS and resource-version CAS are real, not fakes.
func TestNodeServiceMultiServerAgainstAPIServer(t *testing.T) {
	cfg := rlarkenvtest.Start(t)
	ctx := context.Background()
	management, err := clientset.NewForConfig(cfg)
	require.NoError(t, err)
	kube, err := kubernetes.NewForConfig(cfg)
	require.NoError(t, err)
	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	pool := x509.NewCertPool()
	pool.AddCert(ca.Cert)
	var servers [2]*Server
	var endpoints [2]*httptest.Server
	for index := range servers {
		s := &Server{rlarkClient: management, kubeClient: kube, rcCache: gocache.New(time.Minute, time.Minute)}
		factory := externalversions.NewSharedInformerFactory(management, 0)
		s.clusterInformer = factory.Rlinf().V1alpha1().Clusters().Informer()
		require.NoError(t, s.clusterInformer.AddIndexers(cache.Indexers{clusterAgentNamespaceIndex: clusterAgentNamespaceKeys}))
		informerCtx, stop := context.WithCancel(ctx)
		t.Cleanup(stop)
		factory.Start(informerCtx.Done())
		require.True(t, cache.WaitForCacheSync(informerCtx.Done(), s.clusterInformer.HasSynced))
		router := gin.New()
		s.registerHTTPSHandlers(router)
		ts := httptest.NewUnstartedServer(router)
		ts.TLS = &tls.Config{ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS12}
		ts.StartTLS()
		t.Cleanup(ts.Close)
		servers[index], endpoints[index] = s, ts
	}
	credential := func(nodeID, kind string) (*cert.Data, [2]*http.Client) {
		_, meta, err := servers[0].certificateIdentity(security.CertificateIssue{Profile: apis.NodeServiceRole, Node: &security.NodeCertificate{ClusterID: "lab", NodeID: nodeID, Runtime: kind}})
		require.NoError(t, err)
		leaf, err := cert.Sign(ca, "x509", meta)
		require.NoError(t, err)
		pair, err := tls.X509KeyPair(leaf.CertPEM, leaf.KeyPEM)
		require.NoError(t, err)
		var clients [2]*http.Client
		for index, endpoint := range endpoints {
			transport := endpoint.Client().Transport.(*http.Transport).Clone()
			transport.TLSClientConfig = transport.TLSClientConfig.Clone()
			transport.TLSClientConfig.Certificates = []tls.Certificate{pair}
			t.Cleanup(transport.CloseIdleConnections)
			clients[index] = &http.Client{Transport: transport, Timeout: 5 * time.Second}
		}
		return leaf, clients
	}
	leafA, clientsA := credential("machine-a", "Raw")
	_, clientsB := credential("machine-b", "Raw")
	call := func(client *http.Client, endpoint *httptest.Server, method, route, token string, body any) (int, []byte, error) {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		req, err := http.NewRequestWithContext(ctx, method, endpoint.URL+route, bytes.NewReader(data))
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set(apis.NodeSessionHeader, token)
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		data, err = io.ReadAll(resp.Body)
		return resp.StatusCode, data, err
	}
	postSession := func(client *http.Client, endpoint *httptest.Server, token string) (int, []byte, error) {
		return call(client, endpoint, http.MethodPost, apis.NodeServicePath+"/session", "", apis.NodeSessionRequest{InstanceID: token})
	}
	t.Run("legacy-missing-mode-denies-service-registration", func(t *testing.T) {
		legacy, err := management.RlinfV1alpha1().Clusters().Create(ctx, &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "rlark-lab"}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "rlark-lab"}}, metav1.CreateOptions{})
		require.NoError(t, err)
		require.Equal(t, v1alpha1.ClusterManagementModeClusterAgent, legacy.Spec.ManagementMode, "CRD default preserves the old Kubernetes contract")
		code, data, err := postSession(clientsA[0], endpoints[0], strings.Repeat("e", 64))
		require.NoError(t, err)
		require.Equal(t, http.StatusForbidden, code, string(data))
		nodes, err := management.RlinfV1alpha1().Nodes("rlark-lab").List(ctx, metav1.ListOptions{})
		require.NoError(t, err)
		require.Empty(t, nodes.Items)
		require.NoError(t, management.RlinfV1alpha1().Clusters().Delete(ctx, legacy.Name, metav1.DeleteOptions{}))
	})
	tokens := [2]string{strings.Repeat("a", 64), strings.Repeat("b", 64)}
	var codes [2]int
	var bodies [2][]byte
	var errors [2]error
	var group sync.WaitGroup
	start := make(chan struct{})
	for index := range endpoints {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			<-start
			codes[index], bodies[index], errors[index] = postSession(clientsA[index], endpoints[index], tokens[index])
		}(index)
	}
	close(start)
	group.Wait()
	for _, err := range errors {
		require.NoError(t, err)
	}
	winner := 0
	if codes[1] == http.StatusOK {
		winner = 1
	}
	require.Equal(t, http.StatusOK, codes[winner], string(bodies[winner]))
	require.Equal(t, http.StatusConflict, codes[1-winner], string(bodies[1-winner]))
	var registered apis.NodeSessionResponse
	require.NoError(t, json.Unmarshal(bodies[winner], &registered))
	require.NotEmpty(t, registered.Desired.UID)
	// Retrying a lost registration response must not create another Node/session.
	code, _, err := postSession(clientsA[1-winner], endpoints[1-winner], tokens[winner])
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code)
	code, _, err = postSession(clientsB[0], endpoints[0], strings.Repeat("c", 64))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code)
	nodes, err := management.RlinfV1alpha1().Nodes("rlark-lab").List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, nodes.Items, 2)
	for index := range nodes.Items {
		require.Equal(t, tenant.DefaultID, tenant.IDOf(&nodes.Items[index]))
	}
	t.Run("kubernetes-agent-http-access-denied-on-node-only", func(t *testing.T) {
		_, meta, err := servers[0].certificateIdentity(security.CertificateIssue{Profile: "agent", Agent: &security.AgentCertificate{ClusterID: "lab"}})
		require.NoError(t, err)
		leaf, err := cert.Sign(ca, "x509", meta)
		require.NoError(t, err)
		pair, err := tls.X509KeyPair(leaf.CertPEM, leaf.KeyPEM)
		require.NoError(t, err)
		transport := endpoints[0].Client().Transport.(*http.Transport).Clone()
		transport.TLSClientConfig = transport.TLSClientConfig.Clone()
		transport.TLSClientConfig.Certificates = []tls.Certificate{pair}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
		for _, path := range []string{"/api/connect", "/api/kubernetes/apis/rlinf.io/v1alpha1/namespaces/rlark-lab/nodes"} {
			code, data, err := call(client, endpoints[0], http.MethodGet, path, "", nil)
			require.NoError(t, err)
			require.Equal(t, http.StatusForbidden, code, string(data))
			require.Contains(t, string(data), "ClusterManagementModeMismatch")
		}
	})
	// Certificate identity, not a valid token for another node, determines scope.
	code, _, err = call(clientsB[0], endpoints[0], http.MethodGet, apis.NodeServicePath+"/desired", tokens[winner], nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, code)
	for _, route := range []string{"/api/kubernetes/api/v1/secrets", "/api/connect", "/api/core/v1/certificates/issue", "/api/proxy/default/anything"} {
		method := http.MethodGet
		if route == "/api/core/v1/certificates/issue" {
			method = http.MethodPost
		}
		code, _, err = call(clientsA[0], endpoints[0], method, route, "", nil)
		require.NoError(t, err)
		require.Equal(t, http.StatusForbidden, code, route)
	}
	node, err := management.RlinfV1alpha1().Nodes("rlark-lab").Get(ctx, registered.Desired.Name, metav1.GetOptions{})
	require.NoError(t, err)
	node.Spec.NodeLabels = map[string]string{"team": "a"}
	node.Spec.NodeAnnotations = map[string]string{"example.com/note": "structured\ntext"}
	if node.Annotations == nil {
		node.Annotations = map[string]string{}
	}
	node.Annotations["example.com/note"] = "management-only"
	node, err = management.RlinfV1alpha1().Nodes(node.Namespace).Update(ctx, node, metav1.UpdateOptions{})
	require.NoError(t, err)
	revision := v1alpha1.NodeLabelsRevision(node.Spec.NodeLabels)
	report := apis.NodeObservation{UID: string(node.UID), Generation: node.Generation, Sequence: 1, Service: v1alpha1.NodeAgentService{Healthy: true, Reason: "ManagementServiceRunning", ExecutionReason: "ExecutionProviderNotConfigured"}, Backend: v1alpha1.NodeBackendObservation{Type: v1alpha1.AgentTypeRaw, State: "NotConfigured", Reason: "BackendNotConfigured"}, Labels: map[string]string{"team": "a"}, LabelsStatus: &v1alpha1.NodeLabelsStatus{ObservedGeneration: node.Generation, DesiredRevision: revision, AppliedRevision: revision, State: v1alpha1.NodeLabelsApplied, Reason: "LabelsApplied", ObservedAt: metav1.Now()}}
	annotationRevision := v1alpha1.NodeAnnotationsRevision(node.Spec.NodeAnnotations)
	report.Annotations = map[string]string{"example.com/note": "structured\ntext"}
	report.AnnotationsStatus = &v1alpha1.NodeAnnotationsStatus{ObservedGeneration: node.Generation, DesiredRevision: annotationRevision, AppliedRevision: annotationRevision, State: v1alpha1.NodeAnnotationsApplied, Reason: "AnnotationsApplied", ObservedAt: metav1.Now()}
	// Real admission/mTLS must reject stale or fabricated annotation success.
	for _, mutate := range []func(*apis.NodeObservation){
		func(r *apis.NodeObservation) { r.AnnotationsStatus.ObservedGeneration-- },
		func(r *apis.NodeObservation) { r.AnnotationsStatus.DesiredRevision = "stale" },
		func(r *apis.NodeObservation) { r.AnnotationsStatus.State = "Invented" },
		func(r *apis.NodeObservation) { r.Annotations = map[string]string{"example.com/note": "fabricated"} },
		func(r *apis.NodeObservation) { r.Annotations = map[string]string{"rlark.io/city": "forged"} },
	} {
		invalid := report
		statusCopy := *report.AnnotationsStatus
		invalid.AnnotationsStatus = &statusCopy
		mutate(&invalid)
		code, data, err := call(clientsA[winner], endpoints[winner], http.MethodPut, apis.NodeServicePath+"/observation", tokens[winner], invalid)
		require.NoError(t, err)
		require.Equal(t, http.StatusBadRequest, code, string(data))
	}
	code, data, err := call(clientsA[winner], endpoints[winner], http.MethodPut, apis.NodeServicePath+"/observation", tokens[winner], report)
	require.NoError(t, err)
	require.Equal(t, http.StatusNoContent, code, string(data))
	node, err = management.RlinfV1alpha1().Nodes(node.Namespace).Get(ctx, node.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, "a", node.Status.ObservedNodeLabels["team"])
	require.Equal(t, "structured\ntext", node.Status.ObservedNodeAnnotations["example.com/note"])
	require.Equal(t, "management-only", node.Annotations["example.com/note"])
	require.Equal(t, annotationRevision, node.Status.NodeAnnotationsStatus.AppliedRevision)
	node.Spec.NodeLabels = nil
	node.Spec.NodeAnnotations = nil
	node, err = management.RlinfV1alpha1().Nodes(node.Namespace).Update(ctx, node, metav1.UpdateOptions{})
	require.NoError(t, err)
	report.Sequence++
	report.Generation = node.Generation
	report.Labels = map[string]string{}
	report.LabelsStatus.ObservedGeneration = node.Generation
	report.LabelsStatus.DesiredRevision = v1alpha1.NodeLabelsRevision(nil)
	report.LabelsStatus.AppliedRevision = report.LabelsStatus.DesiredRevision
	report.Annotations = map[string]string{}
	report.AnnotationsStatus.ObservedGeneration = node.Generation
	report.AnnotationsStatus.DesiredRevision = v1alpha1.NodeAnnotationsRevision(nil)
	report.AnnotationsStatus.AppliedRevision = report.AnnotationsStatus.DesiredRevision
	code, data, err = call(clientsA[winner], endpoints[winner], http.MethodPut, apis.NodeServicePath+"/observation", tokens[winner], report)
	require.NoError(t, err)
	require.Equal(t, http.StatusNoContent, code, string(data))
	node, err = management.RlinfV1alpha1().Nodes(node.Namespace).Get(ctx, node.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.Empty(t, node.Status.ObservedNodeLabels, "merge patch must remove old observation keys")
	require.Empty(t, node.Spec.NodeLabels, "observations must not mutate Spec")
	require.Empty(t, node.Status.ObservedNodeAnnotations, "empty observation must replace old keys")
	require.Empty(t, node.Spec.NodeAnnotations, "observations must not mutate annotation intent")
	require.Equal(t, "management-only", node.Annotations["example.com/note"])
	// Structural admission accepts identity/runtime intent. Authenticated service
	// access still checks it against the credential rather than trusting Spec.
	changed := node.DeepCopy()
	changed.Spec.Identity.ID = "other"
	for _, mutate := range []func(*v1alpha1.Node){
		func(n *v1alpha1.Node) { n.Spec.Identity.ID = "other" },
		func(n *v1alpha1.Node) { n.Spec.Runtime.Type = v1alpha1.AgentTypeDocker },
	} {
		changed = node.DeepCopy()
		mutate(changed)
		changed, err = management.RlinfV1alpha1().Nodes(node.Namespace).Update(ctx, changed, metav1.UpdateOptions{})
		require.NoError(t, err)
		for index := range endpoints {
			code, data, err := call(clientsA[index], endpoints[index], http.MethodGet, apis.NodeServicePath+"/desired", tokens[winner], nil)
			require.NoError(t, err)
			require.Equal(t, http.StatusForbidden, code, string(data))
		}
		node.ResourceVersion = changed.ResourceVersion
		node, err = management.RlinfV1alpha1().Nodes(node.Namespace).Update(ctx, node, metav1.UpdateOptions{})
		require.NoError(t, err)
	}
	changed = node.DeepCopy()
	changed.Spec.Operations = []v1alpha1.NodeOperationRequest{{ID: "unsupported-drain", Type: v1alpha1.NodeOperationDrain}}
	changed, err = management.RlinfV1alpha1().Nodes(node.Namespace).Update(ctx, changed, metav1.UpdateOptions{})
	require.NoError(t, err, "structural admission does not enforce runtime operation policy")
	node.ResourceVersion = changed.ResourceVersion
	node, err = management.RlinfV1alpha1().Nodes(node.Namespace).Update(ctx, node, metav1.UpdateOptions{})
	require.NoError(t, err)
	// ResourceVersion fencing blocks an old lease writer after takeover.
	leases := kube.CoordinationV1().Leases(node.Namespace)
	lease, err := leases.Get(ctx, "node-heartbeat-"+node.Name, metav1.GetOptions{})
	require.NoError(t, err)
	old := lease.DeepCopy()
	stamp := metav1.NewMicroTime(time.Now().Add(-2 * time.Minute))
	lease.Spec.RenewTime = &stamp
	_, err = leases.Update(ctx, lease, metav1.UpdateOptions{})
	require.NoError(t, err)
	newToken := strings.Repeat("d", 64)
	code, _, err = postSession(clientsA[1-winner], endpoints[1-winner], newToken)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code)
	_, err = leases.Update(ctx, old, metav1.UpdateOptions{})
	require.True(t, apierrors.IsConflict(err), "stale Lease update: %v", err)
	// A publication prepared before takeover must also fail at the real API
	// write boundary, even if its HTTP authorization ran before takeover.
	stalePublication, err := json.Marshal([]map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": node.UID},
		{"op": "test", "path": "/metadata/resourceVersion", "value": node.ResourceVersion},
		{"op": "test", "path": "/status/nodeServiceSessionID", "value": node.Status.NodeServiceSessionID},
		{"op": "add", "path": "/status/observedNodeLabels", "value": map[string]string{"stale": "publication"}},
	})
	require.NoError(t, err)
	_, err = management.RlinfV1alpha1().Nodes(node.Namespace).Patch(ctx, node.Name, types.JSONPatchType, stalePublication, metav1.PatchOptions{}, "status")
	require.Error(t, err, "late Node publication must fail its CAS tests")
	current, err := management.RlinfV1alpha1().Nodes(node.Namespace).Get(ctx, node.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.NotEqual(t, node.Status.NodeServiceSessionID, current.Status.NodeServiceSessionID)
	require.Empty(t, current.Status.ObservedNodeLabels)
	code, _, err = call(clientsA[winner], endpoints[winner], http.MethodDelete, apis.NodeServicePath+"/session", tokens[winner], nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, code)
	code, _, err = call(clientsA[winner], endpoints[winner], http.MethodPut, apis.NodeServicePath+"/observation", tokens[winner], report)
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, code)
	// Revoked credentials cannot renew even over an existing TLS connection.
	key := fmt.Sprintf("x509:%s:%x", leafA.Cert.SerialNumber.String(), leafA.Cert.SubjectKeyId)
	for _, s := range servers {
		s.rcCache.Set(key, true, gocache.DefaultExpiration)
	}
	code, _, err = call(clientsA[0], endpoints[0], http.MethodPost, apis.NodeServicePath+"/heartbeat", newToken, nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, code)
	t.Run("ActualAgentProcesses", func(t *testing.T) {
		binary := os.Getenv("RLARK_AGENT_TEST_BINARY")
		if binary == "" {
			t.Skip("set RLARK_AGENT_TEST_BINARY to a built cmd/agent binary for process acceptance")
		}
		for _, kind := range []string{"Raw", "Docker"} {
			t.Run(kind, func(t *testing.T) {
				var err error
				id := "process-" + strings.ToLower(kind)
				leaf, _ := credential(id, kind)
				dir := t.TempDir()
				certPath, keyPath, caPath := filepath.Join(dir, "node.crt"), filepath.Join(dir, "node.key"), filepath.Join(dir, "ca.crt")
				require.NoError(t, os.WriteFile(certPath, leaf.CertPEM, 0600))
				require.NoError(t, os.WriteFile(keyPath, leaf.KeyPEM, 0600))
				require.NoError(t, os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: endpoints[0].Certificate().Raw}), 0600))
				stateDir := filepath.Join(dir, "state")
				startProcess := func() func() {
					command := exec.Command(binary, "--mode=node", "--agent-type="+strings.ToLower(kind), "--server-address="+endpoints[0].URL, "--client-cert="+certPath, "--client-key="+keyPath, "--ca-cert="+caPath, "--node-state-dir="+stateDir, "--metrics-bind-address=0")
					logFile, err := os.CreateTemp(dir, "agent-log-")
					require.NoError(t, err)
					command.Stdout, command.Stderr = logFile, logFile
					// Graceful stop is part of the acceptance contract, not SIGKILL.
					command.WaitDelay = 10 * time.Second
					require.NoError(t, command.Start())
					done := make(chan error, 1)
					go func() { done <- command.Wait() }()
					var once sync.Once
					stop := func() {
						once.Do(func() {
							_ = command.Process.Signal(os.Interrupt)
							var waitErr error
							select {
							case waitErr = <-done:
							case <-time.After(10 * time.Second):
								_ = command.Process.Kill()
								waitErr = <-done
							}
							_ = logFile.Close()
							logs, _ := os.ReadFile(logFile.Name())
							require.NoError(t, waitErr, string(logs))
						})
					}
					t.Cleanup(stop)
					return stop
				}
				stop := startProcess()
				name := nodeServiceName(id)
				var observed *v1alpha1.Node
				require.Eventually(t, func() bool {
					observed, err = management.RlinfV1alpha1().Nodes("rlark-lab").Get(ctx, name, metav1.GetOptions{})
					return err == nil && observed.Status.AgentService != nil && observed.Status.AgentService.Healthy
				}, 30*time.Second, 200*time.Millisecond, "Agent did not register/report")
				uid := observed.UID
				require.False(t, observed.Status.AgentService.ExecutionSupported)
				require.Equal(t, "NotConfigured", observed.Status.BackendObservation.State)
				observed.Spec.NodeLabels = map[string]string{"team": "acceptance"}
				observed.Spec.NodeAnnotations = map[string]string{"example.com/note": "acceptance\nannotation"}
				_, err = management.RlinfV1alpha1().Nodes(observed.Namespace).Update(ctx, observed, metav1.UpdateOptions{})
				require.NoError(t, err)
				require.Eventually(t, func() bool {
					observed, err = management.RlinfV1alpha1().Nodes("rlark-lab").Get(ctx, name, metav1.GetOptions{})
					return err == nil && observed.Status.ObservedNodeLabels["team"] == "acceptance" && observed.Status.NodeLabelsStatus != nil && observed.Status.NodeLabelsStatus.State == v1alpha1.NodeLabelsApplied && observed.Status.ObservedNodeAnnotations["example.com/note"] == "acceptance\nannotation" && observed.Status.NodeAnnotationsStatus != nil && observed.Status.NodeAnnotationsStatus.State == v1alpha1.NodeAnnotationsApplied
				}, 30*time.Second, 200*time.Millisecond)
				stop()
				observed, err = management.RlinfV1alpha1().Nodes("rlark-lab").Get(ctx, name, metav1.GetOptions{})
				require.NoError(t, err)
				observed.Spec.NodeLabels = nil
				observed.Spec.NodeAnnotations = nil
				_, err = management.RlinfV1alpha1().Nodes(observed.Namespace).Update(ctx, observed, metav1.UpdateOptions{})
				require.NoError(t, err)
				_ = startProcess()
				require.Eventually(t, func() bool {
					observed, err = management.RlinfV1alpha1().Nodes("rlark-lab").Get(ctx, name, metav1.GetOptions{})
					return err == nil && len(observed.Status.ObservedNodeLabels) == 0 && observed.Status.NodeLabelsStatus != nil && observed.Status.NodeLabelsStatus.ObservedGeneration == observed.Generation && observed.Status.NodeLabelsStatus.State == v1alpha1.NodeLabelsApplied && len(observed.Status.ObservedNodeAnnotations) == 0 && observed.Status.NodeAnnotationsStatus != nil && observed.Status.NodeAnnotationsStatus.ObservedGeneration == observed.Generation && observed.Status.NodeAnnotationsStatus.State == v1alpha1.NodeAnnotationsApplied
				}, 30*time.Second, 200*time.Millisecond)
				require.Equal(t, uid, observed.UID, "restart must preserve logical/object identity")
				data, err := os.ReadFile(filepath.Join(stateDir, "node-labels.json"))
				require.NoError(t, err)
				var state struct{ Labels map[string]string }
				require.NoError(t, json.Unmarshal(data, &state))
				require.Empty(t, state.Labels)
				data, err = os.ReadFile(filepath.Join(stateDir, "node-annotations.json"))
				require.NoError(t, err)
				var annotationState struct{ Annotations map[string]string }
				require.NoError(t, json.Unmarshal(data, &annotationState))
				require.NotNil(t, annotationState.Annotations)
				require.Empty(t, annotationState.Annotations)
			})
		}
	})
	t.Run("ScopeMutationAndUIDRecreation", func(t *testing.T) {
		const namespace = "rlark-lab"
		const token = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
		checkDesired := func(expected int) {
			for index := range endpoints {
				code, data, err := call(clientsB[index], endpoints[index], http.MethodGet, apis.NodeServicePath+"/desired", token, nil)
				require.NoError(t, err)
				require.Equal(t, expected, code, string(data))
			}
		}
		clusters := management.RlinfV1alpha1().Clusters()
		scope, err := clusters.Get(ctx, namespace, metav1.GetOptions{})
		require.NoError(t, err)
		checkDesired(http.StatusOK)
		// Duplicate claims deny after the scope watch observes them. Point reads
		// alone cannot detect an unseen object claiming the same namespace.
		duplicate := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "duplicate-scope"}, Spec: scope.Spec}
		_, err = clusters.Create(ctx, duplicate, metav1.CreateOptions{})
		require.NoError(t, err)
		waitScopeCount := func(count int) {
			require.Eventually(t, func() bool {
				for _, s := range servers {
					objects, err := s.clusterInformer.GetIndexer().ByIndex(clusterAgentNamespaceIndex, namespace)
					if err != nil || len(objects) != count {
						return false
					}
				}
				return true
			}, 5*time.Second, 10*time.Millisecond)
		}
		waitScopeCount(2)
		checkDesired(http.StatusForbidden)
		require.NoError(t, clusters.Delete(ctx, duplicate.Name, metav1.DeleteOptions{}))
		waitScopeCount(1)
		checkDesired(http.StatusOK)
		for _, mutate := range []func(*v1alpha1.Cluster){
			func(c *v1alpha1.Cluster) { c.Spec.ManagementMode = v1alpha1.ClusterManagementModeClusterAgent },
			func(c *v1alpha1.Cluster) { c.Spec.ManagementMode = "" },
			func(c *v1alpha1.Cluster) { tenant.SetIdentity(c, "foreign", "", "") },
			func(c *v1alpha1.Cluster) { c.Spec.Delisted = true },
			func(c *v1alpha1.Cluster) { c.Spec.AgentNamespace = "other-scope" },
		} {
			current, err := clusters.Get(ctx, namespace, metav1.GetOptions{})
			require.NoError(t, err)
			original := current.DeepCopy()
			mutate(current)
			current, err = clusters.Update(ctx, current, metav1.UpdateOptions{})
			require.NoError(t, err)
			if current.Spec.AgentNamespace != namespace {
				waitScopeCount(0)
				checkDesired(http.StatusServiceUnavailable)
			} else {
				checkDesired(http.StatusForbidden)
			}
			original.ResourceVersion = current.ResourceVersion
			_, err = clusters.Update(ctx, original, metav1.UpdateOptions{})
			require.NoError(t, err)
			waitScopeCount(1)
			checkDesired(http.StatusOK)
		}
		nodes := management.RlinfV1alpha1().Nodes(namespace)
		node, err := nodes.Get(ctx, nodeServiceName("machine-b"), metav1.GetOptions{})
		require.NoError(t, err)
		leases := kube.CoordinationV1().Leases(namespace)
		lease, err := leases.Get(ctx, "node-heartbeat-"+node.Name, metav1.GetOptions{})
		require.NoError(t, err)
		originalLease := lease.DeepCopy()
		lease.OwnerReferences = nil
		lease, err = leases.Update(ctx, lease, metav1.UpdateOptions{})
		require.NoError(t, err)
		checkDesired(http.StatusUnauthorized)
		originalLease.ResourceVersion = lease.ResourceVersion
		_, err = leases.Update(ctx, originalLease, metav1.UpdateOptions{})
		require.NoError(t, err)
		checkDesired(http.StatusOK)
		// Same-name recreation cannot reuse a Lease owned by the old Node UID.
		require.NoError(t, nodes.Delete(ctx, node.Name, metav1.DeleteOptions{}))
		replacement := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: node.Name, Namespace: namespace, Labels: node.Labels, OwnerReferences: node.OwnerReferences}, Spec: node.Spec}
		replacement, err = nodes.Create(ctx, replacement, metav1.CreateOptions{})
		require.NoError(t, err)
		require.NotEqual(t, node.UID, replacement.UID)
		checkDesired(http.StatusUnauthorized)
		code, data, err := postSession(clientsB[0], endpoints[0], token)
		require.NoError(t, err)
		require.Equal(t, http.StatusConflict, code, string(data))
		// Recreating the Cluster invalidates its old Node ownership, too.
		require.NoError(t, clusters.Delete(ctx, scope.Name, metav1.DeleteOptions{}))
		newScope := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: scope.Name, Labels: scope.Labels}, Spec: scope.Spec}
		newScope, err = clusters.Create(ctx, newScope, metav1.CreateOptions{})
		require.NoError(t, err)
		require.NotEqual(t, scope.UID, newScope.UID)
		checkDesired(http.StatusForbidden)
		code, data, err = postSession(clientsB[0], endpoints[0], token)
		require.NoError(t, err)
		require.Equal(t, http.StatusConflict, code, string(data))
	})
}
