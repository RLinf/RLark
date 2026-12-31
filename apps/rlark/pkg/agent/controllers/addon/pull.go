package addon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/util/csaupgrade"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

// Constants used by the package.
const (
	AddonRequeueInterval = 10 * time.Second

	// AddonResourceVersionAnnotation annotates local resources linking back to the management Addon CR.
	AddonResourceVersionAnnotation = "rlark.io/addon-resource-version"
	AddonFieldManager              = "rlark-addon"
	AddonResourceKindsAnnotation   = "rlark.io/addon-resource-kinds"
)

// Reason values for the Addon Ready condition. They are stable, CamelCase
// identifiers consumed by clients.
const (
	addonReasonReady      = "AddonReady"
	addonReasonFailed     = "AddonFailed"
	addonReasonInstalling = "AddonInstalling"
	addonReasonUpgrading  = "AddonUpgrading"
	addonReasonUnknown    = "AddonPhaseUnknown"
)

// addonReadiness maps an Addon phase onto the Ready condition. Ready is the
// structured companion of Phase: clients read the boolean conclusion and its
// machine-readable Reason without having to know the phase vocabulary.
func addonReadiness(phase rlarkv1alpha1.AddonPhase) (metav1.ConditionStatus, string) {
	switch phase {
	case rlarkv1alpha1.AddonPhaseReady:
		return metav1.ConditionTrue, addonReasonReady
	case rlarkv1alpha1.AddonPhaseFailed:
		return metav1.ConditionFalse, addonReasonFailed
	case rlarkv1alpha1.AddonPhaseInstalling:
		return metav1.ConditionFalse, addonReasonInstalling
	case rlarkv1alpha1.AddonPhaseUpgrading:
		return metav1.ConditionFalse, addonReasonUpgrading
	default:
		return metav1.ConditionUnknown, addonReasonUnknown
	}
}

type pullReconciler struct {
	c *Controller
}

