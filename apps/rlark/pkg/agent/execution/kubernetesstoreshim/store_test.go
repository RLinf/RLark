package kubernetesstoreshim

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	interfaceRuntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	rlarkv1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/distributed"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/nodeaccessshim"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/sharedcontrolshim"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/binding"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/coordination"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/coordination/coordinator"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/environment"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/host"
	executionplan "github.com/rlinf/rlark/apps/rlark/pkg/execution/plan"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/workload"
	"sigs.k8s.io/controller-runtime/pkg/client"
	managementfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type Assignment = distributed.Assignment
type Observation = distributed.Observation

var fixtureScope = distributed.Scope{TenantID: "tenant-id", ClusterID: "cluster-id", ClusterUID: "cluster-uid"}

func NewProvider(store distributed.Store, placement sharedcontrolshim.Placement, id runtime.ID, kind runtime.Kind, now func() time.Time, maxAge time.Duration) (*sharedcontrolshim.Provider, error) {
	return sharedcontrolshim.NewProvider(store, fixtureScope, placement, id, kind, now, maxAge)
}

type fixtureSession struct{ session nodeaccessshim.Session }

func (s *fixtureSession) Resolve(ctx context.Context) (nodeaccessshim.Session, error) {
	return s.session, ctx.Err()
}

type fixtureAuthority struct {
	scoped *nodeaccessshim.Access
	extra  distributed.Authority
}

func (a fixtureAuthority) Check(ctx context.Context, record Assignment, cleanup bool) error {
	if err := a.scoped.Check(ctx, record, cleanup); err != nil {
		return err
	}
	return a.extra.Check(ctx, record, cleanup)
}

func NewNode(store distributed.Store, nodeID string, authority distributed.Authority, backend distributed.Backend, now func() time.Time) (*distributed.Node, error) {
	records, err := store.List(context.Background())
	if err != nil {
		return nil, err
	}
	id := runtime.ID("test")
	if len(records) > 0 {
		id = records[0].Ref.RuntimeID
	}
	subject := nodeaccessshim.Session{ID: "fixture-session", Node: distributed.NodeIdentity{Scope: fixtureScope, NodeID: nodeID, NodeUID: nodeID + "-uid"}, RuntimeID: id, Execute: true, Cleanup: true}
	access, err := nodeaccessshim.New(store, subject, &fixtureSession{session: subject}, now)
	if err != nil {
		return nil, err
	}
	return distributed.NewNode(access, subject.Node, fixtureAuthority{scoped: access, extra: authority}, backend)
}

// The client fake does not assign resource versions. This reactor supplies CAS
// for deterministic tests; it does not replace real API integration coverage.
func testAPI() *fake.Clientset {
	api := fake.NewSimpleClientset()
	version := 0
	api.PrependReactor("create", "configmaps", func(action ktesting.Action) (bool, interfaceRuntime.Object, error) {
		object := action.(ktesting.CreateAction).GetObject().(*corev1.ConfigMap)
		version++
		object.ResourceVersion = fmt.Sprint(version)
		return false, nil, nil
	})
	api.PrependReactor("update", "configmaps", func(action ktesting.Action) (bool, interfaceRuntime.Object, error) {
		object := action.(ktesting.UpdateAction).GetObject().(*corev1.ConfigMap)
		current, err := api.Tracker().Get(corev1.SchemeGroupVersion.WithResource("configmaps"), object.Namespace, object.Name)
		if err != nil {
			return true, nil, err
		}
		if current.(*corev1.ConfigMap).ResourceVersion != object.ResourceVersion {
			return true, nil, fault.New(fault.Conflict, "stale API update")
		}
		version++
		object.ResourceVersion = fmt.Sprint(version)
		return false, nil, nil
	})
	return api
}

type fixtureAdapter struct{}

