package node

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes/kubernetesobjects"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodemetadata"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// Constants used by the package.
const (
	AgentVersion      = "0.1.0"
	HeartbeatInterval = 30 * time.Second

	nodeEnabledLabel       = nodemetadata.Enabled
	nodeUnschedulableLabel = nodemetadata.Unschedulable
)

func activeManagementAnnotations(management map[string]string) map[string]string {
	merged := make(map[string]string, len(management))
	for key, value := range management {
		// Only this discovery lifecycle marker belongs to this writer. Legacy
		// mixed metadata cannot be safely classified by prefix and is preserved.
		if key != nodeStaleSinceAnnotation {
			merged[key] = value
		}
	}
	return merged
}

// pushNodeReconciler watches local K8s Nodes and reports their info to management Node CRs.
type pushNodeReconciler struct {
	c *Controller
}

// Reconcile reconciles the resource.
func (r *pushNodeReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	logger := log.FromContext(ctx).WithValues(
		"controller", "node",
		"resource", "Node",
		"namespace", req.Namespace,
		"name", req.Name,
	)

	var k8sNode corev1.Node
	if err := r.c.LocalKubeClient.Get(ctx, types.NamespacedName{Name: req.Name}, &k8sNode); err != nil {
		if client.IgnoreNotFound(err) != nil {
			logger.Error(err, "failed to get local K8s Node")
			return reconcile.Result{RequeueAfter: HeartbeatInterval}, err
		}
		logger.Info("local K8s Node not found, waiting")
		return reconcile.Result{RequeueAfter: HeartbeatInterval}, nil
	}

	if k8sNode.Labels[nodeEnabledLabel] != "true" {
		logger.Info("skipping unmanaged local Kubernetes Node")
		return reconcile.Result{}, nil
	}

	var podList corev1.PodList
	localCachedClient := r.c.LocalKubeCachedClient
	if localCachedClient == nil {
		localCachedClient = r.c.LocalKubeClient
	}
	if err := localCachedClient.List(ctx, &podList, client.MatchingFields{podNodeNameField: k8sNode.Name}); err != nil {
		logger.Error(err, "failed to list local Pods for node resource usage")
		return reconcile.Result{RequeueAfter: HeartbeatInterval}, err
	}

	desiredNode := r.buildRLarkNodeFromK8sNode(&k8sNode, podList.Items)
	storage, err := r.nodeStorageStatus(ctx, k8sNode.Name)
	storageCollected := err == nil && storage != nil
	if err != nil {
		logger.Error(err, "failed to get kubelet storage stats")
	} else {
		desiredNode.Status.Storage = storage
	}
	return r.updateManagementNode(ctx, logger, desiredNode, storageCollected)
}

func (r *pushNodeReconciler) buildRLarkNodeFromK8sNode(k8sNode *corev1.Node, pods []corev1.Pod) *rlarkv1alpha1.Node {
	// The full native map belongs only in Status. Management metadata receives
	// a finite discovery-owned index set, never a prefix-based import.
	observedLabels := make(map[string]string, len(k8sNode.Labels)+1)
	for k, v := range k8sNode.Labels {
		observedLabels[k] = v
	}
	systemLabels := nodemetadata.DiscoveryLabels(k8sNode.Labels, r.c.AgentType)

	annotations := make(map[string]string)
	for k, v := range k8sNode.Annotations {
		if k != nodeLabelsOwnerAnnotation && k != nodeAnnotationsOwnerAnnotation {
			annotations[k] = v
		}
	}

	cordoned := k8sNode.Spec.Unschedulable
	requested := requestedResourcesForNode(k8sNode.Name, pods)
	return &rlarkv1alpha1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:      k8sNode.Name,
			Namespace: r.c.ManagementNamespace,
			Labels:    systemLabels,
		},
		Status: rlarkv1alpha1.NodeStatus{
			KubernetesNodeUID:       k8sNode.UID,
			KubernetesReady:         kubernetesReady(k8sNode),
			KubernetesCordoned:      &cordoned,
			DiskPressure:            diskPressure(k8sNode),
			Capacity:                k8sNode.Status.Capacity,
			Allocatable:             k8sNode.Status.Allocatable,
			Used:                    requested,
			CapabilitySnapshot:      capabilitySnapshot(k8sNode, r.c.AgentType, requested),
			Addresses:               k8sNode.Status.Addresses,
			ObservedNodeLabels:      observedLabels,
			ObservedNodeAnnotations: annotations,
			NodeInfo: rlarkv1alpha1.NodeInfo{
				Architecture:    k8sNode.Status.NodeInfo.Architecture,
				KernelVersion:   k8sNode.Status.NodeInfo.KernelVersion,
				OperatingSystem: k8sNode.Status.NodeInfo.OperatingSystem,
				AgentVersion:    AgentVersion,
			},
			ActiveWorkloads: activeWorkloadSummary(pods),
		},
	}
}

