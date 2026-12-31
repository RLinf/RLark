package pod

import (
	"context"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes/kubernetesobjects"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/tenantnamespace"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

// pushPodReconciler watches local K8s Pods and reports their info to management Pod CRs.
type pushPodReconciler struct {
	c *Controller
}

// Reconcile reconciles the resource.
func (r *pushPodReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	logger := log.FromContext(ctx).WithValues(
		"controller", "pod",
		"resource", "Pod",
		"namespace", req.Namespace,
		"name", req.Name,
	)
	for _, uid := range r.c.pendingDeleteUIDs(req.NamespacedName) {
		if _, err := r.deleteManagementPod(ctx, logger, uid); err != nil {
			return reconcile.Result{}, err
		}
		r.c.acknowledgeDeleteUID(req.NamespacedName, uid)
	}

	var k8sPod corev1.Pod
	if err := r.c.LocalKubeClient.Get(ctx, req.NamespacedName, &k8sPod); err != nil {
		if client.IgnoreNotFound(err) != nil {
			logger.Error(err, "failed to get local K8s Pod")
			return reconcile.Result{}, err
		}
		return reconcile.Result{}, nil
	}

	task, err := r.c.reportingTask(ctx, &k8sPod)
	if err != nil || task == nil {
		return reconcile.Result{}, err
	}
	return r.updateManagementPod(ctx, logger, r.buildRLarkPodFromK8sPod(&k8sPod, task))
}

// reportingTask verifies the management identity, placement and Kubernetes
// controller chain before projecting any local Pod into the management API.
func (c *Controller) reportingTask(ctx context.Context, pod *corev1.Pod) (*rlarkv1alpha1.Task, error) {
	a := pod.Annotations
	taskName := a[kubernetesobjects.ManagementTaskNameAnnotation]
	scope := a[kubernetesobjects.ManagementTaskNamespaceAnnotation]
	if pod.UID == "" || taskName == "" || scope == "" || scope != c.ManagementNamespace {
		return nil, nil
	}
	var task rlarkv1alpha1.Task
	if err := c.ManagementClient.Get(ctx, client.ObjectKey{Namespace: scope, Name: taskName}, &task); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	uid := a[kubernetesobjects.ManagementTaskUIDAnnotation]
	if task.UID == "" || (uid != "" && uid != string(task.UID)) {
		return nil, nil
	}

	// Old workloads can remain visible during the maintenance window. The
	// UID-bound root below is required in the shared namespace as well.
	if pod.Namespace != apis.Namespace {
		id := tenant.IDOf(&task)
		name, err := tenant.WorkloadNamespace(id)
		if err != nil {
			return nil, err
		}
		if pod.Namespace != name {
			return nil, nil
		}
		if _, err := tenantnamespace.Verify(ctx, c.LocalKubeClient, id); err != nil {
			return nil, err
		}
	}
	root, err := c.podWorkload(ctx, pod)
	if err != nil || root == nil {
		return nil, err
	}
	owner := root.GetAnnotations()
	if root.GetName() != task.Name || owner[kubernetesobjects.ManagementTaskNameAnnotation] != task.Name ||
		owner[kubernetesobjects.ManagementTaskNamespaceAnnotation] != task.Namespace ||
		owner[kubernetesobjects.ManagementTaskUIDAnnotation] != string(task.UID) {
		return nil, nil
	}
	return &task, nil
}

// podWorkload follows only the workload controller paths RLark supports. Every
// reference must identify a live object of the recorded UID in the Pod namespace.
func (c *Controller) podWorkload(ctx context.Context, pod *corev1.Pod) (client.Object, error) {
	ref := metav1.GetControllerOf(pod)
	if ref == nil || ref.Name == "" || ref.UID == "" {
		return nil, nil
	}
	if ref.APIVersion == appsv1.SchemeGroupVersion.String() && ref.Kind == "ReplicaSet" {
		var rs appsv1.ReplicaSet
		if err := c.LocalKubeClient.Get(ctx, client.ObjectKey{Namespace: pod.Namespace, Name: ref.Name}, &rs); err != nil {
			return nil, client.IgnoreNotFound(err)
		}
		if rs.UID != ref.UID {
			return nil, nil
		}
		ref = metav1.GetControllerOf(&rs)
		if ref == nil || ref.Name == "" || ref.UID == "" || ref.APIVersion != appsv1.SchemeGroupVersion.String() || ref.Kind != "Deployment" {
			return nil, nil
		}
		return c.readPodController(ctx, pod.Namespace, ref, &appsv1.Deployment{})
	}
	switch {
	case ref.APIVersion == appsv1.SchemeGroupVersion.String() && ref.Kind == "StatefulSet":
		return c.readPodController(ctx, pod.Namespace, ref, &appsv1.StatefulSet{})
	case ref.APIVersion == appsv1.SchemeGroupVersion.String() && ref.Kind == "DaemonSet":
		return c.readPodController(ctx, pod.Namespace, ref, &appsv1.DaemonSet{})
	case ref.APIVersion == batchv1.SchemeGroupVersion.String() && ref.Kind == "Job":
		return c.readPodController(ctx, pod.Namespace, ref, &batchv1.Job{})
	default:
		return nil, nil
	}
}

func (c *Controller) readPodController(ctx context.Context, namespace string, ref *metav1.OwnerReference, obj client.Object) (client.Object, error) {
	if err := c.LocalKubeClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: ref.Name}, obj); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if obj.GetUID() != ref.UID {
		return nil, nil
	}
	return obj, nil
}

