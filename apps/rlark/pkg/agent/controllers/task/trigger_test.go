package task

import (
	"context"
	"errors"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/trigger"
)

func TestTaskDesiredStateChanged(t *testing.T) {
	newTask := func() *rlarkv1alpha1.Task {
		return &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{
			Namespace: "cluster", Name: "task", UID: "uid", Generation: 3,
			Labels:      map[string]string{"app": "ray"},
			Annotations: map[string]string{"rlark.io/x": "1"},
			Finalizers:  []string{ManagementTaskFinalizer},
		}}
	}
	cases := []struct {
		name   string
		mutate func(*rlarkv1alpha1.Task)
		want   bool
	}{
		{name: "StatusOnly", mutate: func(task *rlarkv1alpha1.Task) {
			task.Status.Phase = rlarkv1alpha1.TaskPhaseRunning
			task.Status.Message = "observed"
			task.Status.PullProgress = []rlarkv1alpha1.PullProgress{{Image: "example:v1", Status: "pulling"}}
		}, want: false},
		{name: "ResourceVersionOnly", mutate: func(task *rlarkv1alpha1.Task) { task.ResourceVersion = "99" }, want: false},
		{name: "Generation", mutate: func(task *rlarkv1alpha1.Task) { task.Generation = 4 }, want: true},
		{name: "UID", mutate: func(task *rlarkv1alpha1.Task) { task.UID = "other" }, want: true},
		{name: "DeletionTimestamp", mutate: func(task *rlarkv1alpha1.Task) {
			now := metav1.Now()
			task.DeletionTimestamp = &now
		}, want: true},
		{name: "Labels", mutate: func(task *rlarkv1alpha1.Task) { task.Labels["app"] = "pytorch" }, want: true},
		{name: "Annotations", mutate: func(task *rlarkv1alpha1.Task) { delete(task.Annotations, "rlark.io/x") }, want: true},
		{name: "Finalizers", mutate: func(task *rlarkv1alpha1.Task) { task.Finalizers = nil }, want: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			previous, current := newTask(), newTask()
			testCase.mutate(current)
			if got := taskDesiredStateChanged(previous, current); got != testCase.want {
				t.Fatalf("taskDesiredStateChanged() = %v, want %v", got, testCase.want)
			}
		})
	}
	if !taskDesiredStateChanged(nil, newTask()) || !taskDesiredStateChanged(newTask(), nil) {
		t.Fatal("a missing Task representation must be treated as a desired-state change")
	}
}

// TestDesiredTaskHandlerStatusUpdateKeepsPendingRuntimeRoot asserts a
// status-only Task Update still wakes reconciliation but does not merge a
// desired-state hint. Merging one would force full reconciliation and discard
// the pending targeted Runtime observation, so continuous control-plane status
// re-publishing could indefinitely delay reporting an observed transition.
func TestDesiredTaskHandlerStatusUpdateKeepsPendingRuntimeRoot(t *testing.T) {
	controller := NewTaskController(base.Controller{})
	key := trigger.Key{Namespace: "cluster", Name: "task"}
	root := agentruntime.ObjectRef{RuntimeID: "kubernetes", ID: "apps/v1, Kind=Deployment", Namespace: "default", Name: "task", UID: "workload-uid"}
	if got := controller.triggers.accumulator.Merge(trigger.Trigger{Key: key, Kind: trigger.RuntimeState, ObjectUID: "uid", Generation: 3, RuntimeID: "kubernetes", Root: &root}); got.Status != trigger.MergeEnqueue {
		t.Fatalf("runtime trigger merge status=%v", got.Status)
	}

	previous := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name, UID: "uid", Generation: 3}}
	current := previous.DeepCopy()
	current.ResourceVersion = "2"
	current.Status.PullProgress = []rlarkv1alpha1.PullProgress{{Image: "example:v1", Status: "pulling", Message: "waiting for image to be pulled"}}

	queue := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
	defer queue.ShutDown()
	controller.desiredTaskHandler().Update(context.Background(), event.UpdateEvent{ObjectOld: previous, ObjectNew: current}, queue)

	if queue.Len() != 1 {
		t.Fatalf("queued requests=%d, want the status update to still wake reconciliation", queue.Len())
	}
	set, ok := controller.triggers.accumulator.Take(key)
	if !ok {
		t.Fatal("pending Runtime trigger was dropped")
	}
	if set.Has(trigger.DesiredState) || set.FullReconcileRequired {
		t.Fatalf("status-only update forced full reconciliation: %#v", set)
	}
	if len(set.Roots) != 1 || set.Roots[0].UID != root.UID {
		t.Fatalf("pending Runtime roots=%#v", set.Roots)
	}
}