type nodeFSStats struct {
	CapacityBytes  *uint64 `json:"capacityBytes"`
	UsedBytes      *uint64 `json:"usedBytes"`
	AvailableBytes *uint64 `json:"availableBytes"`
}

type nodeStatsSummary struct {
	Node struct {
		FS      *nodeFSStats `json:"fs"`
		Runtime *struct {
			ImageFS *nodeFSStats `json:"imageFs"`
		} `json:"runtime"`
	} `json:"node"`
}

func (r *pushNodeReconciler) nodeStorageStatus(ctx context.Context, nodeName string) (*rlarkv1alpha1.NodeStorageStatus, error) {
	if r.c.LocalKubeHTTP == nil || r.c.LocalKubeAPIHost == "" {
		return nil, nil
	}
	endpoint, err := url.JoinPath(r.c.LocalKubeAPIHost, "api", "v1", "nodes", nodeName, "proxy", "stats", "summary")
	if err != nil {
		return nil, fmt.Errorf("build stats summary URL: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create stats summary request: %w", err)
	}
	resp, err := r.c.LocalKubeHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request stats summary: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("request stats summary: %s", resp.Status)
	}
	var summary nodeStatsSummary
	if err := json.NewDecoder(resp.Body).Decode(&summary); err != nil {
		return nil, fmt.Errorf("decode stats summary: %w", err)
	}

	filesystems := []*nodeFSStats{summary.Node.FS}
	if summary.Node.Runtime != nil {
		filesystems = append(filesystems, summary.Node.Runtime.ImageFS)
	}

	storage := &rlarkv1alpha1.NodeStorageStatus{}
	seen := make(map[[2]uint64]struct{})
	collected := false
	for _, fs := range filesystems {
		if fs == nil || fs.CapacityBytes == nil || fs.AvailableBytes == nil {
			continue
		}

		// nodefs and imagefs can refer to the same underlying filesystem. In
		// that case their capacity and available bytes are identical, so only
		// count the filesystem once. A dedicated containerd image filesystem
		// is aggregated with nodefs instead.
		identity := [2]uint64{*fs.CapacityBytes, *fs.AvailableBytes}
		if _, exists := seen[identity]; exists {
			continue
		}
		seen[identity] = struct{}{}

		capacity := int64(*fs.CapacityBytes)
		available := int64(*fs.AvailableBytes)
		used := capacity - available
		if fs.UsedBytes != nil {
			used = int64(*fs.UsedBytes)
		}
		storage.CapacityBytes += capacity
		storage.UsedBytes += used
		storage.AvailableBytes += available
		collected = true
	}
	if !collected {
		return nil, nil
	}
	return storage, nil
}

func kubernetesReady(node *corev1.Node) *bool {
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			ready := condition.Status == corev1.ConditionTrue
			return &ready
		}
	}
	return nil
}

func activeWorkloadSummary(pods []corev1.Pod) rlarkv1alpha1.NodeWorkloadSummary {
	summary := rlarkv1alpha1.NodeWorkloadSummary{}
	for i := range pods {
		switch pods[i].Status.Phase {
		case corev1.PodSucceeded, corev1.PodFailed:
			continue
		case corev1.PodPending:
			summary.Pending++
		case corev1.PodRunning:
			summary.Running++
		default:
			summary.Stopping++
		}
		summary.Total++
		if isRLarkManagedPod(&pods[i]) {
			summary.RLarkManaged++
		}
	}
	return summary
}

