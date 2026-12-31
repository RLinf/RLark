package kubernetes

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	kubernetesobjects "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes/kubernetesobjects"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

const (
	// ManagementTaskAdoptedGenerationAnnotation records the generation at legacy adoption.
	ManagementTaskAdoptedGenerationAnnotation = kubernetesobjects.ManagementTaskAdoptedGenerationAnnotation
)

type Ownership = kubernetesobjects.Ownership

const (
	OwnershipConflict = kubernetesobjects.OwnershipConflict
	OwnershipLegacy   = kubernetesobjects.OwnershipLegacy
	OwnershipCurrent  = kubernetesobjects.OwnershipCurrent
)

// TODO(execution): These helpers intentionally retain local Kubernetes client
// access while the legacy Task behavior is migrated. After equivalence and
// lifecycle tests are stable, convert reads to approved facts and return
// declarative objects for the Runtime Provider instead of performing writes.

// The registry API reserves these names, including while delivery is in flight.
var registryCredentialName = regexp.MustCompile(`^ir-[0-9a-f]{16}$`)

// EnsureImagePullSecrets adds matching registry credentials to a Pod template.
func EnsureImagePullSecrets(ctx context.Context, kubeClient client.Client, template *corev1.PodTemplateSpec, namespace string) error {
	if template == nil {
		return fmt.Errorf("pod template is required")
	}
	secretList := &corev1.SecretList{}
	if err := kubeClient.List(ctx, secretList, client.InNamespace(namespace), client.MatchingLabels{common.ImageRegistryCredentialLabel: "true"}); err != nil {
		return fmt.Errorf("list image registry secrets: %w", err)
	}
	owner := tenant.IDOf(template)
	owned := make(map[string]bool, len(secretList.Items))
	for i := range secretList.Items {
		secret := &secretList.Items[i]
		owned[secret.Name] = tenant.IDOf(secret) == owner
	}
	for _, ref := range template.Spec.ImagePullSecrets {
		isOwned, managed := owned[ref.Name]
		if common.IsStorageCredentialName(ref.Name) {
			return fmt.Errorf("storage credentials cannot be used to pull images")
		}
		if (managed || registryCredentialName.MatchString(ref.Name)) && !isOwned {
			return fmt.Errorf("requested image pull credential is unavailable to this workload")
		}
	}
	if err := validateStorageReferences(ctx, kubeClient, template, namespace); err != nil {
		return err
	}
	if err := validateCredentialReferences(&template.Spec, owned); err != nil {
		return err
	}
	imageRefs := make([]string, 0, len(template.Spec.Containers)+len(template.Spec.InitContainers))
	for _, container := range template.Spec.Containers {
		if container.Image != "" {
			imageRefs = append(imageRefs, container.Image)
		}
	}
	for _, container := range template.Spec.InitContainers {
		if container.Image != "" {
			imageRefs = append(imageRefs, container.Image)
		}
	}
	if len(imageRefs) == 0 {
		return nil
	}
	type credential struct{ registry, name string }
	credentials := make([]credential, 0, len(secretList.Items))
	for _, secret := range secretList.Items {
		if !owned[secret.Name] || secret.Type != corev1.SecretTypeDockerConfigJson || len(secret.Data[corev1.DockerConfigJsonKey]) == 0 {
			continue
		}
		registry := common.NormalizeRegistry(secret.Annotations[common.ImageRegistryAnnotationRegistry])
		if registry != "" {
			credentials = append(credentials, credential{registry: registry, name: secret.Name})
		}
	}
	matched := map[string]struct{}{}
	for _, image := range imageRefs {
		image = common.NormalizeRegistry(image)
		for _, credential := range credentials {
			if strings.HasPrefix(image, credential.registry+"/") || image == credential.registry {
				matched[credential.name] = struct{}{}
			}
		}
	}
	existing := make(map[string]struct{}, len(template.Spec.ImagePullSecrets))
	for _, secret := range template.Spec.ImagePullSecrets {
		existing[secret.Name] = struct{}{}
	}
	names := make([]string, 0, len(matched))
	for name := range matched {
		if _, found := existing[name]; !found {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		template.Spec.ImagePullSecrets = append(template.Spec.ImagePullSecrets, corev1.LocalObjectReference{Name: name})
	}
	return nil
}

// Platform credentials are kubelet and CSI inputs. A Pod must never receive their contents
// through a Secret volume, projection, or container environment.
func validateCredentialReferences(spec *corev1.PodSpec, managed map[string]bool) error {
	reserved := func(name string) bool {
		_, ok := managed[name]
		return ok || registryCredentialName.MatchString(name) || common.IsStorageCredentialName(name)
	}
	for _, v := range spec.Volumes {
		if referencesReservedVolumeSecret(&v.VolumeSource, reserved) {
			return fmt.Errorf("platform credentials cannot be mounted")
		}
		if v.Projected != nil {
			for _, p := range v.Projected.Sources {
				if p.Secret != nil && reserved(p.Secret.Name) {
					return fmt.Errorf("platform credentials cannot be mounted")
				}
			}
		}
	}
	containers := slices.Concat(spec.InitContainers, spec.Containers)
	for _, ephemeral := range spec.EphemeralContainers {
		containers = append(containers, corev1.Container(ephemeral.EphemeralContainerCommon))
	}
	for _, container := range containers {
		for _, env := range container.EnvFrom {
			if env.SecretRef != nil && reserved(env.SecretRef.Name) {
				return fmt.Errorf("platform credentials cannot be exposed as environment variables")
			}
		}
		for _, env := range container.Env {
			if env.ValueFrom != nil && env.ValueFrom.SecretKeyRef != nil && reserved(env.ValueFrom.SecretKeyRef.Name) {
				return fmt.Errorf("platform credentials cannot be exposed as environment variables")
			}
		}
	}
	return nil
}

// OwnershipForTask classifies current, legacy, or conflicting workload ownership.
func OwnershipForTask(object client.Object, task *rlarkv1alpha1.Task) Ownership {
	return kubernetesobjects.OwnershipForTask(object, task)
}

// MergeWorkloadAnnotations adds current Task identity without removing unrelated annotations.
func MergeWorkloadAnnotations(object client.Object, task *rlarkv1alpha1.Task) {
	kubernetesobjects.MergeWorkloadAnnotations(object, task)
}

// AdoptWorkloadAnnotations records the generation at which a legacy workload was adopted.
func AdoptWorkloadAnnotations(object client.Object, task *rlarkv1alpha1.Task) {
	kubernetesobjects.AdoptWorkloadAnnotations(object, task)
}

// WorkloadSelectorChanged reports whether immutable workload selectors differ.
func WorkloadSelectorChanged(existing, desired client.Object) bool {
	return kubernetesobjects.WorkloadSelectorChanged(existing, desired)
}

// WorkloadSelectorIdentityOnlyMigration reports a legacy-to-current identity-only change.
func WorkloadSelectorIdentityOnlyMigration(existing, desired client.Object) bool {
	return kubernetesobjects.WorkloadSelectorIdentityOnlyMigration(existing, desired)
}

// PrepareWorkloadTemplateUpdate preserves immutable and compatibility fields before update.
func PrepareWorkloadTemplateUpdate(existing, desired client.Object) error {
	return kubernetesobjects.PrepareWorkloadTemplateUpdate(existing, desired)
}
