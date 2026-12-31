package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// +genclient
// +genclient:nonNamespaced
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:path=domains,scope=Cluster,shortName=rldomain
// +kubebuilder:printcolumn:name="CIDR",type=string,JSONPath=`.spec.cidr`
// +kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(self.spec.id) || self.spec.id == self.metadata.name",message="domain id must match the canonical object name"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.spec) || !has(oldSelf.spec.id) || (has(self.spec) && has(self.spec.id))",message="domain id cannot be removed"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type Domain struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              DomainSpec   `json:"spec,omitempty"`
	Status            DomainStatus `json:"status,omitempty"`
}

type DomainSpec struct {
	// ID is the stable network identifier. On canonical objects it is also the Kubernetes lookup key.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="domain id is immutable"
	ID   string `json:"id,omitempty"`
	CIDR string `json:"cidr,omitempty"`
	// SSHCACert is the optional dedicated signing CA's PEM X.509 certificate.
	// It must be configured together with SSHCAKey. When both are absent, the
	// Server's shared client CA is used. Invalid dedicated configuration denies
	// signing and authentication instead of falling back to the shared CA.
	// +optional
	SSHCACert string `json:"sshCACert,omitempty"`
	// SSHCAKey is the dedicated signing CA's matching PEM private key. It is
	// sensitive signing material: readers of Domain can read this key. It must
	// never be distributed through DomainPeer or exposed in logs.
	// +optional
	SSHCAKey string `json:"sshCAKey,omitempty"`
	// DisabledClusterIDs identifies clusters denied access to this Domain by
	// stable Cluster business ID, not namespace or display name. Controllers
	// derive peer-key denials from the disabled clusters' current credentials;
	// historical keys are not covered.
	// +optional
	// +listType=set
	DisabledClusterIDs []string `json:"disabledClusterIDs,omitempty"`
	// DeniedPeerPublicKeyFingerprints manually denies SSH leaf public keys in
	// SHA256 fingerprint format (ssh.FingerprintSHA256). These are fingerprints
	// of Certificate.Key, not the signing CA's SignatureKey. Manual denials
	// remain independent of cluster disablement and survive cluster re-enabling.
	// +optional
	// +listType=set
	DeniedPeerPublicKeyFingerprints []string `json:"deniedPeerPublicKeyFingerprints,omitempty"`
}

type DomainIPAllocation struct {
	// IP 是该条目占用的 Domain 虚拟 IP。
	IP string `json:"ip,omitempty"`
	// Job 是拥有 Task 的 Job 名称。Job 是集群级资源，因此只有名称没有 namespace。
	// 仅当 Task 的 controller ownerReference 可证明归属于 Job 时才填写，否则为空。
	Job string `json:"job,omitempty"`
	// Task 是归属的控制面 Task，形如 namespace/name。
	Task string `json:"task,omitempty"`
	// Pod 是上报该 IP 的数据面 Pod，形如 namespace/name。
	Pod string `json:"pod,omitempty"`
}

type DomainStatus struct {
	// ObservedGeneration 是 Domain 控制器最近一次完成调谐时所观测到的
	// metadata.generation。它是控制器契约而非 API Server 保证：消费者在依据
	// ipAllocations 做判断前，应比较本字段与 metadata.generation 以识别过期状态。
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// Conditions 记录 Domain 的结构化状态结论，当前仅包含 ConditionTypeValidated
	// （Spec.CIDR 是否合法）。它由 Spec 驱动，写入方必须填写 ObservedGeneration。
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// IPAllocations 由 Domain 控制器独占写入，其它组件不得修改。该列表规模随
	// Domain CIDR 增长（/16 可达数万条）。
	IPAllocations []DomainIPAllocation `json:"ipAllocations,omitempty"`
}

// +kubebuilder:object:root=true
type DomainList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Domain `json:"items"`
}
