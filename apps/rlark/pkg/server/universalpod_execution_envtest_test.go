package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	gocache "github.com/patrickmn/go-cache"
	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	"github.com/rlinf/rlark/api/kubeclients/informers/externalversions"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	jobcontroller "github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/job"
	taskcontroller "github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/task"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/node"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/node/docker"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	apiEnvtest "github.com/rlinf/rlark/apps/rlark/pkg/testutil/envtest"
	"github.com/rlinf/rlark/apps/rlark/pkg/universalpod"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	ext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Real management API + mTLS Server + node Runner + real Engine + Task Host.
// This is not a deployed Agent binary/UI test; all resource CAS is real.
func TestUniversalPodDockerAgainstAPIServer(t *testing.T) {
	endpoint, image := os.Getenv("RLARK_TEST_DOCKER_ENDPOINT"), os.Getenv("RLARK_TEST_DOCKER_IMAGE")
	if endpoint == "" {
		t.Skip("real Engine acceptance is opt-in")
	}
	require.NotEmpty(t, image)
	config := apiEnvtest.Start(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	management, err := clientset.NewForConfig(config)
	require.NoError(t, err)
	kube, err := kubernetes.NewForConfig(config)
	require.NoError(t, err)
	s := &Server{rlarkClient: management, kubeClient: kube, rcCache: gocache.New(time.Minute, time.Minute)}
	factory := externalversions.NewSharedInformerFactory(management, 0)
	s.clusterInformer = factory.Rlinf().V1alpha1().Clusters().Informer()
	require.NoError(t, s.clusterInformer.AddIndexers(cache.Indexers{clusterAgentNamespaceIndex: clusterAgentNamespaceKeys}))
	factory.Start(ctx.Done())
	require.True(t, cache.WaitForCacheSync(ctx.Done(), s.clusterInformer.HasSynced))
	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	_, meta, err := s.certificateIdentity(security.CertificateIssue{Profile: apis.NodeServiceRole, Node: &security.NodeCertificate{ClusterID: "docker-acceptance", NodeID: "machine", Runtime: "Docker"}})
	require.NoError(t, err)
	leaf, err := cert.Sign(ca, "x509", meta)
	require.NoError(t, err)
	pair, err := tls.X509KeyPair(leaf.CertPEM, leaf.KeyPEM)
	require.NoError(t, err)
	pool := x509.NewCertPool()
	pool.AddCert(ca.Cert)
	router := gin.New()
	s.registerHTTPSHandlers(router)
	ts := httptest.NewUnstartedServer(router)
	ts.TLS = &tls.Config{ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS12}
	ts.StartTLS()
	defer ts.Close()
	transport := ts.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig = transport.TLSClientConfig.Clone()
	transport.TLSClientConfig.Certificates = []tls.Certificate{pair}
	defer transport.CloseIdleConnections()
	httpClient := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	access := serverExecutionAccess{url: ts.URL + apis.NodeServicePath, client: httpClient}
	var session apis.NodeSessionResponse
	require.NoError(t, access.request(ctx, http.MethodPost, "/session", apis.NodeSessionRequest{InstanceID: strings.Repeat("a", 64)}, &session))
	access.session = session.Session
	report := apis.NodeObservation{UID: session.Desired.UID, Generation: session.Desired.Generation, Sequence: 1, Backend: api.NodeBackendObservation{Type: api.AgentTypeDocker, State: "Available", Reason: "BackendAvailable"}, Service: api.NodeAgentService{Healthy: true, Reason: "ManagementServiceRunning", ExecutionSupported: true, ExecutionReason: "UniversalPodDockerPreview"}}
	require.NoError(t, access.request(ctx, http.MethodPut, "/observation", report, nil))
	var targets apis.UniversalPodTargets
	require.NoError(t, access.request(ctx, http.MethodGet, "/universalpods", nil, &targets))
	task := &api.Task{ObjectMeta: metav1.ObjectMeta{Name: "docker-task", Namespace: "rlark-docker-acceptance"}, Spec: api.TaskSpec{Role: "worker", Runtime: api.TaskRuntimeSpec{Kind: "Docker"}, Workload: api.TaskWorkloadSpec{Kind: "rlinf.io/universal-pod", Version: "v1", Carrier: api.TaskWorkloadCarrier{Type: "rlinf.io/universal-pod", Version: "v1", Parameters: ext.JSON{Raw: []byte(`{"replicas":1}`)}}}}}
	task.Spec.Workload.Template = &corev1.PodTemplateSpec{Spec: corev1.PodSpec{NodeName: session.Desired.Name, RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{Name: "main", Image: image, ImagePullPolicy: corev1.PullNever, Command: []string{"/bin/sh", "-c"}, Args: []string{"sleep 60"}}}}}
	tenant.SetIdentity(task, tenant.DefaultID, "", "")
	task, err = management.RlinfV1alpha1().Tasks(task.Namespace).Create(ctx, task, metav1.CreateOptions{})
	require.NoError(t, err)
	scheme := runtime.NewScheme()
	require.NoError(t, api.AddToScheme(scheme))
	c, err := client.New(config, client.Options{Scheme: scheme})
	require.NoError(t, err)
	store, err := universalpod.NewStore(management)
	require.NoError(t, err)
	reconciler := &taskcontroller.Reconciler{Client: c, Scheme: scheme, UniversalPods: store}
	engine, err := docker.NewClient(endpoint)
	require.NoError(t, err)
	defer engine.Close()
	driver := &docker.Driver{Engine: engine, OwnerToken: string(task.UID)}
	var created []*api.UniversalPod
	defer func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		for _, p := range created {
			p.Spec.Execution.Stopped = true
			_, e := driver.Reconcile(cleanupCtx, p)
			require.NoError(t, e)
		}
	}()
	runner := node.Runner{Access: access, Driver: driver, Node: targets.Node}
	key := client.ObjectKeyFromObject(task)
	reconcile := func() {
		_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		require.NoError(t, err)
	}
	reconcile()
	pods, err := store.List(ctx, task.Namespace)
	require.NoError(t, err)
	require.Len(t, pods, 1)
	created = append(created, pods[0].DeepCopy())
	first := pods[0].Spec.Execution.ID
	require.NoError(t, runner.Reconcile(ctx))
	reconcile()
	task, err = management.RlinfV1alpha1().Tasks(task.Namespace).Get(ctx, task.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, api.TaskPhaseRunning, task.Status.Phase)
	task.Spec.Suspended = true
	task, err = management.RlinfV1alpha1().Tasks(task.Namespace).Update(ctx, task, metav1.UpdateOptions{})
	require.NoError(t, err)
	reconcile()
	require.NoError(t, runner.Reconcile(ctx))
	require.Eventually(t, func() bool {
		reconcile()
		current, e := management.RlinfV1alpha1().Tasks(task.Namespace).Get(ctx, task.Name, metav1.GetOptions{})
		return e == nil && current.Status.Phase == api.TaskPhaseStopped
	}, 10*time.Second, 100*time.Millisecond)
	task, err = management.RlinfV1alpha1().Tasks(task.Namespace).Get(ctx, task.Name, metav1.GetOptions{})
	require.NoError(t, err)
	task.Spec.Suspended = false
	task, err = management.RlinfV1alpha1().Tasks(task.Namespace).Update(ctx, task, metav1.UpdateOptions{})
	require.NoError(t, err)
	reconcile()
	pods, err = store.List(ctx, task.Namespace)
	require.NoError(t, err)
	require.Len(t, pods, 1)
	created = append(created, pods[0].DeepCopy())
	require.NotEqual(t, first, pods[0].Spec.Execution.ID)
	require.NoError(t, runner.Reconcile(ctx))
	reconcile()
	require.NoError(t, management.RlinfV1alpha1().Tasks(task.Namespace).Delete(ctx, task.Name, metav1.DeleteOptions{}))
	reconcile()
	require.NoError(t, runner.Reconcile(ctx))
	for i := 0; i < 3; i++ {
		reconcile()
	}
	pods, err = store.List(ctx, task.Namespace)
	require.NoError(t, err)
	require.Empty(t, pods)
	// Job orchestration uses the same Task Host and node path, not an Engine
	// shortcut. Explicit restart replaces the Task only after backend cleanup.
	job := &api.Job{ObjectMeta: metav1.ObjectMeta{Name: "docker-job"}, Spec: api.JobSpec{Tasks: []api.JobTaskTemplate{{Name: "worker", TaskSpec: *task.Spec.DeepCopy()}}}}
	job.Spec.Tasks[0].Suspended = false
	tenant.SetIdentity(job, tenant.DefaultID, "", "")
	job, err = management.RlinfV1alpha1().Jobs().Create(ctx, job, metav1.CreateOptions{})
	require.NoError(t, err)
	jobs := &jobcontroller.Reconciler{Client: jobIndexedAPIClient{Client: c}, Scheme: scheme}
	jobKey := client.ObjectKeyFromObject(job)
	jobPass := func() { _, e := jobs.Reconcile(ctx, ctrl.Request{NamespacedName: jobKey}); require.NoError(t, e) }
	for i := 0; i < 4; i++ {
		jobPass()
	}
	children, err := management.RlinfV1alpha1().Tasks(task.Namespace).List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, children.Items, 1)
	task = children.Items[0].DeepCopy()
	key = client.ObjectKeyFromObject(task)
	reconcile()
	pods, err = store.List(ctx, task.Namespace)
	require.NoError(t, err)
	require.Len(t, pods, 1)
	created = append(created, pods[0].DeepCopy())
	require.NoError(t, runner.Reconcile(ctx))
	reconcile()
	jobPass()
	oldTaskUID := task.UID
	job, err = management.RlinfV1alpha1().Jobs().Get(ctx, job.Name, metav1.GetOptions{})
	require.NoError(t, err)
	job.Spec.Suspended = true
	_, err = management.RlinfV1alpha1().Jobs().Update(ctx, job, metav1.UpdateOptions{})
	require.NoError(t, err)
	for i := 0; i < 4; i++ {
		jobPass()
		reconcile()
		require.NoError(t, runner.Reconcile(ctx))
		reconcile()
	}
	job, err = management.RlinfV1alpha1().Jobs().Get(ctx, job.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, api.JobPhaseStopped, job.Status.Phase)
	job.Spec.Suspended = false
	_, err = management.RlinfV1alpha1().Jobs().Update(ctx, job, metav1.UpdateOptions{})
	require.NoError(t, err)
	for i := 0; i < 3; i++ {
		jobPass()
		reconcile()
	}
	pods, err = store.List(ctx, task.Namespace)
	require.NoError(t, err)
	require.Len(t, pods, 1)
	created = append(created, pods[0].DeepCopy())
	require.NoError(t, runner.Reconcile(ctx))
	reconcile()
	jobPass()
	job, err = management.RlinfV1alpha1().Jobs().Get(ctx, job.Name, metav1.GetOptions{})
	require.NoError(t, err)
	if job.Annotations == nil {
		job.Annotations = map[string]string{}
	}
	job.Annotations[jobcontroller.RestartedAtAnnotation] = "explicit-restart-operation"
	_, err = management.RlinfV1alpha1().Jobs().Update(ctx, job, metav1.UpdateOptions{})
	require.NoError(t, err)
	jobPass()
	reconcile()
	require.NoError(t, runner.Reconcile(ctx))
	reconcile()
	jobPass()
	jobPass()
	children, err = management.RlinfV1alpha1().Tasks(task.Namespace).List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, children.Items, 1)
	require.NotEqual(t, oldTaskUID, children.Items[0].UID)
	task = children.Items[0].DeepCopy()
	key = client.ObjectKeyFromObject(task)
	reconcile()
	pods, err = store.List(ctx, task.Namespace)
	require.NoError(t, err)
	require.Len(t, pods, 1)
	created = append(created, pods[0].DeepCopy())
	require.NoError(t, runner.Reconcile(ctx))
	reconcile()
	require.NoError(t, management.RlinfV1alpha1().Jobs().Delete(ctx, job.Name, metav1.DeleteOptions{}))
	for i := 0; i < 5; i++ {
		jobPass()
		reconcile()
		require.NoError(t, runner.Reconcile(ctx))
		reconcile()
	}
	pods, err = store.List(ctx, task.Namespace)
	require.NoError(t, err)
	require.Empty(t, pods)
}

// The production Job controller uses a local informer index, not a CRD field
// selector. This direct-API acceptance resolves that index by filtering a fresh
// API inventory while preserving real API writes and resourceVersion checks.
type jobIndexedAPIClient struct{ client.Client }

func (c jobIndexedAPIClient) List(ctx context.Context, list client.ObjectList, options ...client.ListOption) error {
	var opts client.ListOptions
	for _, option := range options {
		option.ApplyToList(&opts)
	}
	if tasks, ok := list.(*api.TaskList); ok && opts.FieldSelector != nil {
		name, selected := opts.FieldSelector.RequiresExactMatch("rlinf.io/job-owner")
		if selected {
			opts.FieldSelector = nil
			if err := c.Client.List(ctx, tasks, &opts); err != nil {
				return err
			}
			filtered := tasks.Items[:0]
			for _, task := range tasks.Items {
				owner := metav1.GetControllerOf(&task)
				if owner != nil && owner.Kind == "Job" && owner.APIVersion == api.GroupVersion.String() && owner.Name == name {
					filtered = append(filtered, task)
				}
			}
			tasks.Items = filtered
			return nil
		}
	}
	return c.Client.List(ctx, list, options...)
}