func validateManagementPodIdentity(existing, desired *rlarkv1alpha1.Pod) error {
	// A same-name object with no RLark identity cannot be proven to be ours.
	if existing.Labels[rlarkv1alpha1.PodLabelLocalPodUID] == "" &&
		existing.Labels[rlarkv1alpha1.PodLabelTaskUID] == "" && metav1.GetControllerOf(existing) == nil &&
		existing.Spec.PodName == "" && existing.Spec.TaskName == "" && len(existing.Annotations) == 0 {
		return apierrors.NewConflict(rlarkv1alpha1.Resource("pods"), existing.Name, fmt.Errorf("existing Pod has no authoritative RLark identity"))
	}
	checks := []struct{ name, got, want string }{
		{"object name", existing.Name, desired.Name},
		{"local Pod UID", existing.Labels[rlarkv1alpha1.PodLabelLocalPodUID], desired.Labels[rlarkv1alpha1.PodLabelLocalPodUID]},
		{"local Pod namespace", existing.Labels[rlarkv1alpha1.PodLabelLocalPodNamespace], desired.Labels[rlarkv1alpha1.PodLabelLocalPodNamespace]},
		{"Task UID", existing.Labels[rlarkv1alpha1.PodLabelTaskUID], desired.Labels[rlarkv1alpha1.PodLabelTaskUID]},
		{"agent scope", existing.Labels[rlarkv1alpha1.PodLabelAgentScope], desired.Labels[rlarkv1alpha1.PodLabelAgentScope]},
		{"spec local Pod name", existing.Spec.PodName, desired.Spec.PodName},
		{"spec local Pod namespace", existing.Spec.PodNamespace, desired.Spec.PodNamespace},
		{"spec Task name", existing.Spec.TaskName, desired.Spec.TaskName},
		{"spec Task namespace", existing.Spec.TaskNamespace, desired.Spec.TaskNamespace},
	}
	// The name labels are deliberately absent. They hold a digest of a name
	// whose stored form changed, so an object written before the change carries
	// the name verbatim while the desired object carries its digest. Comparing
	// them would report a conflict for every such object and stop the agent from
	// ever updating it again. The same names are compared through the spec
	// fields above, which are authoritative and were never rewritten.
	for _, check := range checks {
		if check.got != "" && check.want != "" && check.got != check.want {
			return apierrors.NewConflict(rlarkv1alpha1.Resource("pods"), existing.Name, fmt.Errorf("%s is %q, not %q", check.name, check.got, check.want))
		}
	}
	existingOwner, desiredOwner := metav1.GetControllerOf(existing), metav1.GetControllerOf(desired)
	if existingOwner != nil && (desiredOwner == nil || existingOwner.APIVersion != desiredOwner.APIVersion || existingOwner.UID != desiredOwner.UID || existingOwner.Kind != desiredOwner.Kind || existingOwner.Name != desiredOwner.Name) {
		return apierrors.NewConflict(rlarkv1alpha1.Resource("pods"), existing.Name, fmt.Errorf("controller owner does not match reporting Task"))
	}
	return nil
}

