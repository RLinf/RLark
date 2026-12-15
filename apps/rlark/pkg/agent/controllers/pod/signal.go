package pod

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	kubernetesruntime "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/runtime/kubernetes"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/host"
)

const (
	containerSignalTimeout = 10 * time.Second
	containerSignalRetry   = 2 * time.Second
)

// SignalControllerConfig selects the workload owners whose ordinary non-main
// containers should receive TERM after main terminates.
type SignalControllerConfig struct {
	Enabled   bool
	OwnerKind schema.GroupVersionKind
}

func (c SignalControllerConfig) matches(owner *metav1.OwnerReference) bool {
	return c.OwnerKind.Version != "" && c.OwnerKind.Kind != "" && owner != nil &&
		owner.APIVersion == c.OwnerKind.GroupVersion().String() && owner.Kind == c.OwnerKind.Kind
}

// signalReconciler only sends TERM; Kubernetes remains the authority for results.
type signalReconciler struct {
	c      *Controller
	config SignalControllerConfig
}

func (r *signalReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	if !r.config.Enabled {
		return reconcile.Result{}, nil
	}
	logger := log.FromContext(ctx).WithValues("pod", req.NamespacedName)
	var pod corev1.Pod
	if err := r.c.LocalKubeClient.Get(ctx, req.NamespacedName, &pod); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}
	targets := r.signalTargets(&pod)
	if len(targets) == 0 {
		return reconcile.Result{}, nil
	}
	owned, err := r.ownsPod(ctx, &pod)
	if err != nil || !owned {
		return reconcile.Result{}, err
	}

	var errs []error
	for _, target := range targets {
		// Any Pod update invalidates this pass's decisions. Exec has no UID or
		// resourceVersion precondition, so a residual race still remains.
		var current corev1.Pod
		if err := r.c.LocalKubeClient.Get(ctx, req.NamespacedName, &current); err != nil {
			if client.IgnoreNotFound(err) != nil {
				errs = append(errs, err)
			}
			break
		}
		if current.UID != pod.UID || current.ResourceVersion != pod.ResourceVersion {
			break
		}
		signalCtx, cancel := context.WithTimeout(ctx, containerSignalTimeout)
		err := r.c.signalContainer(signalCtx, &current, target.Name)
		cancel()
		if err != nil {
			errs = append(errs, fmt.Errorf("signal Pod %s container %s: %w", pod.UID, target.Name, err))
			continue
		}
		logger.Info("sent SIGTERM to auxiliary container", "podUID", pod.UID, "container", target.Name)
	}
	if err := errors.Join(errs...); err != nil {
		return reconcile.Result{}, err
	}
	return reconcile.Result{RequeueAfter: containerSignalRetry}, nil
}

// signalTargets selects running ordinary containers only when this Pod may be signalled.
func (r *signalReconciler) signalTargets(pod *corev1.Pod) []corev1.ContainerStatus {
	if pod.Annotations["rlark.io/management-task-name"] == "" ||
		pod.Annotations["rlark.io/management-task-namespace"] == "" ||
		pod.Annotations["rlark.io/management-task-uid"] == "" {
		return nil
	}
	owner := metav1.GetControllerOf(pod)
	if !r.config.matches(owner) || owner.Name == "" || owner.UID == "" || pod.UID == "" ||
		pod.DeletionTimestamp != nil || pod.Spec.RestartPolicy != corev1.RestartPolicyNever {
		return nil
	}
	// PID 1 is not the container entrypoint in host or shared Pod PID namespaces.
	if pod.Spec.HostPID || (pod.Spec.ShareProcessNamespace != nil && *pod.Spec.ShareProcessNamespace) {
		return nil
	}
	mainCount := 0
	for _, container := range pod.Spec.Containers {
		if container.Name == "main" {
			mainCount++
		}
	}
	if mainCount != 1 {
		return nil
	}
	statuses := make(map[string]corev1.ContainerStatus, len(pod.Status.ContainerStatuses))
	for _, status := range pod.Status.ContainerStatuses {
		statuses[status.Name] = status
	}
	if statuses["main"].State.Terminated == nil {
		return nil
	}
	var targets []corev1.ContainerStatus
	for _, container := range pod.Spec.Containers {
		status := statuses[container.Name]
		if container.Name != "main" && status.State.Running != nil && status.ContainerID != "" {
			targets = append(targets, status)
		}
	}
	return targets
}

func (r *signalReconciler) ownsPod(ctx context.Context, pod *corev1.Pod) (bool, error) {
	key := client.ObjectKey{
		Name:      pod.Annotations["rlark.io/management-task-name"],
		Namespace: pod.Annotations["rlark.io/management-task-namespace"],
	}
	uid := pod.Annotations["rlark.io/management-task-uid"]

	// The referenced Task must have an effective claim by this Agent.
	var task rlarkv1alpha1.Task
	if err := r.c.ManagementClient.Get(ctx, key, &task); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	claimant := strings.Split(task.Annotations[host.TaskClaimantAnnotation], "/")
	if string(task.UID) != uid || !slices.Contains(task.Finalizers, host.TaskFinalizer) ||
		(len(claimant) != 2 && len(claimant) != 3) ||
		claimant[0] != r.c.ManagementNamespace || claimant[1] != r.c.AgentType {
		return false, nil
	}

	// The Pod's controller owner must belong to that same Task instance.
	root := &metav1.PartialObjectMetadata{}
	root.SetGroupVersionKind(r.config.OwnerKind)
	profile := kubernetesruntime.ObservationProfile{Root: r.config.OwnerKind}
	workload, err := profile.OwningRoot(ctx, r.c.LocalKubeClient, r.c.LocalKubeClient, pod, root)
	if err != nil || workload == nil {
		return false, err
	}
	annotations := workload.GetAnnotations()
	return workload.GetDeletionTimestamp() == nil &&
		annotations["rlark.io/management-task-name"] == task.Name &&
		annotations["rlark.io/management-task-namespace"] == task.Namespace &&
		annotations["rlark.io/management-task-uid"] == string(task.UID), nil
}
