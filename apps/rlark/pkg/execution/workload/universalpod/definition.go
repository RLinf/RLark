// Package universalpod compiles Task definitions into UniversalPod resources.
// Nodes consume those resources directly, without this compilation package.
package universalpod

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	corev1 "k8s.io/api/core/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
)

// Kind is the schema of the persisted execution unit. It is also the desired
// object kind a workload Adapter emits, so the control plane and the record
// cannot drift apart.
var Kind = agentruntime.ObjectKind{Group: rlarkv1alpha1.GroupVersion.Group, Version: rlarkv1alpha1.GroupVersion.Version, Kind: "UniversalPod"}

// TemplateVersion is the version of the Pod template subset this unit accepts.
const TemplateVersion = "v1alpha1"

// Definition is the Adapter-owned desired content of one execution unit. It is
// deliberately narrower than a Pod: unsupported Pod fields must be rejected by
// the lowering step instead of being carried and silently ignored later.
type Definition struct {
	Task     rlarkv1alpha1.UniversalPodTaskReference `json:"task"`
	Unit     string                                  `json:"unit"`
	Template corev1.PodTemplateSpec                  `json:"template"`
}

// manifest is the canonical encoded desired object. Field order and the absence
// of optional fields are part of the digest, so every producer must build it
// through this package.
type manifest struct {
	APIVersion string           `json:"apiVersion"`
	Kind       string           `json:"kind"`
	Metadata   manifestMetadata `json:"metadata"`
	Spec       Definition       `json:"spec"`
}

type manifestMetadata struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// Desired builds the complete desired-object declaration for one unit. Ownership
// is bound to the Task incarnation and lifecycle to Task cleanup: a unit is never
// adopted from another Task and never outlives the Task that owns it.
func Desired(definition Definition, namespace, name string) agentruntime.DesiredObject {
	if definition.Task.UID == "" {
		// Callers must pass a decoded Task; an empty owner would silently weaken
		// ownership checks, so fail closed with an unusable object.
		return agentruntime.DesiredObject{}
	}
	data, err := json.Marshal(manifest{
		APIVersion: Kind.Group + "/" + Kind.Version,
		Kind:       Kind.Kind,
		Metadata:   manifestMetadata{Namespace: namespace, Name: name},
		Spec:       definition,
	})
	if err != nil {
		return agentruntime.DesiredObject{}
	}
	return agentruntime.DesiredObject{
		LogicalName: definition.Unit,
		Kind:        Kind,
		Manifest:    agentruntime.TypedManifest{Type: Kind, Object: data},
		Ownership: agentruntime.ResourceOwnership{
			Scope:             agentruntime.IdentityTaskIncarnation,
			OwnerKey:          definition.Task.UID,
			IncarnationPolicy: agentruntime.IncarnationOwnershipRequireCanonical,
		},
		Lifecycle:  agentruntime.LifecycleDeleteOnTaskCleanup,
		UpdateMode: agentruntime.UpdateApplyInPlace,
	}
}

// ParseDefinition strictly decodes the Adapter-owned content of a desired
// manifest. Unknown fields are rejected: a newer producer must not quietly lose
// meaning on an older consumer.
func ParseDefinition(value agentruntime.TypedManifest) (namespace, name string, definition Definition, err error) {
	if value.Type != Kind {
		return "", "", Definition{}, fmt.Errorf("unexpected execution unit kind %v", value.Type)
	}
	var decoded manifest
	decoder := json.NewDecoder(bytes.NewReader(value.Object))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		return "", "", Definition{}, fmt.Errorf("decode execution unit definition: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return "", "", Definition{}, fmt.Errorf("execution unit definition must contain exactly one JSON object")
	}
	if decoded.APIVersion != Kind.Group+"/"+Kind.Version || decoded.Kind != Kind.Kind || decoded.Metadata.Namespace == "" || decoded.Metadata.Name == "" {
		return "", "", Definition{}, fmt.Errorf("invalid execution unit definition identity")
	}
	return decoded.Metadata.Namespace, decoded.Metadata.Name, decoded.Spec, nil
}