// isRLarkManagedPod returns true when the Pod carries the RLark
// task-management annotations that identify it as belonging to an RLark Task.
func isRLarkManagedPod(pod *corev1.Pod) bool {
	if pod.Annotations == nil {
		return false
	}
	_, hasName := pod.Annotations[kubernetesobjects.ManagementTaskNameAnnotation]
	_, hasUID := pod.Annotations[kubernetesobjects.ManagementTaskUIDAnnotation]
	return hasName && hasUID
}

func diskPressure(node *corev1.Node) *bool {
	for _, condition := range node.Status.Conditions {
		if condition.Type != corev1.NodeDiskPressure {
			continue
		}
		switch condition.Status {
		case corev1.ConditionTrue:
			pressure := true
			return &pressure
		case corev1.ConditionFalse:
			pressure := false
			return &pressure
		default:
			return nil
		}
	}
	return nil
}

// requestedResourcesForNode reports resources reserved by active Pods. Kubernetes
// does not expose actual node utilization on the Node object; summed Pod requests
// are the stable, scheduler-relevant allocation value. High-frequency utilization
// belongs in a monitoring system and must not rewrite Node status.
func capabilitySnapshot(node *corev1.Node, agentType string, requested corev1.ResourceList) rlarkv1alpha1.NodeCapabilitySnapshot {
	return rlarkv1alpha1.NodeCapabilitySnapshot{
		Runtime: rlarkv1alpha1.NodeRuntimeCapability{
			Type:    rlarkv1alpha1.AgentType(agentType),
			Version: node.Status.NodeInfo.ContainerRuntimeVersion,
			// The Job scheduler compares this list with Task.spec.workload.kind, so
			// advertise the task workload contracts this Agent executes rather than
			// the Kubernetes carrier kind.
			WorkloadKinds: []string{taskapi.WorkloadTypeRay},
		},
		Network: rlarkv1alpha1.NodeNetworkCapability{
			HostNetwork: true,
		},
		Devices: nodeDeviceCapabilities(node.Status.Capacity, node.Status.Allocatable, requested),
	}
}

func nodeDeviceCapabilities(capacity, allocatable, requested corev1.ResourceList) []rlarkv1alpha1.NodeDeviceCapability {
	devices := make([]rlarkv1alpha1.NodeDeviceCapability, 0)
	for name, total := range capacity {
		if !isExtendedResource(name) {
			continue
		}
		available := allocatable[name]
		available.Sub(requested[name])
		if available.Sign() < 0 {
			available.Set(0)
		}
		devices = append(devices, rlarkv1alpha1.NodeDeviceCapability{
			Category:  string(name),
			Count:     int32(total.Value()),
			Available: int32(available.Value()),
		})
	}
	return devices
}

func isExtendedResource(name corev1.ResourceName) bool {
	return strings.Contains(string(name), "/") && !strings.HasPrefix(string(name), "kubernetes.io/")
}

func requestedResourcesForNode(nodeName string, pods []corev1.Pod) corev1.ResourceList {
	used := corev1.ResourceList{}
	for i := range pods {
		pod := &pods[i]
		if pod.Spec.NodeName != nodeName || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}

		podRequests := corev1.ResourceList{}
		for _, container := range pod.Spec.Containers {
			addResourceList(podRequests, container.Resources.Requests)
		}

		// Init containers run sequentially, so their contribution is the maximum
		// request for each resource rather than the sum of all init containers.
		initMaximum := corev1.ResourceList{}
		for _, container := range pod.Spec.InitContainers {
			for name, quantity := range container.Resources.Requests {
				current := initMaximum[name]
				if quantity.Cmp(current) > 0 {
					initMaximum[name] = quantity.DeepCopy()
				}
			}
		}
		for name, quantity := range initMaximum {
			current := podRequests[name]
			if quantity.Cmp(current) > 0 {
				podRequests[name] = quantity.DeepCopy()
			}
		}
		addResourceList(podRequests, pod.Spec.Overhead)
		addResourceList(used, podRequests)
	}
	return used
}

