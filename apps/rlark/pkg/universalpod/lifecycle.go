package universalpod

import (
	"fmt"
	"reflect"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const CleanupFinalizer = "rlinf.io/universal-pod-cleanup"

// CurrentObservation requires evidence for this exact resource, run and desired
// generation. A stale member list cannot authorize cleanup or report success.
func CurrentObservation(pod *api.UniversalPod) bool {
	if pod == nil || pod.UID == "" || pod.Generation < 1 || pod.Status.Observation == nil {
		return false
	}
	o := pod.Status.Observation
	return o.ObjectUID == string(pod.UID) && o.ExecutionID == pod.Spec.Execution.ID &&
		o.Version == pod.Spec.Execution.Version && o.ObservedGeneration == pod.Generation
}

// TerminalRun identifies durable results independently of desired version.
func TerminalRun(pod *api.UniversalPod) bool {
	o := pod.Status.Observation
	return o != nil && o.ObjectUID == string(pod.UID) && o.ExecutionID == pod.Spec.Execution.ID && o.Terminal
}

func CleanupConfirmed(pod *api.UniversalPod) bool {
	return pod != nil && pod.Spec.Execution.Stopped && CurrentObservation(pod) &&
		pod.Status.Observation.Absent && len(pod.Status.Observation.Members) == 0
}

func Validate(pod *api.UniversalPod) error {
	if pod == nil || pod.Namespace == "" || pod.Name == "" || pod.Spec.Unit == "" {
		return fmt.Errorf("UniversalPod resource and unit identity required")
	}
	s := pod.Spec
	if s.Task.Namespace != pod.Namespace || s.Task.Name == "" || s.Task.UID == "" || s.Task.Generation < 1 {
		return fmt.Errorf("UniversalPod requires a same-namespace Task incarnation")
	}
	if s.Runtime.ID == "" || s.Runtime.Kind == "" || s.Runtime.Workload == "" || s.Runtime.Version == "" {
		return fmt.Errorf("UniversalPod runtime and workload identity required")
	}
	if s.Node.TenantID == "" || s.Node.ClusterID == "" || s.Node.ClusterUID == "" || s.Node.NodeID == "" || s.Node.NodeUID == "" {
		return fmt.Errorf("UniversalPod requires an explicit scoped node incarnation")
	}
	if s.Execution.ID == "" || s.Execution.Version < 1 {
		return fmt.Errorf("UniversalPod run identity and positive version required")
	}
	if op := s.Execution.RunOperation; op != nil && (op.ID == "" || op.PreviousID == "" || op.PreviousID == s.Execution.ID || op.RequestDigest == "") {
		return fmt.Errorf("invalid UniversalPod new-run operation")
	}
	owner := metav1.GetControllerOf(pod)
	if owner == nil || owner.APIVersion != api.GroupVersion.String() || owner.Kind != "Task" || owner.Name != s.Task.Name || string(owner.UID) != s.Task.UID {
		return fmt.Errorf("UniversalPod Task controller ownership is not proven")
	}
	return nil
}

// ValidateTransition checks desired-state writes separately from observations.
// The store must additionally enforce UID and resourceVersion preconditions.
func ValidateTransition(current, next *api.UniversalPod) error {
	if err := Validate(next); err != nil {
		return err
	}
	if current == nil || current.UID != next.UID || current.Namespace != next.Namespace || current.Name != next.Name ||
		current.Spec.Unit != next.Spec.Unit || current.Spec.Node != next.Spec.Node ||
		current.Spec.Task.Namespace != next.Spec.Task.Namespace || current.Spec.Task.Name != next.Spec.Task.Name || current.Spec.Task.UID != next.Spec.Task.UID ||
		current.Spec.Runtime.ID != next.Spec.Runtime.ID || current.Spec.Runtime.Kind != next.Spec.Runtime.Kind ||
		next.Spec.Task.Generation < current.Spec.Task.Generation {
		return fmt.Errorf("immutable UniversalPod identity or node binding changed")
	}
	c, n := current.Spec.Execution, next.Spec.Execution
	if c.ID != n.ID {
		if !CleanupConfirmed(current) || n.Stopped || n.Version != c.Version+1 || next.Spec.Task.Generation <= current.Spec.Task.Generation ||
			n.RunOperation == nil || n.RunOperation.PreviousID != c.ID || (c.RunOperation != nil && c.RunOperation.ID == n.RunOperation.ID) || !current.DeletionTimestamp.IsZero() {
			return fmt.Errorf("new run requires confirmed cleanup, a new operation and newer Task generation")
		}
		return nil
	}
	if !reflect.DeepEqual(c.RunOperation, n.RunOperation) || (c.Stopped && !n.Stopped) {
		return fmt.Errorf("a stopped run cannot resume or change its operation receipt")
	}
	if reflect.DeepEqual(current.Spec, next.Spec) {
		return nil
	}
	if n.Version != c.Version+1 {
		return fmt.Errorf("desired-state changes require the next execution version")
	}
	if TerminalRun(current) && !n.Stopped {
		return fmt.Errorf("terminal execution requires cleanup and an explicit new run")
	}
	return nil
}

func ValidateObservation(pod *api.UniversalPod, observation api.UniversalPodObservation) error {
	if pod == nil || pod.UID == "" || pod.Generation < 1 {
		return fmt.Errorf("persisted UniversalPod identity required for observations")
	}
	if observation.ObjectUID != string(pod.UID) || observation.ExecutionID != pod.Spec.Execution.ID ||
		observation.Version != pod.Spec.Execution.Version || observation.ObservedGeneration != pod.Generation || observation.ReceivedAt.IsZero() {
		return fmt.Errorf("UniversalPod observation identity or generation mismatch")
	}
	if observation.Absent && (!pod.Spec.Execution.Stopped || len(observation.Members) != 0) {
		return fmt.Errorf("authoritative absence requires a stopped run without members")
	}
	seen := make(map[string]bool, len(observation.Members))
	for _, m := range observation.Members {
		if m.ID == "" || m.Name == "" || seen[m.ID] {
			return fmt.Errorf("invalid or duplicate UniversalPod member identity")
		}
		seen[m.ID] = true
	}
	if TerminalRun(pod) && !pod.Spec.Execution.Stopped {
		previous := pod.Status.Observation
		if !observation.Terminal || observation.Phase != previous.Phase || !reflect.DeepEqual(observation.Members, previous.Members) {
			return fmt.Errorf("terminal run evidence cannot be replaced")
		}
	}
	return nil
}