func (fixtureAdapter) Info(context.Context) (workload.TypeInfo, error) {
	return workload.TypeInfo{ID: "TestWorkload", Version: "v1", SupportedRuntimeKinds: []runtime.Kind{"Test"}, Capabilities: []runtime.Capability{runtime.CapabilityWorkloadInventory}}, nil
}
func (fixtureAdapter) Compile(_ context.Context, req workload.CompileRequest) (executionplan.Plan, error) {
	desired := testRequest().Desired
	desired.Ownership.OwnerKey = req.Task.Identity.ObjectUID
	desired.Manifest.Object = json.RawMessage(fmt.Sprintf(`{"metadata":{"namespace":"scope","name":"work"},"spec":{"value":%d}}`, req.Task.Identity.Generation))
	return executionplan.Plan{Objects: []runtime.DesiredObject{desired}, Discovery: executionplan.InstanceDiscovery{Roots: []string{"root"}}}, nil
}
func (fixtureAdapter) Inventory(_ context.Context, req workload.InventoryRequest) (workload.Inventory, error) {
	d := testRequest().Desired
	d.Ownership.OwnerKey = req.Task.ObjectUID
	return workload.Inventory{Candidates: []runtime.ObjectCandidate{{Kind: d.Kind, Namespace: "scope", Name: "work", Ownership: d.Ownership, Lifecycle: d.Lifecycle}}}, nil
}
func (fixtureAdapter) Observe(_ context.Context, req workload.ObserveRequest) (workload.Observation, error) {
	phase := workload.Phase("Pending")
	if len(req.Instances.Instances) > 0 {
		phase = "Running"
	}
	return workload.Observation{Phase: phase}, nil
}

type fixtureResolver struct{}

func (fixtureResolver) Resolve(_ context.Context, req environment.ResolveRequest) (environment.ResolvedEnvironment, error) {
	if !req.Requirements.Empty() {
		return environment.ResolvedEnvironment{}, fault.New(fault.FailedPrecondition, "unsupported environment")
	}
	return environment.ResolvedEnvironment{Task: req.Task}, nil
}

type fixtureLowerer struct{}

func (fixtureLowerer) Lower(_ context.Context, req runtime.UnitLoweringRequest) (runtime.DesiredObject, error) {
	return req.Object, nil
}

type fixtureValidator struct{}

func (fixtureValidator) ValidateDesired(runtime.DesiredObject) error { return nil }

type fixtureEligibility struct{}

func (fixtureEligibility) Matches(*rlarkv1.Task) bool             { return true }
func (fixtureEligibility) ValidationMessage(*rlarkv1.Task) string { return "" }

type fixtureLifecycle struct{}

func (fixtureLifecycle) BeforeReconcile(context.Context, host.LifecycleInput) (host.LifecycleDecision, error) {
	return host.LifecycleDecision{Action: host.LifecycleProceed}, nil
}
func (fixtureLifecycle) AfterReconcile(context.Context, host.LifecycleInput) (*host.StatusIntent, error) {
	return nil, nil
}

func buildFixtureHost(t *testing.T, tasks client.Client, p runtime.Provider) *host.Host {
	t.Helper()
	registry, err := host.NewImplementationRegistry(t.Context(), []host.WorkloadRegistration{{Key: host.ImplementationKey{WorkloadType: "TestWorkload", WorkloadVersion: "v1", RuntimeKind: "Test"}, Adapter: fixtureAdapter{}}})
	require.NoError(t, err)
	info, err := p.Info(t.Context())
	require.NoError(t, err)
	handlers, err := environment.NewRegistry(nil)
	require.NoError(t, err)
	c := &coordinator.Coordinator{Runtimes: []coordinator.RuntimeRegistration{{Info: info, Provider: p}}, Implementations: registry.(coordinator.WorkloadImplementationSelector), Resolver: fixtureResolver{}, Binder: binding.BindingPlanBinder{Handlers: handlers, Validator: binding.DesiredPlanValidator{RuntimeKind: "Test", Objects: fixtureValidator{}}, Workloads: binding.WorkloadAssemblerFunc(func(context.Context, binding.BindRequest, *executionplan.Plan) error { return nil }), Lowerer: fixtureLowerer{}}}
	selector := coordination.RuntimeSelector{ID: "test", Kind: "Test"}
	h := &host.Host{Tasks: tasks, Eligibility: fixtureEligibility{}, Status: host.KubernetesStatusWriter{Client: tasks}, Claimant: "test/shared", Bundle: host.Bundle{RuntimeSelector: selector, Implementations: registry, Lifecycle: fixtureLifecycle{}, Executor: host.CoordinatorExecutor{Coordinator: c, Selector: selector}, Decoder: host.TaskDecoderFunc(func(task *rlarkv1.Task) (coordination.TaskSnapshot, error) {
		return coordination.TaskSnapshot{Identity: runtime.TaskIdentity{Logical: runtime.LogicalTaskID{Namespace: task.Namespace, Name: task.Name}, ObjectUID: string(task.UID), Generation: task.Generation}, WorkloadSelector: coordination.WorkloadSelector{Type: "TestWorkload", Version: "v1"}, CarrierSelector: coordination.CarrierSelector{Type: "TestCarrier", Version: "v1"}}, nil
	}), StatusFromReconcile: func(result coordinator.ReconcileResult, s coordination.TaskSnapshot) *host.StatusIntent {
		return &host.StatusIntent{ObjectUID: s.Identity.ObjectUID, Generation: s.Identity.Generation, Phase: string(result.Evaluation.Observation.Phase)}
	}}}
	require.NoError(t, h.Validate())
	return h
}