func addResourceList(target, values corev1.ResourceList) {
	for name, quantity := range values {
		current := target[name]
		current.Add(quantity)
		target[name] = current
	}
}

func (r *pushNodeReconciler) updateManagementNode(ctx context.Context, logger logr.Logger, desiredNode *rlarkv1alpha1.Node, storageCollected bool) (reconcile.Result, error) {
	var clusters rlarkv1alpha1.ClusterList
	if err := r.c.ManagementClient.List(ctx, &clusters); err != nil {
		return reconcile.Result{}, fmt.Errorf("resolve discovery scope: %w", err)
	}
	scope, err := nodemetadata.ClusterForNamespace(clusters.Items, desiredNode.Namespace)
	if err != nil {
		return reconcile.Result{}, err
	}
	// Scope comes from the authenticated management API, never native labels.
	tenant.Inherit(scope, desiredNode)
	if err := nodemetadata.ValidateKubernetesScope(desiredNode, scope); err != nil {
		return reconcile.Result{}, err
	}
	desiredNode.Labels[rlarkv1alpha1.LabelClusterID] = scope.Name
	var mgmtNode rlarkv1alpha1.Node
	err = r.c.ManagementClient.Get(ctx, types.NamespacedName{Name: desiredNode.Name, Namespace: desiredNode.Namespace}, &mgmtNode)
	if err != nil && client.IgnoreNotFound(err) != nil {
		logger.Error(err, "failed to get management Node")
		return reconcile.Result{RequeueAfter: HeartbeatInterval}, err
	}

	if err != nil {
		logger.Info("creating Node on management cluster")
		if err := r.c.ManagementClient.Create(ctx, desiredNode); err != nil {
			logger.Error(err, "failed to create management Node")
			return reconcile.Result{RequeueAfter: HeartbeatInterval}, err
		}
		return reconcile.Result{RequeueAfter: HeartbeatInterval}, nil
	}

	if !mgmtNode.DeletionTimestamp.IsZero() {
		return reconcile.Result{RequeueAfter: HeartbeatInterval}, nil
	}
	if err := nodemetadata.ValidateKubernetesScope(&mgmtNode, scope); err != nil {
		return reconcile.Result{}, err
	}
	// Preserve every other writer's fields. UID and version preconditions fence
	// the patch against deletion/recreation and concurrent metadata edits.
	beforeMetadata := mgmtNode.DeepCopy()
	mgmtNode.Annotations = activeManagementAnnotations(mgmtNode.Annotations)
	mgmtNode.Labels = mergeSystemLabels(mgmtNode.Labels, desiredNode.Labels)
	mgmtNode.Labels[rlarkv1alpha1.LabelClusterID] = scope.Name
	metadataPatch := client.MergeFromWithOptions(beforeMetadata, client.MergeFromWithOptimisticLock{})
	metadataData, err := metadataPatch.Data(&mgmtNode)
	if err != nil {
		return reconcile.Result{RequeueAfter: HeartbeatInterval}, err
	}
	var metadataBody map[string]any
	if err := json.Unmarshal(metadataData, &metadataBody); err != nil {
		return reconcile.Result{RequeueAfter: HeartbeatInterval}, err
	}
	metadata, ok := metadataBody["metadata"].(map[string]any)
	if !ok {
		return reconcile.Result{RequeueAfter: HeartbeatInterval}, fmt.Errorf("node discovery patch has no metadata preconditions")
	}
	metadata["uid"] = mgmtNode.UID
	metadataData, err = json.Marshal(metadataBody)
	if err != nil {
		return reconcile.Result{RequeueAfter: HeartbeatInterval}, err
	}
	if err := r.c.ManagementClient.Patch(ctx, &mgmtNode, client.RawPatch(types.MergePatchType, metadataData)); err != nil {
		logger.Error(err, "failed to patch management Node discovery metadata")
		return reconcile.Result{RequeueAfter: HeartbeatInterval}, err
	}

	beforeStatus := mgmtNode.DeepCopy()
	mgmtNode.Status.KubernetesNodeUID = desiredNode.Status.KubernetesNodeUID
	// LastHeartbeatTime is deliberately not written here. Liveness is decided
	// by the control plane from the heartbeat Lease, read through a single
	// clock; a timestamp each agent stamps with its own clock would compete
	// with that decision and make skew look like liveness.
	mgmtNode.Status.KubernetesReady = desiredNode.Status.KubernetesReady
	mgmtNode.Status.KubernetesCordoned = desiredNode.Status.KubernetesCordoned
	mgmtNode.Status.NodeInfo = desiredNode.Status.NodeInfo
	mgmtNode.Status.Addresses = desiredNode.Status.Addresses
	mgmtNode.Status.DiskPressure = desiredNode.Status.DiskPressure
	mgmtNode.Status.Capacity = desiredNode.Status.Capacity
	mgmtNode.Status.Allocatable = desiredNode.Status.Allocatable
	mgmtNode.Status.Used = desiredNode.Status.Used
	mgmtNode.Status.CapabilitySnapshot = desiredNode.Status.CapabilitySnapshot
	mgmtNode.Status.ObservedNodeLabels = desiredNode.Status.ObservedNodeLabels
	mgmtNode.Status.ObservedNodeAnnotations = desiredNode.Status.ObservedNodeAnnotations
	mgmtNode.Status.ActiveWorkloads = desiredNode.Status.ActiveWorkloads
	if storageCollected {
		mgmtNode.Status.Storage = desiredNode.Status.Storage
	}
	// Use an explicit replacement for annotations so observed-empty remains {},
	// rather than disappearing through omitempty or retaining removed map keys.
	statusPatch := client.MergeFromWithOptions(beforeStatus, client.MergeFromWithOptimisticLock{})
	data, err := statusPatch.Data(&mgmtNode)
	if err != nil {
		return reconcile.Result{RequeueAfter: HeartbeatInterval}, err
	}
	var body map[string]any
	if err := json.Unmarshal(data, &body); err != nil {
		return reconcile.Result{RequeueAfter: HeartbeatInterval}, err
	}
	metadata, ok = body["metadata"].(map[string]any)
	if !ok {
		return reconcile.Result{RequeueAfter: HeartbeatInterval}, fmt.Errorf("node observation patch has no metadata preconditions")
	}
	metadata["uid"] = mgmtNode.UID
	status, _ := body["status"].(map[string]any)
	if status == nil {
		status = map[string]any{}
		body["status"] = status
	}
	annotations := make(map[string]any, len(desiredNode.Status.ObservedNodeAnnotations))
	for key, value := range desiredNode.Status.ObservedNodeAnnotations {
		annotations[key] = value
	}
	for key := range beforeStatus.Status.ObservedNodeAnnotations {
		if _, exists := desiredNode.Status.ObservedNodeAnnotations[key]; !exists {
			annotations[key] = nil
		}
	}
	status["observedNodeAnnotations"] = annotations
	labels := make(map[string]any, len(desiredNode.Status.ObservedNodeLabels))
	for key, value := range desiredNode.Status.ObservedNodeLabels {
		labels[key] = value
	}
	for key := range beforeStatus.Status.ObservedNodeLabels {
		if _, exists := desiredNode.Status.ObservedNodeLabels[key]; !exists {
			labels[key] = nil
		}
	}
	status["observedNodeLabels"] = labels
	data, err = json.Marshal(body)
	if err != nil {
		return reconcile.Result{RequeueAfter: HeartbeatInterval}, err
	}
	if err := r.c.ManagementClient.Status().Patch(ctx, &mgmtNode, client.RawPatch(types.MergePatchType, data)); err != nil {
		logger.Error(err, "patch management Node status")
		return reconcile.Result{RequeueAfter: HeartbeatInterval}, err
	}

	logger.Info("management Node reported successfully")
	return reconcile.Result{RequeueAfter: HeartbeatInterval}, nil
}

// mergeSystemLabels updates only discovery-owned keys and preserves legacy data.
func mergeSystemLabels(managed, observed map[string]string) map[string]string {
	return nodemetadata.MergeDiscoveryLabels(managed, observed)
}