// Reconcile reconciles the resource.
func (r *pullReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	logger := log.FromContext(ctx).WithValues(
		"controller", "addon",
		"resource", "Addon",
		"namespace", req.Namespace,
		"name", req.Name,
	)

	var mgmtAddon rlarkv1alpha1.Addon
	if err := r.c.ManagementClient.Get(ctx, req.NamespacedName, &mgmtAddon); err != nil {
		if client.IgnoreNotFound(err) == nil {
			return reconcile.Result{}, nil
		}
		return reconcile.Result{}, err
	}

	// Handle deletion: clean up local resources and remove finalizer
	if mgmtAddon.DeletionTimestamp != nil {
		logger.Info("management Addon being deleted, cleaning up local resources")
		if err := r.cleanupAddon(ctx, &mgmtAddon); err != nil {
			logger.Error(err, "failed to clean up addon resources")
			return reconcile.Result{}, err
		}
		mgmtAddon.Finalizers = slices.DeleteFunc(mgmtAddon.Finalizers, func(s string) bool {
			return s == AddonFinalizer
		})
		if err := r.c.ManagementClient.Update(ctx, &mgmtAddon); err != nil {
			logger.Error(err, "failed to remove finalizer")
			return reconcile.Result{}, err
		}
		return reconcile.Result{}, nil
	}

	// Add finalizer if not present
	if !slices.Contains(mgmtAddon.Finalizers, AddonFinalizer) {
		mgmtAddon.Finalizers = append(mgmtAddon.Finalizers, AddonFinalizer)
		if err := r.c.ManagementClient.Update(ctx, &mgmtAddon); err != nil {
			return reconcile.Result{}, err
		}
		return reconcile.Result{RequeueAfter: AddonRequeueInterval}, nil
	}

	// Only handle Kubernetes agent type
	if r.c.AgentType != string(rlarkv1alpha1.AgentTypeKubernetes) {
		return reconcile.Result{}, nil
	}

	// Look up addon in catalog
	addon, ok := addons.Registry.Get(mgmtAddon.Spec.AddonName)
	if !ok {
		r.updateStatus(ctx, &mgmtAddon, rlarkv1alpha1.AddonPhaseFailed, fmt.Sprintf("addon %q not found in catalog", mgmtAddon.Spec.AddonName))
		return reconcile.Result{}, nil
	}

	// Determine target phase
	targetPhase := rlarkv1alpha1.AddonPhaseInstalling
	if mgmtAddon.Status.Phase == rlarkv1alpha1.AddonPhaseReady {
		targetPhase = rlarkv1alpha1.AddonPhaseUpgrading
	}

	// Render manifests
	manifests, err := addon.Render(mgmtAddon.Spec.Values, apis.Namespace, mgmtAddon.Name, string(mgmtAddon.UID))
	if err != nil {
		r.updateStatus(ctx, &mgmtAddon, rlarkv1alpha1.AddonPhaseFailed, fmt.Sprintf("render error: %v", err))
		return reconcile.Result{RequeueAfter: AddonRequeueInterval}, nil
	}

	var objects []*unstructured.Unstructured
	for i, m := range manifests {
		objs, err := parseManifest(m.Raw)
		if err != nil {
			r.updateStatus(ctx, &mgmtAddon, rlarkv1alpha1.AddonPhaseFailed, fmt.Sprintf("parse manifest %d: %v", i, err))
			return reconcile.Result{RequeueAfter: AddonRequeueInterval}, nil
		}
		objects = append(objects, objs...)
	}
	// Persist kinds before any local write, including kinds removed by later
	// chart versions, so partial installs and uninstall remain recoverable.
	if err := r.recordResourceKinds(ctx, &mgmtAddon, objects); err != nil {
		return reconcile.Result{}, err
	}
	desired := map[string]bool{}
	for _, obj := range objects {
		if err := r.defaultNamespace(obj); err != nil {
			return reconcile.Result{}, err
		}
		desired[resourceKey(obj)] = true
		annotations := map[string]string{
			AddonResourceVersionAnnotation: mgmtAddon.ResourceVersion,
		}
		injectLabels(obj, mgmtAddon.Name, string(mgmtAddon.UID))
		obj.SetAnnotations(utils.MergeAnnotations(obj.GetAnnotations(), annotations))
		if err := r.applyObject(ctx, obj, &mgmtAddon); err != nil {
			r.updateStatus(ctx, &mgmtAddon, rlarkv1alpha1.AddonPhaseFailed, fmt.Sprintf("apply %s/%s: %v", obj.GetKind(), obj.GetName(), err))
			return reconcile.Result{RequeueAfter: AddonRequeueInterval}, nil
		}
	}

	if err := r.pruneResources(ctx, &mgmtAddon, desired); err != nil {
		return reconcile.Result{}, err
	}

	// Check readiness
	ready, msg, err := r.checkReady(ctx, &mgmtAddon)
	if err != nil {
		r.updateStatus(ctx, &mgmtAddon, rlarkv1alpha1.AddonPhaseFailed, fmt.Sprintf("readiness check error: %v", err))
		return reconcile.Result{RequeueAfter: AddonRequeueInterval}, nil
	}

	if ready {
		r.updateStatus(ctx, &mgmtAddon, rlarkv1alpha1.AddonPhaseReady, "")
		return reconcile.Result{}, nil
	}

	// Not ready yet — check if any pods are failed
	failed := r.checkFailedPods(ctx, &mgmtAddon)
	if failed != "" {
		r.updateStatus(ctx, &mgmtAddon, rlarkv1alpha1.AddonPhaseFailed, failed)
		return reconcile.Result{RequeueAfter: AddonRequeueInterval}, nil
	}

	// Still installing or upgrading
	r.updateStatus(ctx, &mgmtAddon, targetPhase, msg)
	return reconcile.Result{RequeueAfter: AddonRequeueInterval}, nil
}

