package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// UniversalPodTaskReference binds an execution unit to exactly one Task
// incarnation. The controller writes it; a node must never read the current
// Task object to discover what it was asked to run.
type UniversalPodTaskReference struct {
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	UID        string `json:"uid"`
	Generation int64  `json:"generation"`
}

// UniversalPodRuntimeReference selects the execution Runtime registration that
// owns this unit and records the compiled definition it was lowered from. The
// digests identify the definition, they do not authorize adoption of anything.
type UniversalPodRuntimeReference struct {
	ID         string      `json:"id"`
	Kind       RuntimeKind `json:"kind"`
	Workload   string      `json:"workload"`
	Version    string      `json:"version"`
	Compiled   string      `json:"compiled,omitempty"`
	Executable string      `json:"executable,omitempty"`
	Binding    string      `json:"binding,omitempty"`
}

// UniversalPodNodeReference is an immutable explicit assignment produced by the
// control plane. It is not a selector and grants no cross-node authority.
type UniversalPodNodeReference struct {
	TenantID   string `json:"tenantID"`
	ClusterID  string `json:"clusterID"`
	ClusterUID string `json:"clusterUID"`
	NodeID     string `json:"nodeID"`
	NodeUID    string `json:"nodeUID"`
}

// UniversalPodRunOperation is the receipt of an explicit new execution request.
// It is committed atomically with the new execution identity.
type UniversalPodRunOperation struct {
	ID            string `json:"id"`
	PreviousID    string `json:"previousID"`
	RequestDigest string `json:"requestDigest"`
}

// UniversalPodExecution is the execution incarnation of this unit. It is
// independent of metadata.uid so a recreated object cannot inherit a backend.
// Stopped and Version only ever advance; a stopped execution is never resumed
// under the same ID.
type UniversalPodExecution struct {
	ID           string                    `json:"id"`
	Version      int64                     `json:"version"`
	Stopped      bool                      `json:"stopped,omitempty"`
	RunOperation *UniversalPodRunOperation `json:"runOperation,omitempty"`
}

// UniversalPodSpec is one indivisible execution target that the control plane
// scheduled entirely onto one node. It carries the desired definition; it is not
// an observation and not a creation command. Only the control-plane Task
// workload controller writes it, and only the owning Runtime may lower it.
type UniversalPodSpec struct {
	Task      UniversalPodTaskReference    `json:"task"`
	Runtime   UniversalPodRuntimeReference `json:"runtime"`
	Node      UniversalPodNodeReference    `json:"node"`
	Unit      string                       `json:"unit"`
	Template  corev1.PodTemplateSpec       `json:"template"`
	Execution UniversalPodExecution        `json:"execution"`
}

// UniversalPodMember is one observed container or process of this unit.
type UniversalPodMember struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Role     string   `json:"role"`
	Phase    PodPhase `json:"phase"`
	Reason   string   `json:"reason,omitempty"`
	Message  string   `json:"message,omitempty"`
	ExitCode *int32   `json:"exitCode,omitempty"`
}

// UniversalPodObservation is the last complete backend observation accepted by
// the control plane for the execution identity and version it names. Absence is
// authoritative only for a stopped version, never inferred from a gap.
type UniversalPodObservation struct {
	ObjectUID          string               `json:"objectUID"`
	ObservedGeneration int64                `json:"observedGeneration"`
	ExecutionID        string               `json:"executionID"`
	Version            int64                `json:"version"`
	ReceivedAt         metav1.Time          `json:"receivedAt"`
	Absent             bool                 `json:"absent,omitempty"`
	Terminal           bool                 `json:"terminal,omitempty"`
	Phase              PodPhase             `json:"phase"`
	Reason             string               `json:"reason,omitempty"`
	Message            string               `json:"message,omitempty"`
	Members            []UniversalPodMember `json:"members,omitempty"`
}

// UniversalPodStatus records current evidence. It never expresses desired state.
type UniversalPodStatus struct {
	Observation *UniversalPodObservation `json:"observation,omitempty"`
	// Conditions are controller-owned summaries of this unit's lifecycle.
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// UniversalPod is a node-bound execution unit for node-scattered management.
// Unlike Pod it carries desired state; unlike a Kubernetes workload it is
// scheduled by the control plane onto exactly one node and has no replica or
// rescheduling semantics. It is not a general Pod replacement: unsupported Pod
// fields are rejected by the owning Runtime instead of being ignored.
// +genclient
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:path=universalpods,scope=Namespaced,shortName=upod
// +kubebuilder:printcolumn:name="Task",type=string,JSONPath=`.spec.task.name`
// +kubebuilder:printcolumn:name="Runtime",type=string,JSONPath=`.spec.runtime.kind`
// +kubebuilder:printcolumn:name="Node",type=string,JSONPath=`.spec.node.nodeID`
// +kubebuilder:printcolumn:name="Version",type=integer,JSONPath=`.spec.execution.version`
// +kubebuilder:printcolumn:name="Stopped",type=boolean,JSONPath=`.spec.execution.stopped`
type UniversalPod struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              UniversalPodSpec   `json:"spec"`
	Status            UniversalPodStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type UniversalPodList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []UniversalPod `json:"items"`
}