// extractAliases extracts aliases from a K8s Pod.
func extractAliases(k8sPod *corev1.Pod) []string {
	annotation := k8sPod.Annotations[rlarkv1alpha1.PodAliasesAnnotation]
	if annotation == "" {
		return nil
	}
	var aliases []string
	for _, alias := range strings.Split(annotation, ",") {
		if alias = strings.TrimSpace(alias); alias != "" {
			aliases = append(aliases, alias)
		}
	}
	return aliases
}

func extractInstanceIndex(pod *corev1.Pod) string {
	owner := metav1.GetControllerOf(pod)
	if owner == nil {
		return ""
	}
	var value string
	switch {
	case owner.APIVersion == appsv1.SchemeGroupVersion.String() && owner.Kind == "StatefulSet":
		value = pod.Labels[appsv1.PodIndexLabel]
		// Older Kubernetes versions omit the index label; StatefulSet Pod names end in the ordinal.
		if value == "" && strings.HasPrefix(pod.Name, owner.Name+"-") {
			value = strings.TrimPrefix(pod.Name, owner.Name+"-")
		}
	case owner.APIVersion == batchv1.SchemeGroupVersion.String() && owner.Kind == "Job":
		value = pod.Annotations[batchv1.JobCompletionIndexAnnotation]
	default:
		return ""
	}
	index, err := strconv.ParseUint(value, 10, 31)
	if err != nil {
		return ""
	}
	return strconv.FormatUint(index, 10)
}

func (r *pushPodReconciler) buildRLarkPodFromK8sPod(k8sPod *corev1.Pod, task *rlarkv1alpha1.Task) *rlarkv1alpha1.Pod {
	taskName, taskNamespace, taskUID := task.Name, task.Namespace, string(task.UID)
	phase := convertK8sPodPhase(k8sPod.Status.Phase)
	message := k8sPod.Status.Message
	// A K8s Pod can be phase=Running while its main container (the container
	// named "main") is stuck in CrashLoopBackOff. Surface that as Failed on
	// the management Pod CR so operators see the failure immediately instead
	// of a misleading Running/Pending, and the UI tooltip can show the
	// waiting message. Only override when the pod has not already Succeeded.
	if clMsg, crashed := mainContainerCrashLoopMessage(k8sPod); crashed && phase != rlarkv1alpha1.PodPhaseSucceeded {
		phase = rlarkv1alpha1.PodPhaseFailed
		message = clMsg
	}

	podSpec := rlarkv1alpha1.PodSpec{
		TaskNamespace: taskNamespace,
		TaskName:      taskName,
		PodNamespace:  k8sPod.Namespace,
		PodName:       k8sPod.Name,
		Aliases:       extractAliases(k8sPod),
	}
	// Domain is read from pod annotation set by task pull controller
	if domain := k8sPod.Annotations["rlark.io/management-task-domain"]; domain != "" {
		podSpec.Domain = domain
	}

	podStatus := rlarkv1alpha1.PodStatus{
		Phase:   phase,
		Node:    k8sPod.Spec.NodeName,
		IP:      k8sPod.Status.PodIP,
		Message: message,
	}

	// Labels enable lookup by k8s pod name/namespace (e.g. for deletion when only the
	// pod name is available, not the UID). Names can be longer than a label value
	// allows, so name-derived values are recorded through utils.ParentLabelValue;
	// the exact names stay in the Pod spec and, in the same shape every other
	// resource uses, in the annotation paired with each name label.
	labels := map[string]string{
		rlarkv1alpha1.PodLabelLocalPodName:      utils.ParentLabelValue(k8sPod.Name),
		rlarkv1alpha1.PodLabelLocalPodNamespace: k8sPod.Namespace,
		rlarkv1alpha1.PodLabelLocalPodUID:       string(k8sPod.UID),
		rlarkv1alpha1.PodLabelTaskName:          utils.ParentLabelValue(taskName),
		rlarkv1alpha1.PodLabelTaskUID:           taskUID,
		rlarkv1alpha1.PodLabelAgentScope:        r.c.ManagementNamespace,
	}
	annotations := map[string]string{
		utils.ParentNameAnnotation(rlarkv1alpha1.PodLabelLocalPodName): k8sPod.Name,
		utils.ParentNameAnnotation(rlarkv1alpha1.PodLabelTaskName):     taskName,
	}
	if podSpec.Domain != "" {
		annotations[utils.ParentNameAnnotation(rlarkv1alpha1.PodLabelDomain)] = podSpec.Domain
	}
	if index := extractInstanceIndex(k8sPod); index != "" {
		labels[rlarkv1alpha1.PodLabelInstanceIndex] = index
	}
	mgmtPod := &rlarkv1alpha1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:        string(k8sPod.UID),
			Namespace:   r.c.ManagementNamespace,
			Labels:      labels,
			Annotations: annotations,
		},
		Spec:   podSpec,
		Status: podStatus,
	}

	tenant.Inherit(task, mgmtPod)
	mgmtPod.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: rlarkv1alpha1.GroupVersion.String(), Kind: "Task", Name: task.Name, UID: task.UID, Controller: ptr.To(true),
	}}
	return mgmtPod
}