func (r *pullReconciler) applyObject(ctx context.Context, obj *unstructured.Unstructured, mgmtAddon *rlarkv1alpha1.Addon) error {
	gvk := obj.GroupVersionKind()
	if err := r.defaultNamespace(obj); err != nil {
		return err
	}
	logger := log.FromContext(ctx).WithValues(
		"resource", obj.GetKind(),
		"namespace", obj.GetNamespace(),
		"name", obj.GetName(),
	)

	key := types.NamespacedName{Name: obj.GetName(), Namespace: obj.GetNamespace()}

	existing := &unstructured.Unstructured{}
	existing.SetGroupVersionKind(gvk)

	err := r.c.LocalKubeClient.Get(ctx, key, existing)
	if err != nil && client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("get %s/%s: %w", gvk.Kind, key, err)
	}

	if err != nil {
		// Create rather than apply on NotFound, so a concurrent installation
		// cannot be adopted between the ownership check and the write.
		logger.Info("creating resource")
		existing = obj.DeepCopy()
		if err := r.c.LocalKubeClient.Create(ctx, existing, client.FieldOwner(AddonFieldManager)); err != nil {
			return fmt.Errorf("create %s/%s: %w", gvk.Kind, key, err)
		}
		// Establish apply ownership before a later reconcile changes values.
	}

	labels := existing.GetLabels()
	if labels[addons.LabelAddonName] != mgmtAddon.Name || labels[addons.LabelAddonUID] != string(mgmtAddon.UID) {
		return fmt.Errorf("%s/%s is not owned by this Addon", gvk.Kind, key)
	}
	// Create records Update ownership. Transfer only our own manager to Apply;
	// never migrate an unrelated manager or force ownership conflicts.
	patch, err := csaupgrade.UpgradeManagedFieldsPatch(existing, sets.New(AddonFieldManager), AddonFieldManager)
	if err != nil {
		return err
	}
	if patch != nil {
		if err := r.c.LocalKubeClient.Patch(ctx, existing, client.RawPatch(types.JSONPatchType, patch)); err != nil {
			return fmt.Errorf("initialize apply ownership %s/%s: %w", gvk.Kind, key, err)
		}
	}

	logger.Info("applying resource")
	// Only send the desired YAML, not fields read from the live object. The
	// resource version fences the ownership check against concurrent changes.
	applied := obj.DeepCopy()
	applied.SetResourceVersion(existing.GetResourceVersion())
	if err := r.c.LocalKubeClient.Apply(ctx, client.ApplyConfigurationFromUnstructured(applied), client.FieldOwner(AddonFieldManager)); err != nil {
		return fmt.Errorf("apply %s/%s: %w", gvk.Kind, key, err)
	}
	return nil
}

// A nil desired set deletes all owned resources during uninstall.
func (r *pullReconciler) cleanupAddon(ctx context.Context, mgmtAddon *rlarkv1alpha1.Addon) error {
	return r.pruneResources(ctx, mgmtAddon, nil)
}

func (r *pullReconciler) pruneResources(ctx context.Context, mgmtAddon *rlarkv1alpha1.Addon, desired map[string]bool) error {
	if r.c.LocalKubeClient == nil {
		return nil
	}
	labelSelector := client.MatchingLabels{
		addons.LabelAddonName: mgmtAddon.Name,
		addons.LabelAddonUID:  string(mgmtAddon.UID),
	}
	kinds, err := resourceKinds(mgmtAddon)
	if err != nil {
		return err
	}
	for _, gvk := range kinds {
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
		if err := r.c.LocalKubeClient.List(ctx, list, labelSelector); err != nil {
			if apimeta.IsNoMatchError(err) || client.IgnoreNotFound(err) == nil {
				continue
			}
			return err
		}
		for i := range list.Items {
			item := &list.Items[i]
			item.SetGroupVersionKind(gvk)
			if desired[resourceKey(item)] {
				continue
			}
			if err := r.c.LocalKubeClient.Delete(ctx, item, client.Preconditions{UID: ptrUID(item.GetUID()), ResourceVersion: ptrString(item.GetResourceVersion())}); client.IgnoreNotFound(err) != nil {
				return err
			}
		}
		if desired == nil {
			if err := r.c.LocalKubeClient.List(ctx, list, labelSelector); err != nil {
				return err
			}
			if len(list.Items) != 0 {
				return fmt.Errorf("waiting for Addon resources to finish deletion")
			}
		}
	}
	return nil
}