type observationGatedProvider struct{ *sharedcontrolshim.Provider }

func (p observationGatedProvider) Info(ctx context.Context) (runtime.Info, error) {
	info, err := p.Provider.Info(ctx)
	info.Capabilities = []runtime.Capability{runtime.CapabilityCandidateInventory}
	return info, err
}

func TestHostAdvancesTargetWithoutInventingFreshObservation(t *testing.T) {
	for _, independent := range []bool{false, true} {
		for _, missing := range []bool{false, true} {
			t.Run(fmt.Sprintf("independent=%t/missing=%t", independent, missing), func(t *testing.T) {
				scheme := interfaceRuntime.NewScheme()
				require.NoError(t, rlarkv1.AddToScheme(scheme))
				task := &rlarkv1.Task{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant", Name: "task", UID: "task-uid", Generation: 1}}
				tasks := managementfake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(task).WithObjects(task).Build()
				store, err := NewKubernetesStore(testAPI(), "control")
				require.NoError(t, err)
				now := time.Now()
				clock := func() time.Time { return now }
				p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", clock, time.Minute)
				require.NoError(t, err)
				var provider runtime.Provider = observationGatedProvider{p}
				if independent {
					provider = p
				}
				h := buildFixtureHost(t, tasks, provider)
				key := client.ObjectKeyFromObject(task)
				_, err = h.Reconcile(t.Context(), key)
				require.True(t, fault.Is(err, fault.Unavailable))
				records, err := store.List(t.Context())
				require.NoError(t, err)
				require.Len(t, records, 1)
				backend := &testBackend{objects: make(map[string]runtime.Instance)}
				node, err := NewNode(store, "b", &testAuthority{}, backend, clock)
				require.NoError(t, err)
				if !missing {
					require.NoError(t, node.Reconcile(t.Context(), records[0].Key))
					_, err = h.Reconcile(t.Context(), key)
					require.NoError(t, err)
				}
				current := &rlarkv1.Task{}
				require.NoError(t, tasks.Get(t.Context(), key, current))
				current.Generation = 2
				require.NoError(t, tasks.Update(t.Context(), current))
				now = now.Add(2 * time.Minute)
				_, err = h.Reconcile(t.Context(), key)
				require.True(t, fault.Is(err, fault.Unavailable))
				after, err := store.Get(t.Context(), records[0].Key)
				require.NoError(t, err)
				if independent {
					require.Equal(t, int64(2), after.Task.Generation)
					require.Nil(t, after.Observation)
					require.Contains(t, string(after.Desired.Manifest.Object), `"value":2`)
					require.NoError(t, node.Reconcile(t.Context(), after.Key))
					_, err = h.Reconcile(t.Context(), key)
					require.NoError(t, err)
				} else {
					require.Equal(t, int64(1), after.Task.Generation, "default Runtime behavior must remain observation-gated")
				}
			})
		}
	}
}

func TestHostWaitsForNodeAndKeepsFinalizerUntilCleanup(t *testing.T) {
	scheme := interfaceRuntime.NewScheme()
	require.NoError(t, rlarkv1.AddToScheme(scheme))
	task := &rlarkv1.Task{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant", Name: "task", UID: "task-uid", Generation: 1}}
	tasks := managementfake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(task).WithObjects(task).Build()
	store, err := NewKubernetesStore(testAPI(), "control")
	require.NoError(t, err)
	p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
	require.NoError(t, err)
	h := buildFixtureHost(t, tasks, p)
	key := client.ObjectKeyFromObject(task)
	_, err = h.Reconcile(t.Context(), key)
	require.True(t, fault.Is(err, fault.Unavailable), "control target acceptance is not execution success")
	current := &rlarkv1.Task{}
	require.NoError(t, tasks.Get(t.Context(), key, current))
	require.NotEmpty(t, current.Finalizers)
	records, err := store.List(t.Context())
	require.NoError(t, err)
	require.Len(t, records, 1)
	b := &testBackend{objects: make(map[string]runtime.Instance)}
	n, err := NewNode(store, "b", &testAuthority{}, b, time.Now)
	require.NoError(t, err)
	require.NoError(t, n.Reconcile(t.Context(), records[0].Key))
	_, err = buildFixtureHost(t, tasks, p).Reconcile(t.Context(), key)
	require.NoError(t, err)
	require.NoError(t, tasks.Get(t.Context(), key, current))
	require.Equal(t, "Running", string(current.Status.Phase))
	require.NoError(t, tasks.Delete(t.Context(), current))
	result, err := h.Reconcile(t.Context(), key)
	require.NoError(t, err)
	require.Equal(t, host.OutcomeCleanupInProgress, result.Outcome)
	require.NoError(t, tasks.Get(t.Context(), key, current))
	require.NotEmpty(t, current.Finalizers)
	require.NoError(t, n.Reconcile(t.Context(), records[0].Key))
	_, err = buildFixtureHost(t, tasks, p).Reconcile(t.Context(), key)
	require.NoError(t, err)
	require.True(t, apierrors.IsNotFound(tasks.Get(t.Context(), key, current)))
}

type fixedPlacement string

func (p fixedPlacement) Node(context.Context, runtime.ApplyRequest) (distributed.NodeIdentity, error) {
	return distributed.NodeIdentity{Scope: fixtureScope, NodeID: string(p), NodeUID: string(p) + "-uid"}, nil
}

type testAuthority struct{ denied bool }

func (a *testAuthority) Check(ctx context.Context, _ Assignment, _ bool) error {
	if a.denied {
		return fault.New(fault.PermissionDenied, "expired execution permission")
	}
	return ctx.Err()
}

// Backend state is independent of the API store and survives Node reconstruction.
type testBackend struct {
	mu               sync.Mutex
	objects          map[string]runtime.Instance
	creates, deletes int
	loseCreateReply  bool
	afterObserve     func()
}

func (b *testBackend) Observe(ctx context.Context, a Assignment) (Observation, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Observation{}, err
	}
	if b.afterObserve != nil {
		fn := b.afterObserve
		b.afterObserve = nil
		fn()
	}
	i, ok := b.objects[a.Ref.UID]
	if !ok {
		return Observation{Absent: true}, nil
	}
	return Observation{Instances: []runtime.Instance{i}}, nil
}
func (b *testBackend) Ensure(ctx context.Context, a Assignment) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, ok := b.objects[a.Ref.UID]; !ok {
		b.creates++
		b.objects[a.Ref.UID] = runtime.Instance{Ref: runtime.InstanceRef{UID: fmt.Sprint(b.creates)}, Name: a.Ref.Name, Phase: "Running"}
	}
	if b.loseCreateReply {
		b.loseCreateReply = false
		return fault.New(fault.Unavailable, "create reply lost")
	}
	return nil
}
func (b *testBackend) Delete(ctx context.Context, a Assignment) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, ok := b.objects[a.Ref.UID]; ok {
		b.deletes++
		delete(b.objects, a.Ref.UID)
	}
	return nil
}