func TestDesiredTaskHandlerSpecUpdateRequiresFullReconcile(t *testing.T) {
	controller := NewTaskController(base.Controller{})
	key := trigger.Key{Namespace: "cluster", Name: "task"}
	previous := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name, UID: "uid", Generation: 3}}
	current := previous.DeepCopy()
	current.Generation = 4

	queue := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
	defer queue.ShutDown()
	controller.desiredTaskHandler().Update(context.Background(), event.UpdateEvent{ObjectOld: previous, ObjectNew: current}, queue)

	if queue.Len() != 1 {
		t.Fatalf("queued requests=%d, want one", queue.Len())
	}
	set, ok := controller.triggers.accumulator.Take(key)
	if !ok || !set.Has(trigger.DesiredState) || !set.FullReconcileRequired {
		t.Fatalf("desired-state trigger=%#v ok=%v", set, ok)
	}
}

func TestTriggerBridgeRedeliversHintsArrivingDuringProcessing(t *testing.T) {
	bridge := newTriggerBridge()
	key := trigger.Key{Namespace: "cluster", Name: "task"}
	first := trigger.Trigger{Key: key, Kind: trigger.RuntimeState, ObjectUID: "uid", Generation: 1, RuntimeID: "kubernetes"}
	if err := bridge.emit(first); err != nil {
		t.Fatal(err)
	}
	<-bridge.events
	if _, ok := bridge.accumulator.Take(key); !ok {
		t.Fatal("first trigger was not available")
	}
	if err := bridge.emit(trigger.Trigger{Key: key, Kind: trigger.Periodic, ObjectUID: "uid", Generation: 1, RuntimeID: "kubernetes"}); err != nil {
		t.Fatal(err)
	}
	if bridge.finish(key) {
		t.Fatal("finish unexpectedly requested a direct requeue")
	}
	event := <-bridge.events
	if event.Object.GetNamespace() != key.Namespace || event.Object.GetName() != key.Name {
		t.Fatalf("event=%#v", event)
	}
	set, ok := bridge.accumulator.Take(key)
	if !ok || !set.Has(trigger.Periodic) || !set.FullReconcileRequired {
		t.Fatalf("second trigger=%#v ok=%v", set, ok)
	}
}

func TestTriggerBridgeFinishRequestsRequeueOnChannelPressure(t *testing.T) {
	bridge := &triggerBridge{
		accumulator: trigger.NewAccumulator(trigger.Config{}),
		events:      make(chan event.GenericEvent, 1),
	}
	key := trigger.Key{Namespace: "cluster", Name: "task"}
	first := trigger.Trigger{Key: key, Kind: trigger.RuntimeState, ObjectUID: "uid", Generation: 1}
	if err := bridge.emit(first); err != nil {
		t.Fatal(err)
	}
	<-bridge.events
	if _, ok := bridge.accumulator.Take(key); !ok {
		t.Fatal("first trigger was not available")
	}
	if err := bridge.emit(trigger.Trigger{Key: key, Kind: trigger.Periodic, ObjectUID: "uid", Generation: 1}); err != nil {
		t.Fatal(err)
	}
	bridge.events <- eventForTest("occupied")
	if !bridge.finish(key) {
		t.Fatal("finish did not request a direct requeue under channel pressure")
	}
	set, ok := bridge.accumulator.Take(key)
	if !ok || !set.Has(trigger.Periodic) || !set.FullReconcileRequired {
		t.Fatalf("retained trigger=%#v ok=%v", set, ok)
	}
}