func (r *pullReconciler) checkReady(ctx context.Context, mgmtAddon *rlarkv1alpha1.Addon) (bool, string, error) {
	logger := log.FromContext(ctx)
	labels := client.MatchingLabels{
		addons.LabelAddonName: mgmtAddon.Name,
	}

	var foundWorkloads bool

	// Check Deployments
	depList := &appsv1.DeploymentList{}
	if err := r.c.LocalKubeClient.List(ctx, depList, labels); err != nil {
		return false, "", err
	}
	logger.Info("checkReady: deployments found", "count", len(depList.Items))
	for _, d := range depList.Items {
		foundWorkloads = true
		replicas := int32(1)
		if d.Spec.Replicas != nil {
			replicas = *d.Spec.Replicas
		}
		if d.Status.ObservedGeneration < d.Generation {
			return false, fmt.Sprintf("Deployment %s: waiting for generation %d", d.Name, d.Generation), nil
		}
		if d.Status.UpdatedReplicas != replicas || d.Status.Replicas != replicas {
			return false, fmt.Sprintf("Deployment %s: waiting for rollout (%d/%d updated, %d total)", d.Name, d.Status.UpdatedReplicas, replicas, d.Status.Replicas), nil
		}
		if d.Status.ReadyReplicas < replicas {
			return false, fmt.Sprintf("Deployment %s: %d/%d ready", d.Name, d.Status.ReadyReplicas, replicas), nil
		}
	}

	// Check DaemonSets
	dsList := &appsv1.DaemonSetList{}
	if err := r.c.LocalKubeClient.List(ctx, dsList, labels); err != nil {
		return false, "", err
	}
	logger.Info("checkReady: daemonsets found", "count", len(dsList.Items), "labels", labels)
	for _, ds := range dsList.Items {
		foundWorkloads = true
		if ds.Status.ObservedGeneration < ds.Generation {
			return false, fmt.Sprintf("DaemonSet %s: waiting for generation %d", ds.Name, ds.Generation), nil
		}
		if ds.Status.DesiredNumberScheduled == 0 {
			return false, fmt.Sprintf("DaemonSet %s: no nodes scheduled", ds.Name), nil
		}
		if ds.Status.UpdatedNumberScheduled != ds.Status.DesiredNumberScheduled {
			return false, fmt.Sprintf("DaemonSet %s: %d/%d updated", ds.Name, ds.Status.UpdatedNumberScheduled, ds.Status.DesiredNumberScheduled), nil
		}
		if ds.Status.NumberReady < ds.Status.DesiredNumberScheduled {
			return false, fmt.Sprintf("DaemonSet %s: %d/%d ready", ds.Name, ds.Status.NumberReady, ds.Status.DesiredNumberScheduled), nil
		}
	}

	// Check StatefulSets
	ssList := &appsv1.StatefulSetList{}
	if err := r.c.LocalKubeClient.List(ctx, ssList, labels); err != nil {
		return false, "", err
	}
	logger.Info("checkReady: statefulsets found", "count", len(ssList.Items))
	for _, ss := range ssList.Items {
		foundWorkloads = true
		replicas := int32(1)
		if ss.Spec.Replicas != nil {
			replicas = *ss.Spec.Replicas
		}
		if ss.Status.ObservedGeneration < ss.Generation {
			return false, fmt.Sprintf("StatefulSet %s: waiting for generation %d", ss.Name, ss.Generation), nil
		}
		if ss.Status.UpdatedReplicas != replicas || ss.Status.Replicas != replicas {
			return false, fmt.Sprintf("StatefulSet %s: waiting for rollout (%d/%d updated, %d total)", ss.Name, ss.Status.UpdatedReplicas, replicas, ss.Status.Replicas), nil
		}
		if replicas > 0 && ss.Status.CurrentRevision != ss.Status.UpdateRevision {
			return false, fmt.Sprintf("StatefulSet %s: waiting for revision %s", ss.Name, ss.Status.UpdateRevision), nil
		}
		if ss.Status.ReadyReplicas < replicas {
			return false, fmt.Sprintf("StatefulSet %s: %d/%d ready", ss.Name, ss.Status.ReadyReplicas, replicas), nil
		}
	}

	if !foundWorkloads {
		return false, "waiting for workload resources to be created", nil
	}

	return true, "", nil
}

func (r *pullReconciler) checkFailedPods(ctx context.Context, mgmtAddon *rlarkv1alpha1.Addon) string {
	podList := &corev1.PodList{}
	if err := r.c.LocalKubeClient.List(ctx, podList,
		client.MatchingLabels{addons.LabelAddonName: mgmtAddon.Name},
	); err != nil {
		return ""
	}

	for _, p := range podList.Items {
		if p.Status.Phase == corev1.PodFailed {
			var msg string
			if len(p.Status.ContainerStatuses) > 0 {
				cs := p.Status.ContainerStatuses[0]
				if cs.State.Terminated != nil {
					msg = cs.State.Terminated.Message
				}
			}
			if msg == "" {
				msg = fmt.Sprintf("Pod %s failed (reason: %s)", p.Name, p.Status.Reason)
			}
			return msg
		}
	}
	return ""
}