func testRequest() runtime.ApplyRequest {
	kind := runtime.ObjectKind{Group: "test.rlark.io", Version: "v1", Kind: "Execution"}
	return runtime.ApplyRequest{IdempotencyKey: "create", Task: runtime.TaskIdentity{Logical: runtime.LogicalTaskID{Namespace: "tenant", Name: "task"}, ObjectUID: "task-uid", Generation: 1}, Desired: runtime.DesiredObject{LogicalName: "root", Kind: kind, Manifest: runtime.TypedManifest{Type: kind, Object: json.RawMessage(`{"metadata":{"namespace":"scope","name":"work"},"spec":{"value":1}}`)}, Ownership: runtime.ResourceOwnership{Scope: runtime.IdentityTaskIncarnation, OwnerKey: "task-uid"}, Lifecycle: runtime.LifecycleDeleteOnTaskCleanup, UpdateMode: runtime.UpdateApplyInPlace}}
}

func TestPersistentExecutionRecoveryAndCleanup(t *testing.T) {
	ctx := t.Context()
	api := testAPI()
	store, err := NewKubernetesStore(api, "control")
	require.NoError(t, err)
	now := time.Now()
	clock := func() time.Time { return now }
	provider, err := NewProvider(store, fixedPlacement("node-b"), "shared-test", "Test", clock, time.Minute)
	require.NoError(t, err)
	req := testRequest()
	created, err := provider.Apply(ctx, req)
	require.NoError(t, err)
	query := runtime.InstanceQuery{Task: req.Task, Workloads: []runtime.ObjectRef{created.Ref}}
	_, err = provider.ListInstances(ctx, query)
	require.True(t, fault.Is(err, fault.Unavailable), "assignment is not a running instance")
	backend := &testBackend{objects: make(map[string]runtime.Instance), loseCreateReply: true}
	authority := &testAuthority{}
	node, err := NewNode(store, "node-b", authority, backend, clock)
	require.NoError(t, err)
	require.Error(t, node.Reconcile(ctx, created.Ref.ID))
	// Rebuild both execution sides with the same independent durable stores.
	store, err = NewKubernetesStore(api, "control")
	require.NoError(t, err)
	node, err = NewNode(store, "node-b", authority, backend, clock)
	require.NoError(t, err)
	provider, err = NewProvider(store, fixedPlacement("node-b"), "shared-test", "Test", clock, time.Minute)
	require.NoError(t, err)
	require.NoError(t, node.Reconcile(ctx, created.Ref.ID))
	instances, err := provider.ListInstances(ctx, query)
	require.NoError(t, err)
	require.Len(t, instances.Instances, 1)
	require.Equal(t, 1, backend.creates)
	for range 3 {
		replayed, err := provider.Apply(ctx, req)
		require.NoError(t, err)
		require.Equal(t, created.Ref, replayed.Ref)
		require.NoError(t, node.Reconcile(ctx, created.Ref.ID))
	}
	require.Equal(t, 1, backend.creates)
	now = now.Add(2 * time.Minute)
	_, err = provider.ListInstances(ctx, query)
	require.True(t, fault.Is(err, fault.Unavailable))
	// Stale observations cannot make inventory empty or cleanup complete.
	candidate := runtime.ObjectCandidate{Kind: req.Desired.Kind, Namespace: "scope", Name: "work", Ownership: req.Desired.Ownership, Lifecycle: req.Desired.Lifecycle}
	list := runtime.ManagedObjectQuery{Task: req.Task, Candidates: []runtime.ObjectCandidate{candidate}}
	require.NoError(t, provider.Delete(ctx, runtime.DeleteRequest{Task: req.Task, Ref: created.Ref}))
	snapshot, err := provider.ListCandidates(ctx, list)
	require.NoError(t, err)
	require.Len(t, snapshot.Objects, 1)
	authority.denied = true
	require.Error(t, node.Reconcile(ctx, created.Ref.ID))
	require.Equal(t, 0, backend.deletes)
	authority.denied = false
	require.NoError(t, node.Reconcile(ctx, created.Ref.ID))
	snapshot, err = provider.ListCandidates(ctx, list)
	require.NoError(t, err)
	require.Empty(t, snapshot.Objects)
	// Cleanup is not permission to replay a start under a fresh identity.
	_, err = provider.Apply(ctx, req)
	require.True(t, fault.Is(err, fault.FailedPrecondition))
}

