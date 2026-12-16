// Package types contains administration component and result types.
// Deployment configuration aliases refer to the single shared core contract.
package types

import (
	"context"

	"github.com/rlinf/rlark/apps/rlark/pkg/deployment"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
)

// Plane identifies a deployment plane.
type Plane = deployment.Plane

// Deployment planes retain the shared configuration values.
const (
	PlaneControl = deployment.PlaneControl
	PlaneData    = deployment.PlaneData
)

// StorageType identifies deployment storage.
type StorageType = deployment.StorageType

// Storage types retain the shared configuration values.
const (
	StorageEmptyDir = deployment.StorageEmptyDir
	StorageHostPath = deployment.StorageHostPath
	StoragePVC      = deployment.StoragePVC
)

// DeployConfig is the shared deployment configuration, not a separate schema.
type DeployConfig = deployment.DeployConfig

// PostgresqlConfig explicitly selects installer-owned PostgreSQL bootstrap.
type PostgresqlConfig = deployment.PostgresqlConfig

// KubernetesEnv configures a Kubernetes deployment.
type KubernetesEnv = deployment.KubernetesEnv

// ComponentConfig configures component replicas and storage.
type ComponentConfig = deployment.ComponentConfig

// EtcdConfig configures etcd placement and storage.
type EtcdConfig = deployment.EtcdConfig

// StorageConfig configures deployment storage.
type StorageConfig = deployment.StorageConfig

// DockerEnv configures a Docker deployment.
type DockerEnv = deployment.DockerEnv

// RawEnv configures a raw deployment.
type RawEnv = deployment.RawEnv

// CertConfig identifies deployment certificate files.
type CertConfig = deployment.CertConfig

// DBConfig configures the deployment database.
type DBConfig = deployment.DBConfig

// LoadDeployConfig reads the shared configuration without validating it.
func LoadDeployConfig(path string) (*DeployConfig, error) {
	return deployment.LoadDeployConfig(path)
}

// Component describes a deployable component. It belongs to administration
// assembly, not to the core configuration schema.
type Component struct {
	Name            string
	Port            int32
	Plane           Plane
	NeedsService    bool
	Headless        bool
	ParallelPodMgmt bool
	WorkloadKind    string
	ServiceAccount  string
	RBACRules       []rbacv1.PolicyRule
	RBACRulesFn     func(cfg *DeployConfig) []rbacv1.PolicyRule
	Dependencies    []string
	MetricsPort     int32
	EnabledFn       func(cfg *DeployConfig) bool
	ImageFn         func(cfg *DeployConfig) string
	ArtifactFn      func(cfg *DeployConfig) string
	CommandFn       func(cfg *DeployConfig) []string
	ArgsFn          func(cfg *DeployConfig) []string
	EnvFn           func(cfg *DeployConfig) map[string]string
	ExtraPortsFn    func(cfg *DeployConfig) []corev1.ContainerPort
	ExtraSvcPortsFn func(cfg *DeployConfig) []corev1.ServicePort
	K8sEnvFn        func(cfg *DeployConfig) []corev1.EnvVar
	VolumeFn        func(cfg *DeployConfig) ([]corev1.Volume, []corev1.VolumeMount)
	VolumeClaimFn   func(cfg *DeployConfig) []corev1.PersistentVolumeClaim
	ProbeFn         func(cfg *DeployConfig) (*corev1.Probe, *corev1.Probe)
	HealthCheckFn   func(ctx context.Context, cfg *DeployConfig) error
	PostDeployFn    func(ctx context.Context, cfg *DeployConfig) error
}

// GetName returns the component name.
func (c *Component) GetName() string {
	return c.Name
}

// GetDependencies returns the component dependencies.
func (c *Component) GetDependencies() []string {
	return c.Dependencies
}