func (r *pullReconciler) updateStatus(ctx context.Context, mgmtAddon *rlarkv1alpha1.Addon, phase rlarkv1alpha1.AddonPhase, message string) {
	changed := false

	if mgmtAddon.Status.Phase != phase {
		mgmtAddon.Status.Phase = phase
		changed = true
	}
	if mgmtAddon.Status.Message != message {
		mgmtAddon.Status.Message = message
		changed = true
	}
	if phase == rlarkv1alpha1.AddonPhaseReady && mgmtAddon.Status.Version != mgmtAddon.Spec.Version {
		mgmtAddon.Status.Version = mgmtAddon.Spec.Version
		changed = true
	}

	// ObservedGeneration is part of the controller contract: consumers compare it
	// against metadata.generation to detect stale phase / conditions. It must be
	// advanced even when phase and message happen to be unchanged, otherwise a
	// Spec-only change would leave the status silently stale.
	if mgmtAddon.Status.ObservedGeneration != mgmtAddon.Generation {
		mgmtAddon.Status.ObservedGeneration = mgmtAddon.Generation
		changed = true
	}

	readyStatus, reason := addonReadiness(phase)
	if apimeta.SetStatusCondition(&mgmtAddon.Status.Conditions, metav1.Condition{
		Type:    rlarkv1alpha1.ConditionTypeReady,
		Status:  readyStatus,
		Reason:  reason,
		Message: message,
	}) {
		changed = true
	}

	if !changed {
		return
	}
	if err := r.c.ManagementClient.Status().Update(ctx, mgmtAddon); err != nil {
		log.FromContext(ctx).Error(err, "failed to update addon status", "phase", phase)
	}
}

// --- helpers ---

func parseManifest(data []byte) ([]*unstructured.Unstructured, error) {
	var result []*unstructured.Unstructured

	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	for {
		obj := &unstructured.Unstructured{}
		if err := decoder.Decode(obj); err != nil {
			if err.Error() == "EOF" {
				break
			}
			if strings.Contains(err.Error(), "doesn't contain any data") {
				break
			}
			return nil, err
		}
		if len(obj.Object) == 0 {
			continue
		}
		result = append(result, obj)
	}
	return result, nil
}

func injectLabels(obj *unstructured.Unstructured, addonName, addonUID string) {
	labels := obj.GetLabels()
	if labels == nil {
		labels = make(map[string]string)
	}
	labels[addons.LabelAddonName] = addonName
	labels[addons.LabelAddonUID] = addonUID
	obj.SetLabels(labels)
}

func (r *pullReconciler) defaultNamespace(obj *unstructured.Unstructured) error {
	if obj.GetNamespace() != "" {
		return nil
	}
	namespaced, err := r.c.LocalKubeClient.IsObjectNamespaced(obj)
	if err != nil {
		return err
	}
	if namespaced {
		obj.SetNamespace(apis.Namespace)
	}
	return nil
}

func resourceKinds(addon *rlarkv1alpha1.Addon) ([]schema.GroupVersionKind, error) {
	raw := addon.Annotations[AddonResourceKindsAnnotation]
	if raw == "" {
		return nil, nil // No inventory means no deletion candidates.
	}
	var kinds []schema.GroupVersionKind
	if err := json.Unmarshal([]byte(raw), &kinds); err != nil {
		return nil, fmt.Errorf("decode Addon resource kinds: %w", err)
	}
	for _, kind := range kinds {
		if kind.Version == "" || kind.Kind == "" {
			return nil, fmt.Errorf("invalid Addon resource kind %v", kind)
		}
	}
	return kinds, nil
}

func (r *pullReconciler) recordResourceKinds(ctx context.Context, addon *rlarkv1alpha1.Addon, objects []*unstructured.Unstructured) error {
	kinds, err := resourceKinds(addon)
	if err != nil {
		return err
	}
	seen := map[schema.GroupVersionKind]bool{}
	for _, kind := range kinds {
		seen[kind] = true
	}
	for _, obj := range objects {
		kind := obj.GroupVersionKind()
		if kind.Version == "" || kind.Kind == "" {
			return fmt.Errorf("manifest has no apiVersion or kind")
		}
		seen[kind] = true
	}
	kinds = nil
	for kind := range seen {
		kinds = append(kinds, kind)
	}
	sort.Slice(kinds, func(i, j int) bool { return kinds[i].String() < kinds[j].String() })
	encoded, err := json.Marshal(kinds)
	if err != nil {
		return err
	}
	if addon.Annotations[AddonResourceKindsAnnotation] == string(encoded) {
		return nil
	}
	addon.Annotations = utils.MergeAnnotations(addon.Annotations, map[string]string{AddonResourceKindsAnnotation: string(encoded)})
	return r.c.ManagementClient.Update(ctx, addon)
}

func resourceKey(obj *unstructured.Unstructured) string {
	return obj.GroupVersionKind().Group + "/" + obj.GetKind() + "/" + obj.GetNamespace() + "/" + obj.GetName()
}

func ptrUID(uid types.UID) *types.UID { return &uid }
func ptrString(value string) *string  { return &value }