func TestCleanedAssignmentCannotBeResurrected(t *testing.T) {
	store, err := NewKubernetesStore(testAPI(), "control")
	require.NoError(t, err)
	p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
	require.NoError(t, err)
	req := testRequest()
	created, err := p.Apply(t.Context(), req)
	require.NoError(t, err)
	require.NoError(t, p.Delete(t.Context(), runtime.DeleteRequest{Task: req.Task, Ref: created.Ref}))
	n, err := NewNode(store, "b", &testAuthority{}, &testBackend{objects: make(map[string]runtime.Instance)}, time.Now)
	require.NoError(t, err)
	require.NoError(t, n.Reconcile(t.Context(), created.Ref.ID))
	before, err := store.Get(t.Context(), created.Ref.ID)
	require.NoError(t, err)
	require.True(t, distributed.CleanupConfirmed(before))
	// Neither a different request key nor a newer Spec generation is an explicit
	// new-run operation. Reconstructing the Provider does not lose the tombstone.
	p, err = NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
	require.NoError(t, err)
	for _, generation := range []int64{1, 2} {
		for _, current := range []*runtime.ObjectRef{nil, &created.Ref} {
			replay := req
			replay.Task.Generation = generation
			replay.IdempotencyKey = fmt.Sprintf("new-key-%d", generation)
			replay.Current = current
			_, err = p.Apply(t.Context(), replay)
			require.True(t, fault.Is(err, fault.FailedPrecondition))
		}
	}
	mutation := before
	mutation.Ref.UID = "new-incarnation"
	mutation.Version++
	mutation.Stopped = false
	mutation.Observation = nil
	_, err = store.Update(t.Context(), mutation)
	require.True(t, fault.Is(err, fault.Conflict), "trusted store transition must also reject resurrection")
	after, err := store.Get(t.Context(), created.Ref.ID)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestNodeRejectsWrongNodeAndStaleTarget(t *testing.T) {
	store, err := NewKubernetesStore(testAPI(), "control")
	require.NoError(t, err)
	p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
	require.NoError(t, err)
	created, err := p.Apply(t.Context(), testRequest())
	require.NoError(t, err)
	b := &testBackend{objects: make(map[string]runtime.Instance)}
	wrong, err := NewNode(store, "c", &testAuthority{}, b, time.Now)
	require.NoError(t, err)
	require.True(t, fault.Is(wrong.Reconcile(t.Context(), created.Ref.ID), fault.PermissionDenied))
	b.afterObserve = func() {
		require.NoError(t, p.Delete(t.Context(), runtime.DeleteRequest{Task: testRequest().Task, Ref: created.Ref}))
	}
	node, err := NewNode(store, "b", &testAuthority{}, b, time.Now)
	require.NoError(t, err)
	require.True(t, fault.Is(node.Reconcile(t.Context(), created.Ref.ID), fault.Conflict))
	require.Zero(t, b.creates)
}

func TestStoreRejectsForeignAndStaleRecords(t *testing.T) {
	api := testAPI()
	store, err := NewKubernetesStore(api, "control")
	require.NoError(t, err)
	p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
	require.NoError(t, err)
	created, err := p.Apply(t.Context(), testRequest())
	require.NoError(t, err)
	a, err := store.Get(t.Context(), created.Ref.ID)
	require.NoError(t, err)
	// Observation publication cannot silently rewrite the desired target.
	targetMutation := a
	targetMutation.Stopped = true
	_, err = store.Update(t.Context(), targetMutation)
	require.True(t, fault.Is(err, fault.Conflict))
	a.Ref.UID = "foreign"
	_, err = store.Update(t.Context(), a)
	require.True(t, fault.Is(err, fault.Conflict))
	_, err = api.CoreV1().ConfigMaps("control").Create(t.Context(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "broken", Labels: map[string]string{storeMarker: storeFormat}}, Data: map[string]string{"assignment.json": "{"}}, metav1.CreateOptions{})
	require.NoError(t, err)
	records, err := store.List(t.Context())
	require.Error(t, err)
	require.Nil(t, records, "corrupt record must fail the complete snapshot")
}

