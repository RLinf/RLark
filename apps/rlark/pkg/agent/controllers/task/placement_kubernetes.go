package task

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes/kubernetesobjects"
	ssh "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/environment/kubernetes/ssh"
	ray "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/workload/ray/kubernetes"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/tenantnamespace"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/coordination"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/coordination/coordinator"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/host"
	execution "github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// placementExecutor fences identity-only cleanup, which can run before any
// workload has been created or after an operator removed a namespace.
type placementExecutor struct {
	host.CoordinatorExecutor
	local client.Client
}

func (e placementExecutor) CleanupTask(ctx context.Context, task execution.TaskIdentity, workload coordination.WorkloadSelector, carrier coordination.CarrierSelector) (coordinator.CleanupResult, error) {
	if err := checkLegacyTaskObjects(ctx, e.local, task); err != nil {
		return coordinator.CleanupResult{}, err
	}
	name, err := tenant.WorkloadNamespace(task.TenantID)
	if err != nil {
		return coordinator.CleanupResult{}, err
	}
	if err := e.local.Get(ctx, client.ObjectKey{Name: name}, &corev1.Namespace{}); err != nil {
		if apierrors.IsNotFound(err) {
			return coordinator.CleanupResult{Complete: true}, nil
		}
		return coordinator.CleanupResult{}, fmt.Errorf("read workload namespace before cleanup: %w", err)
	}
	if _, err := tenantnamespace.Verify(ctx, e.local, task.TenantID); err != nil {
		return coordinator.CleanupResult{}, err
	}
	return e.CoordinatorExecutor.CleanupTask(ctx, task, workload, carrier)
}

// Stop before starting another instance or releasing a claim with resources in
// the shared namespace. Operators migrate data and remove old objects in the
// maintenance window. A controller never deletes an ambiguous historical root.
func checkLegacyTaskObjects(ctx context.Context, local client.Reader, task execution.TaskIdentity) error {
	objects := []struct {
		obj  client.Object
		name string
	}{
		{&appsv1.Deployment{}, task.Logical.Name},
		{&appsv1.DaemonSet{}, task.Logical.Name},
		{&appsv1.StatefulSet{}, task.Logical.Name},
		{&batchv1.Job{}, task.Logical.Name},
		{&corev1.Service{}, ray.RayHeadServiceName(task.Logical.Name)},
		{&corev1.ConfigMap{}, kubernetesobjects.SupervisorConfigMapName(task)},
		{&corev1.Secret{}, ssh.SecretName(task)},
	}
	for _, item := range objects {
		key := client.ObjectKey{Namespace: apis.Namespace, Name: item.name}
		if err := local.Get(ctx, key, item.obj); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return fmt.Errorf("inspect legacy Task object %s: %w", key, err)
		}
		a := item.obj.GetAnnotations()
		if uid := a[ManagementTaskUIDAnnotation]; uid != "" && uid != task.ObjectUID {
			continue
		}
		if namespace := a[ManagementTaskNamespaceAnnotation]; namespace != "" && namespace != task.Logical.Namespace {
			continue
		}
		if name := a[ManagementTaskNameAnnotation]; name != "" && name != task.Logical.Name {
			continue
		}
		return fault.New(fault.FailedPrecondition, fmt.Sprintf("legacy Task object %s (%T) requires maintenance-window migration before execution or claim release", key, item.obj))
	}
	if task.ObjectUID != "" {
		var pods corev1.PodList
		if err := local.List(ctx, &pods, client.InNamespace(apis.Namespace), client.MatchingLabels{ManagementTaskUIDLabel: task.ObjectUID}, client.Limit(1)); err != nil {
			return fmt.Errorf("inspect old Task Pods for %s: %w", task.Logical.String(), err)
		}
		if len(pods.Items) > 0 {
			return fault.New(fault.FailedPrecondition, fmt.Sprintf("legacy Task Pod %s/%s must terminate before workload migration", apis.Namespace, pods.Items[0].Name))
		}
	}
	return nil
}