func (r *pushPodReconciler) updateManagementPod(ctx context.Context, logger logr.Logger, desiredPod *rlarkv1alpha1.Pod) (reconcile.Result, error) {
	var mgmtPod rlarkv1alpha1.Pod
	err := r.c.ManagementClient.Get(ctx, types.NamespacedName{Name: desiredPod.Name, Namespace: desiredPod.Namespace}, &mgmtPod)
	if err != nil && client.IgnoreNotFound(err) != nil {
		logger.Error(err, "failed to get management Pod")
		return reconcile.Result{}, err
	}

	if err != nil {
		// Create — status subresource is dropped by API server on Create,
		// so we must call Status().Update afterwards.
		logger.Info("creating Pod on management cluster")
		if err := r.c.ManagementClient.Create(ctx, desiredPod); err != nil {
			logger.Error(err, "failed to create management Pod")
			return reconcile.Result{}, err
		}
		mgmtPod := desiredPod.DeepCopy()
		mgmtPod.Status = desiredPod.Status
		if err := r.c.ManagementClient.Status().Update(ctx, mgmtPod); err != nil {
			logger.Error(err, "failed to set management Pod status after create")
			return reconcile.Result{}, err
		}
		return reconcile.Result{}, nil
	}
	if err := validateManagementPodIdentity(&mgmtPod, desiredPod); err != nil {
		return reconcile.Result{}, err
	}

	labels := convergeMetadata(mgmtPod.Labels, desiredPod.Labels, podManagedLabelKeys)
	annotations := convergeMetadata(mgmtPod.Annotations, desiredPod.Annotations, nil)
	ownerReferences := convergeControllerOwner(mgmtPod.OwnerReferences, desiredPod.OwnerReferences)
	if !reflect.DeepEqual(mgmtPod.Labels, labels) || !reflect.DeepEqual(mgmtPod.Annotations, annotations) ||
		!reflect.DeepEqual(mgmtPod.OwnerReferences, ownerReferences) || !reflect.DeepEqual(mgmtPod.Spec, desiredPod.Spec) {
		original := mgmtPod.DeepCopy()
		mgmtPod.Labels = labels
		mgmtPod.Annotations = annotations
		mgmtPod.OwnerReferences = ownerReferences
		mgmtPod.Spec = desiredPod.Spec
		if err := r.c.ManagementClient.Patch(ctx, &mgmtPod, client.MergeFrom(original)); err != nil {
			logger.Error(err, "failed to update management Pod")
			return reconcile.Result{}, err
		}
	}

	if !reflect.DeepEqual(mgmtPod.Status, desiredPod.Status) {
		original := mgmtPod.DeepCopy()
		mgmtPod.Status = desiredPod.Status
		if err := r.c.ManagementClient.Status().Patch(ctx, &mgmtPod, client.MergeFrom(original)); err != nil {
			logger.Error(err, "failed to update management Pod status")
			return reconcile.Result{}, err
		}
	}

	logger.V(1).Info("management Pod reported successfully")
	return reconcile.Result{}, nil
}