type scriptedObservationBackend struct {
	observations            []Observation
	reads, ensures, deletes int
}

func TestProviderRejectsUnsupportedDesiredOnCreateAndUpdate(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*runtime.DesiredObject)
	}{
		{"adoption", func(d *runtime.DesiredObject) {
			d.Ownership.IncarnationPolicy = runtime.IncarnationOwnershipAllowAdoption
		}},
		{"unknown policy", func(d *runtime.DesiredObject) { d.Ownership.IncarnationPolicy = "unknown" }},
		{"replace", func(d *runtime.DesiredObject) { d.UpdateMode = runtime.UpdateReplace }},
		{"delete-create", func(d *runtime.DesiredObject) { d.UpdateMode = runtime.UpdateDeleteAndCreate }},
		{"unknown update", func(d *runtime.DesiredObject) { d.UpdateMode = "unknown" }},
		{"units", func(d *runtime.DesiredObject) { d.Units = []runtime.RuntimeUnit{{Name: "unit"}} }},
		{"owned fields", func(d *runtime.DesiredObject) { d.OwnedFields = []string{"spec"} }},
		{"profile", func(d *runtime.DesiredObject) { d.ReconcileProfile = d.Kind }},
		{"missing schema", func(d *runtime.DesiredObject) { d.Kind.Version = ""; d.Manifest.Type = d.Kind }},
	}
	for _, tc := range cases {
		for _, update := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/update=%t", tc.name, update), func(t *testing.T) {
				store, err := NewKubernetesStore(testAPI(), "control")
				require.NoError(t, err)
				p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
				require.NoError(t, err)
				req := testRequest()
				if update {
					_, err = p.Apply(t.Context(), req)
					require.NoError(t, err)
				}
				before, err := store.List(t.Context())
				require.NoError(t, err)
				tc.mutate(&req.Desired)
				_, err = p.Apply(t.Context(), req)
				require.True(t, fault.Is(err, fault.FailedPrecondition))
				after, err := store.List(t.Context())
				require.NoError(t, err)
				require.Equal(t, before, after)
			})
		}
	}
}