func eventForTest(name string) event.GenericEvent {
	return event.GenericEvent{Object: &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Namespace: "cluster", Name: name}}}
}

func TestTriggerBridgeChannelSaturationRetainsHintForRetry(t *testing.T) {
	bridge := newTriggerBridge()
	for range cap(bridge.events) {
		bridge.events <- eventForTest("occupied")
	}
	value := trigger.Trigger{Key: trigger.Key{Namespace: "cluster", Name: "task"}, Kind: trigger.DesiredState, ObjectUID: "uid", Generation: 1}
	if err := bridge.emit(value); !errors.Is(err, ErrTriggerBridgeSaturated) {
		t.Fatalf("emit error=%v", err)
	}
	<-bridge.events
	if err := bridge.emit(value); err != nil {
		t.Fatalf("retried emit=%v", err)
	}
	set, ok := bridge.accumulator.Take(value.Key)
	if !ok || !set.Has(trigger.DesiredState) || !set.FullReconcileRequired {
		t.Fatalf("retained trigger=%#v ok=%v", set, ok)
	}
}

func TestTriggerBridgeAccumulatorSaturationDeliversFallbackKey(t *testing.T) {
	bridge := &triggerBridge{
		accumulator: trigger.NewAccumulator(trigger.Config{MaxKeys: 1}),
		events:      make(chan event.GenericEvent, 2),
	}
	retained := trigger.Trigger{Key: trigger.Key{Namespace: "cluster", Name: "retained"}, Kind: trigger.RuntimeState}
	if err := bridge.emit(retained); err != nil {
		t.Fatal(err)
	}
	<-bridge.events

	fallback := trigger.Trigger{Key: trigger.Key{Namespace: "cluster", Name: "fallback"}, Kind: trigger.Periodic, ObjectUID: "uid", Generation: 3}
	if err := bridge.emit(fallback); err != nil {
		t.Fatalf("accumulator saturation was reported as pressure: %v", err)
	}
	got := <-bridge.events
	if got.Object.GetNamespace() != fallback.Key.Namespace || got.Object.GetName() != fallback.Key.Name {
		t.Fatalf("fallback event=%s/%s", got.Object.GetNamespace(), got.Object.GetName())
	}
	if _, ok := bridge.accumulator.Take(fallback.Key); ok {
		t.Fatal("fallback key was unexpectedly retained in the saturated accumulator")
	}
	merged := bridge.accumulator.Merge(trigger.Trigger{Key: fallback.Key, Kind: trigger.Periodic})
	if merged.Status != trigger.MergeSaturated || merged.Fallback == nil || merged.Fallback.Key != fallback.Key || !merged.Fallback.FullReconcileRequired {
		t.Fatalf("fallback contract=%#v", merged)
	}
}

func TestTriggerBridgeFallbackReportsOnlyChannelPressure(t *testing.T) {
	bridge := &triggerBridge{
		accumulator: trigger.NewAccumulator(trigger.Config{MaxKeys: 1}),
		events:      make(chan event.GenericEvent, 1),
	}
	retained := trigger.Trigger{Key: trigger.Key{Namespace: "cluster", Name: "retained"}, Kind: trigger.RuntimeState}
	if err := bridge.emit(retained); err != nil {
		t.Fatal(err)
	}
	fallback := trigger.Trigger{Key: trigger.Key{Namespace: "cluster", Name: "fallback"}, Kind: trigger.Periodic}
	if err := bridge.emit(fallback); !errors.Is(err, ErrTriggerBridgeSaturated) {
		t.Fatalf("fallback channel pressure error=%v", err)
	}
}