func (r *pushPodReconciler) deleteManagementPod(ctx context.Context, logger logr.Logger, uid types.UID) (reconcile.Result, error) {
	var candidate rlarkv1alpha1.Pod
	key := types.NamespacedName{Name: string(uid), Namespace: r.c.ManagementNamespace}
	if err := r.c.ManagementClient.Get(ctx, key, &candidate); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}
	if candidate.Labels[rlarkv1alpha1.PodLabelLocalPodUID] != string(uid) ||
		candidate.Labels[rlarkv1alpha1.PodLabelAgentScope] != r.c.ManagementNamespace {
		return reconcile.Result{}, nil
	}
	if err := r.c.ManagementClient.Delete(ctx, &candidate); err != nil && client.IgnoreNotFound(err) != nil {
		logger.Error(err, "failed to delete management Pod", "managementPodName", candidate.Name)
		return reconcile.Result{}, err
	}
	return reconcile.Result{}, nil
}

func convertK8sPodPhase(phase corev1.PodPhase) rlarkv1alpha1.PodPhase {
	switch phase {
	case corev1.PodPending:
		return rlarkv1alpha1.PodPhasePending
	case corev1.PodRunning:
		return rlarkv1alpha1.PodPhaseRunning
	case corev1.PodSucceeded:
		return rlarkv1alpha1.PodPhaseSucceeded
	case corev1.PodFailed:
		return rlarkv1alpha1.PodPhaseFailed
	default:
		return rlarkv1alpha1.PodPhaseUnknown
	}
}

var podManagedLabelKeys = []string{
	rlarkv1alpha1.PodLabelTaskName,
	rlarkv1alpha1.PodLabelTaskUID,
	rlarkv1alpha1.PodLabelLocalPodName,
	rlarkv1alpha1.PodLabelLocalPodNamespace,
	rlarkv1alpha1.PodLabelLocalPodUID,
	rlarkv1alpha1.PodLabelAgentScope,
	rlarkv1alpha1.PodLabelInstanceIndex,
}

func convergeMetadata(existing, managed map[string]string, managedKeys []string) map[string]string {
	if existing == nil && managed == nil {
		return nil
	}
	merged := make(map[string]string, len(existing)+len(managed))
	for key, value := range existing {
		merged[key] = value
	}
	for _, key := range managedKeys {
		delete(merged, key)
	}
	for key, value := range managed {
		if value == "" {
			delete(merged, key)
		} else {
			merged[key] = value
		}
	}
	return merged
}

func convergeControllerOwner(existing, desired []metav1.OwnerReference) []metav1.OwnerReference {
	owners := make([]metav1.OwnerReference, 0, len(existing)+len(desired))
	for _, owner := range existing {
		if owner.Controller == nil || !*owner.Controller {
			owners = append(owners, owner)
		}
	}
	owners = append(owners, desired...)
	if len(owners) == 0 {
		return nil
	}
	return owners
}

// mainContainerCrashLoopMessage inspects the workload's main container (the
// container named "main") of a K8s Pod. When it is in the CrashLoopBackOff
// waiting state, it returns the waiting message (falling back to the reason)
// and true so the management Pod CR can be surfaced as Failed. This augments
// the raw pod phase: a Pod can be phase=Running while its main container is
// stuck in CrashLoopBackOff.
func mainContainerCrashLoopMessage(k8sPod *corev1.Pod) (string, bool) {
	for _, cs := range k8sPod.Status.ContainerStatuses {
		if cs.Name != "main" {
			continue
		}
		if waiting := cs.State.Waiting; waiting != nil && waiting.Reason == "CrashLoopBackOff" {
			msg := waiting.Message
			if msg == "" {
				msg = waiting.Reason
			}
			return msg, true
		}
	}
	return "", false
}