func TestProviderInstanceQueryOptionsAndDuplicateRoots(t *testing.T) {
	store, err := NewKubernetesStore(testAPI(), "control")
	require.NoError(t, err)
	p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
	require.NoError(t, err)
	created, err := p.Apply(t.Context(), testRequest())
	require.NoError(t, err)
	n, err := NewNode(store, "b", &testAuthority{}, &testBackend{objects: make(map[string]runtime.Instance)}, time.Now)
	require.NoError(t, err)
	require.NoError(t, n.Reconcile(t.Context(), created.Ref.ID))
	query := runtime.InstanceQuery{Task: testRequest().Task, Workloads: []runtime.ObjectRef{created.Ref, created.Ref}}
	instances, err := p.ListInstances(t.Context(), query)
	require.NoError(t, err)
	require.Len(t, instances.Instances, 1)
	query.Options = &runtime.TypedOptions{}
	instances, err = p.ListInstances(t.Context(), query)
	require.True(t, fault.Is(err, fault.FailedPrecondition))
	require.Empty(t, instances.Instances)
}

func TestStoreRejectsManifestIdentityMismatch(t *testing.T) {
	store, err := NewKubernetesStore(testAPI(), "control")
	require.NoError(t, err)
	p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
	require.NoError(t, err)
	created, err := p.Apply(t.Context(), testRequest())
	require.NoError(t, err)
	before, err := store.Get(t.Context(), created.Ref.ID)
	require.NoError(t, err)
	for _, payload := range []string{`null`, `{`, `{"metadata":{"namespace":"scope","name":"foreign"}}`, `{"metadata":{"namespace":"other","name":"work"}}`} {
		mutation := before
		mutation.Version++
		mutation.Desired.Manifest.Object = json.RawMessage(payload)
		_, err = store.Update(t.Context(), mutation)
		require.Error(t, err)
	}
	after, err := store.Get(t.Context(), created.Ref.ID)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestCandidateValidationDoesNotTreatInvalidInputAsAbsence(t *testing.T) {
	store, err := NewKubernetesStore(testAPI(), "control")
	require.NoError(t, err)
	p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
	require.NoError(t, err)
	req := testRequest()
	valid := runtime.ObjectCandidate{Kind: req.Desired.Kind, Namespace: "scope", Name: "work", Ownership: req.Desired.Ownership, Lifecycle: req.Desired.Lifecycle}
	for _, mutate := range []func(*runtime.ObjectCandidate){
		func(c *runtime.ObjectCandidate) { c.Namespace = "" },
		func(c *runtime.ObjectCandidate) { c.Kind.Version = "" },
		func(c *runtime.ObjectCandidate) {
			c.Ownership.IncarnationPolicy = runtime.IncarnationOwnershipAllowAdoption
		},
		func(c *runtime.ObjectCandidate) { c.Ownership.OwnerKey = "foreign" },
		func(c *runtime.ObjectCandidate) { c.Lifecycle = runtime.LifecycleRetain },
	} {
		candidate := valid
		mutate(&candidate)
		snapshot, err := p.ListCandidates(t.Context(), runtime.ManagedObjectQuery{Task: req.Task, Candidates: []runtime.ObjectCandidate{valid, candidate}})
		require.Error(t, err)
		require.Empty(t, snapshot.Objects)
	}
	_, err = p.ListCandidates(t.Context(), runtime.ManagedObjectQuery{})
	require.True(t, fault.Is(err, fault.InvalidArgument))
	_, err = p.ListInstances(t.Context(), runtime.InstanceQuery{})
	require.True(t, fault.Is(err, fault.InvalidArgument))
}

func (b *scriptedObservationBackend) Observe(context.Context, Assignment) (Observation, error) {
	o := b.observations[b.reads]
	b.reads++
	return o, nil
}
func (b *scriptedObservationBackend) Ensure(context.Context, Assignment) error {
	b.ensures++
	return nil
}
func (b *scriptedObservationBackend) Delete(context.Context, Assignment) error {
	b.deletes++
	return nil
}

func TestNodeRejectsInvalidObservationsBeforeEffectsAndPublication(t *testing.T) {
	valid := runtime.Instance{Ref: runtime.InstanceRef{UID: "local-instance"}}
	cases := []struct {
		name        string
		observation Observation
		code        fault.Code
	}{
		{"contradictory absence", Observation{Absent: true, Instances: []runtime.Instance{valid}}, fault.FailedPrecondition},
		{"missing instance UID", Observation{Instances: []runtime.Instance{{}}}, fault.FailedPrecondition},
		{"foreign assignment", Observation{AssignmentUID: "foreign"}, fault.Conflict},
		{"foreign version", Observation{Version: 99}, fault.Conflict},
		{"foreign task", Observation{Instances: []runtime.Instance{{Ref: valid.Ref, Task: runtime.TaskIdentity{ObjectUID: "foreign"}}}}, fault.Conflict},
		{"foreign runtime", Observation{Instances: []runtime.Instance{{Ref: runtime.InstanceRef{UID: "local", RuntimeID: "foreign"}}}}, fault.Conflict},
		{"foreign parent", Observation{Instances: []runtime.Instance{{Ref: runtime.InstanceRef{UID: "local", Parent: runtime.ObjectRef{UID: "foreign"}}}}}, fault.Conflict},
		{"duplicate instance", Observation{Instances: []runtime.Instance{valid, valid}}, fault.FailedPrecondition},
	}
	for _, tc := range cases {
		for _, stopped := range []bool{false, true} {
			for _, afterEffect := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/stopped=%t/afterEffect=%t", tc.name, stopped, afterEffect), func(t *testing.T) {
					store, err := NewKubernetesStore(testAPI(), "control")
					require.NoError(t, err)
					p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
					require.NoError(t, err)
					created, err := p.Apply(t.Context(), testRequest())
					require.NoError(t, err)
					if stopped {
						require.NoError(t, p.Delete(t.Context(), runtime.DeleteRequest{Task: testRequest().Task, Ref: created.Ref}))
					}
					before, err := store.Get(t.Context(), created.Ref.ID)
					require.NoError(t, err)
					b := &scriptedObservationBackend{observations: []Observation{tc.observation}}
					if afterEffect {
						b.observations = []Observation{{Instances: []runtime.Instance{valid}}, tc.observation}
					}
					n, err := NewNode(store, "b", &testAuthority{}, b, time.Now)
					require.NoError(t, err)
					require.True(t, fault.Is(n.Reconcile(t.Context(), created.Ref.ID), tc.code))
					if afterEffect {
						require.Equal(t, 1, b.ensures+b.deletes)
					} else {
						require.Zero(t, b.ensures+b.deletes)
					}
					after, err := store.Get(t.Context(), created.Ref.ID)
					require.NoError(t, err)
					require.Equal(t, before, after, "invalid observation must not publish or confirm cleanup")
				})
			}
		}
	}
}
