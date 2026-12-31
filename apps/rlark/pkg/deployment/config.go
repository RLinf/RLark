// Package deployment defines the shared deployment configuration contract.
// It does not register components or perform installation and upgrade effects.
package deployment

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v2"
	corev1 "k8s.io/api/core/v1"

	kubernetesruntime "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/runtime/kubernetes"
)

// Plane identifies a deployment plane.
type Plane string

// Constants used by the package.
const (
	PlaneControl Plane = "control"
	PlaneData    Plane = "data"
)

// StorageType represents a storage type.
type StorageType string

// Constants used by the package.
const (
	StorageEmptyDir StorageType = "emptyDir"
	StorageHostPath StorageType = "hostPath"
	StoragePVC      StorageType = "pvc"
)

// DeployConfig holds configuration options.
type DeployConfig struct {
	APIVersion          string `json:"apiVersion,omitempty" yaml:"apiVersion"`
	Kind                string `json:"kind,omitempty" yaml:"kind"`
	Plane               Plane  `json:"plane,omitempty" yaml:"plane"`
	ControlPlaneAddress string `json:"controlPlaneAddress,omitempty" yaml:"control-plane-address,omitempty"`
	// SSHAddress is the control-plane Server SSH address used for cross-cluster
	// networking, in the form "user@host:port" (e.g. "client@rlark-server:2222").
	// When empty it is auto-derived from ControlPlaneAddress.
	SSHAddress string `json:"sshAddress,omitempty" yaml:"ssh-address,omitempty"`
	// ServerAddress is the address control-plane components use to reach the
	// Server API for certificate signing. It must resolve to the Server deployed
	// with them; when empty it defaults to the Server Service in the deployment
	// namespace.
	ServerAddress                 string               `json:"serverAddress,omitempty" yaml:"server-address,omitempty"`
	DB                            *DBConfig            `json:"db,omitempty" yaml:"db,omitempty"`
	GatewayDB                     *DBConfig            `json:"gatewayDB,omitempty" yaml:"gateway-db,omitempty"`
	GatewayClusterAccessEndpoints []string             `json:"gatewayClusterAccessEndpoints,omitempty" yaml:"gateway-cluster-access-endpoints,omitempty"`
	DBMigration                   *DBConfig            `json:"dbMigration,omitempty" yaml:"db-migration,omitempty"`
	GatewayDBMigration            *DBConfig            `json:"gatewayDBMigration,omitempty" yaml:"gateway-db-migration,omitempty"`
	Postgresql                    *PostgresqlConfig    `json:"postgresql,omitempty" yaml:"postgresql,omitempty"`
	Kubernetes                    *KubernetesEnv       `json:"kubernetes,omitempty" yaml:"kubernetes,omitempty"`
	Docker                        *DockerEnv           `json:"docker,omitempty" yaml:"docker,omitempty"`
	Raw                           *RawEnv              `json:"raw,omitempty" yaml:"raw,omitempty"`
	Cert                          *CertConfig          `json:"cert,omitempty" yaml:"cert,omitempty"`
	InsecureSkipTLSVerify         bool                 `json:"insecureSkipTlsVerify,omitempty" yaml:"insecure-skip-tls-verify,omitempty"`
	NodeAllocationDB              *DBConfig            `json:"nodeAllocationDB,omitempty" yaml:"node-allocation-db,omitempty"`
	TenantNetwork                 *TenantNetworkConfig `json:"tenantNetwork,omitempty" yaml:"tenant-network,omitempty"`
}

// KubernetesEnv holds environment configuration.
type KubernetesEnv struct {
	ManagementAPI          string `json:"managementApi,omitempty" yaml:"management-api,omitempty"`
	Kubeconfig             string `json:"kubeconfig,omitempty" yaml:"kubeconfig,omitempty"`
	GatewayImage           string `json:"gatewayImage,omitempty" yaml:"gateway-image"`
	ControllerManagerImage string `json:"controllerManagerImage,omitempty" yaml:"controller-manager-image"`
	ServerImage            string `json:"serverImage,omitempty" yaml:"server-image"`
	AgentImage             string `json:"agentImage,omitempty" yaml:"agent-image"`
	Image                  string `json:"image,omitempty" yaml:"image,omitempty"`
	KCPImage               string `json:"kcpImage,omitempty" yaml:"kcp-image,omitempty"`
	EtcdImage              string `json:"etcdImage,omitempty" yaml:"etcd-image,omitempty"`
	PostgresqlImage        string `json:"postgresqlImage,omitempty" yaml:"postgresql-image,omitempty"`
	UIImage                string `json:"uiImage,omitempty" yaml:"ui-image,omitempty"`
	// ImagePullPolicy is the pull policy applied to all control/data plane
	// component containers. One of Always, IfNotPresent, Never. Defaults to
	// Always when empty.
	ImagePullPolicy  string           `json:"imagePullPolicy,omitempty" yaml:"image-pull-policy,omitempty"`
	ImagePullSecrets []string         `json:"imagePullSecrets,omitempty" yaml:"image-pull-secrets,omitempty"`
	Replicas         int32            `json:"replicas,omitempty" yaml:"replicas,omitempty"`
	Storage          *StorageConfig   `json:"storage,omitempty" yaml:"storage,omitempty"`
	KCP              *ComponentConfig `json:"kcp,omitempty" yaml:"kcp,omitempty"`
	Etcd             *EtcdConfig      `json:"etcd,omitempty" yaml:"etcd,omitempty"`
	Postgresql       *ComponentConfig `json:"postgresql,omitempty" yaml:"postgresql,omitempty"`
	// ContainerdSocket is the host path to the containerd socket used by the
	// node-agent for image pre-pull progress monitoring. Defaults to
	// /run/containerd/containerd.sock when empty. Set this for non-standard
	// runtimes such as k3s (/run/k3s/containerd/containerd.sock).
	ContainerdSocket string `json:"containerdSocket,omitempty" yaml:"containerd-socket,omitempty"`
	// SidecarContainers selects how the cluster-agent realizes declared
	// sidecars: auto, enabled or disabled. Defaults to auto when empty, which
	// resolves support from the data-plane API Server version.
	SidecarContainers string `json:"sidecarContainers,omitempty" yaml:"sidecar-containers,omitempty"`
}

// ComponentConfig holds configuration options.
type ComponentConfig struct {
	Replicas int32          `yaml:"replicas,omitempty"`
	Storage  *StorageConfig `yaml:"storage,omitempty"`
}

// EtcdConfig holds configuration options.
type EtcdConfig struct {
	Address  string         `yaml:"address,omitempty"` // 外部 etcd 地址，如 https://etcd.example.com:2379
	Replicas int32          `yaml:"replicas,omitempty"`
	Storage  *StorageConfig `yaml:"storage,omitempty"`
}

// StorageConfig holds configuration options.
type StorageConfig struct {
	Type         StorageType       `yaml:"type"`
	HostPath     string            `yaml:"host-path,omitempty"`
	StorageClass string            `yaml:"storage-class,omitempty"`
	Size         string            `yaml:"size,omitempty"`
	NodeSelector map[string]string `yaml:"node-selector,omitempty"`
}

// DockerEnv holds environment configuration.
type DockerEnv struct {
	GatewayImage           string `yaml:"gateway-image"`
	ControllerManagerImage string `yaml:"controller-manager-image"`
	ServerImage            string `yaml:"server-image"`
	AgentImage             string `yaml:"agent-image"`
	Image                  string `yaml:"image,omitempty"`
	KCPImage               string `yaml:"kcp-image,omitempty"`
	EtcdImage              string `yaml:"etcd-image,omitempty"`
	PostgresqlImage        string `yaml:"postgresql-image,omitempty"`
	UIImage                string `yaml:"ui-image,omitempty"`
	// ImagePullPolicy is the pull policy applied to all component containers.
	// One of Always, IfNotPresent, Never. Defaults to Always when empty.
	ImagePullPolicy string `yaml:"image-pull-policy,omitempty"`
}

// RawEnv holds environment configuration.
type RawEnv struct {
	GatewayArtifact           string `yaml:"gateway-artifact"`
	ControllerManagerArtifact string `yaml:"controller-manager-artifact"`
	ServerArtifact            string `yaml:"server-artifact"`
	AgentArtifact             string `yaml:"agent-artifact"`
	NetworkSidecarArtifact    string `yaml:"network-sidecar-artifact,omitempty"`
	KCPArtifact               string `yaml:"kcp-artifact,omitempty"`
	EtcdArtifact              string `yaml:"etcd-artifact,omitempty"`
	PostgresqlArtifact        string `yaml:"postgresql-artifact,omitempty"`
}

// CertConfig holds configuration options.
type CertConfig struct {
	CACert    string `yaml:"ca-cert,omitempty"`
	AgentCert string `yaml:"agent-cert,omitempty"`
	AgentKey  string `yaml:"agent-key,omitempty"`
}

// DBConfig holds configuration options.
type DBConfig struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Database string `yaml:"database"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	SSLMode  string `yaml:"ssl-mode,omitempty"`
}

// TenantNetworkConfig supplies the controller's dedicated tenant database connection
// and the address space reserved for automatic tenant default networks.
type TenantNetworkConfig struct {
	Database     DBConfig `json:"database" yaml:"database"`
	PoolCIDR     string   `json:"poolCIDR" yaml:"pool-cidr"`
	PlatformCIDR string   `json:"platformCIDR" yaml:"platform-cidr"`
}

// PostgresqlConfig explicitly enables an installer-owned PostgreSQL instance.
// Bootstrap credentials are never mounted into application containers.
type PostgresqlConfig struct {
	Enabled  bool   `yaml:"enabled"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
}

type databaseConnection struct {
	name   string
	config *DBConfig
}

func effectiveSSLMode(mode string) string {
	if mode == "" {
		return "disable"
	}
	return mode
}

// ValidateDatabases enforces separate runtime databases and migration credentials.
func (c *DeployConfig) ValidateDatabases() error {
	if c.Plane != PlaneControl {
		if c.NodeAllocationDB != nil {
			return fmt.Errorf("node-allocation-db requires the control plane")
		}
		if c.TenantNetwork != nil {
			return fmt.Errorf("tenant-network requires the control plane")
		}
		return nil
	}
	connections := []databaseConnection{{"db", c.DB}, {"gateway-db", c.GatewayDB}, {"db-migration", c.DBMigration}, {"gateway-db-migration", c.GatewayDBMigration}}
	if c.NodeAllocationDB != nil {
		connections = append(connections, databaseConnection{"node-allocation-db", c.NodeAllocationDB})
	}
	if n := c.TenantNetwork; n != nil {
		if c.GatewayDB == nil {
			return fmt.Errorf("tenant-network requires gateway-db")
		}
		w := n.Database
		if w.Host != c.GatewayDB.Host || w.Port != c.GatewayDB.Port || w.Database != c.GatewayDB.Database || effectiveSSLMode(w.SSLMode) != effectiveSSLMode(c.GatewayDB.SSLMode) {
			return fmt.Errorf("tenant-network must target the Gateway database")
		}
		if w.User == "public" || strings.HasPrefix(w.User, "pg_") || w.User == "postgres" || c.Postgresql != nil && w.User == c.Postgresql.User {
			return fmt.Errorf("tenant-network requires a dedicated database user")
		}
		for _, conn := range connections {
			if conn.config != nil && w.User == conn.config.User {
				return fmt.Errorf("tenant-network requires a dedicated database user")
			}
		}
		pool, err := netip.ParsePrefix(n.PoolCIDR)
		if err != nil || !pool.Addr().Is4() || pool != pool.Masked() || pool.Bits() < 16 || pool.Bits() > 24 {
			return fmt.Errorf("tenant-network.pool-cidr requires a canonical IPv4 /16 to /24 prefix")
		}
		platform, err := netip.ParsePrefix(n.PlatformCIDR)
		if err != nil || !platform.Addr().Is4() || platform != platform.Masked() || pool.Overlaps(platform) {
			return fmt.Errorf("tenant-network.platform-cidr requires a separate canonical IPv4 prefix")
		}
		connections = append(connections, databaseConnection{"tenant-network.database", &n.Database})
	}
	for _, entry := range connections {
		name, cfg := entry.name, entry.config
		if cfg == nil || strings.TrimSpace(cfg.Host) == "" || cfg.Port < 1 || cfg.Port > 65535 || strings.TrimSpace(cfg.Database) == "" || strings.TrimSpace(cfg.User) == "" || cfg.Password == "" {
			return fmt.Errorf("%s requires PostgreSQL host, port, database, user and password", name)
		}
		if !postgresIdentifier.MatchString(cfg.Database) || !postgresIdentifier.MatchString(cfg.User) || strings.ContainsAny(cfg.Password, "\x00\r\n") {
			return fmt.Errorf("%s requires lowercase PostgreSQL identifiers (up to 63 characters) and a password without NUL or line breaks", name)
		}
		switch cfg.SSLMode {
		case "", "disable", "require", "verify-ca", "verify-full":
		default:
			return fmt.Errorf("%s has invalid ssl-mode", name)
		}
	}
	if c.DB.Database == c.GatewayDB.Database || c.DB.User == c.GatewayDB.User {
		return fmt.Errorf("core and Gateway must use distinct database names and runtime users")
	}
	for _, pair := range [][2]*DBConfig{{c.DB, c.DBMigration}, {c.GatewayDB, c.GatewayDBMigration}} {
		if pair[0].Host != pair[1].Host || pair[0].Port != pair[1].Port || pair[0].Database != pair[1].Database || effectiveSSLMode(pair[0].SSLMode) != effectiveSSLMode(pair[1].SSLMode) {
			return fmt.Errorf("migration and runtime configurations must target the same PostgreSQL database")
		}
		if pair[0].User == pair[1].User {
			return fmt.Errorf("runtime and migration users must be distinct")
		}
	}
	if c.DBMigration.User == c.GatewayDBMigration.User || c.DB.User == c.GatewayDBMigration.User || c.GatewayDB.User == c.DBMigration.User {
		return fmt.Errorf("core and Gateway database accounts must be independent")
	}
	if reader := c.NodeAllocationDB; reader != nil {
		target := c.GatewayDB
		if reader.Host != target.Host || reader.Port != target.Port || reader.Database != target.Database || effectiveSSLMode(reader.SSLMode) != effectiveSSLMode(target.SSLMode) {
			return fmt.Errorf("node-allocation-db must use the gateway-db host, port, database and ssl-mode")
		}
		for _, account := range []*DBConfig{c.DB, c.GatewayDB, c.DBMigration, c.GatewayDBMigration} {
			if reader.User == "public" || reader.User == account.User {
				return fmt.Errorf("node-allocation-db requires a dedicated read-only user")
			}
		}
		if c.Postgresql != nil && c.Postgresql.Enabled && reader.User == c.Postgresql.User {
			return fmt.Errorf("node-allocation-db cannot use the bootstrap user")
		}
	}
	if c.Postgresql != nil && c.Postgresql.Enabled {
		if !postgresIdentifier.MatchString(c.Postgresql.User) || c.Postgresql.Password == "" || strings.ContainsAny(c.Postgresql.Password, "\x00\r\n") {
			return fmt.Errorf("postgresql bootstrap user and password are required")
		}
		for _, cfg := range []*DBConfig{c.DB, c.GatewayDB, c.DBMigration, c.GatewayDBMigration} {
			if cfg.Host != "postgresql" || cfg.Port != 5432 || cfg.User == c.Postgresql.User {
				return fmt.Errorf("managed PostgreSQL requires host postgresql:5432 and non-bootstrap application accounts")
			}
		}
		if c.Kubernetes != nil && c.Kubernetes.Postgresql != nil && c.Kubernetes.Postgresql.Replicas > 1 {
			return fmt.Errorf("managed PostgreSQL supports one replica, not a replicated database cluster")
		}
	}
	return nil
}

var postgresIdentifier = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// LoadDeployConfig loads and parses the deployConfig without validating it.
// The caller must call Validate or ValidateForUpgrade explicitly.
func LoadDeployConfig(path string) (*DeployConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read deploy config: %w", err)
	}
	var cfg DeployConfig
	if err := yaml.UnmarshalStrict(data, &cfg); err != nil {
		return nil, fmt.Errorf("unmarshal deploy config: %w", err)
	}
	return &cfg, nil
}

// Validate validates the configuration.
func (c *DeployConfig) Validate() error {
	return c.validate(false)
}

// ValidateForUpgrade validates only the fields that matter for an upgrade.
// It skips cert requirements because certs are already present in the cluster.
func (c *DeployConfig) ValidateForUpgrade() error {
	return c.validate(true)
}

func (c *DeployConfig) validate(skipCert bool) error {
	if c.APIVersion == "" {
		return fmt.Errorf("apiVersion is required")
	}

	if c.Kind != "DeployConfig" {
		return fmt.Errorf("kind must be DeployConfig, got %q", c.Kind)
	}

	if c.Plane != PlaneControl && c.Plane != PlaneData {
		return fmt.Errorf("plane must be %q or %q", PlaneControl, PlaneData)
	}

	modes := 0
	if c.Kubernetes != nil {
		modes++
	}

	if c.Docker != nil {
		modes++
	}

	if c.Raw != nil {
		modes++
	}

	if modes != 1 {
		return fmt.Errorf("exactly one of kubernetes/docker/raw must be specified")
	}
	if c.Plane == PlaneControl && c.Kubernetes == nil {
		return fmt.Errorf("automated control-plane storage deployment requires Kubernetes; Docker/Raw installers do not implement storage initialization")
	}

	var pullPolicy string
	if c.Kubernetes != nil {
		pullPolicy = c.Kubernetes.ImagePullPolicy
		if c.Kubernetes.KCP != nil && c.Kubernetes.KCP.Replicas > 1 {
			return fmt.Errorf("kubernetes.kcp.replicas must be 1")
		}
		switch c.Kubernetes.ManagementAPI {
		case "", "kcp", "kubernetes":
		default:
			return fmt.Errorf("kubernetes.management-api must be %q or %q, got %q", "kcp", "kubernetes", c.Kubernetes.ManagementAPI)
		}
		if c.Kubernetes.ManagementAPI == "kubernetes" && c.Plane != PlaneControl {
			return fmt.Errorf("kubernetes.management-api %q is only supported for the control plane", "kubernetes")
		}
		if _, err := kubernetesruntime.ParseSidecarContainersMode(c.Kubernetes.SidecarContainers); err != nil {
			return fmt.Errorf("kubernetes.sidecar-containers: %w", err)
		}
	} else if c.Docker != nil {
		pullPolicy = c.Docker.ImagePullPolicy
	}
	switch corev1.PullPolicy(pullPolicy) {
	case "", corev1.PullAlways, corev1.PullIfNotPresent, corev1.PullNever:
	default:
		return fmt.Errorf("image-pull-policy must be one of Always, IfNotPresent, Never, got %q", pullPolicy)
	}
	if err := c.ValidateDatabases(); err != nil {
		return err
	}

	if c.Plane == PlaneData {
		if !skipCert {
			if c.Cert == nil {
				return fmt.Errorf("cert is required for data plane")
			}
			if c.Cert.CACert == "" {
				return fmt.Errorf("cert.ca-cert is required for data plane")
			}
			if c.Cert.AgentCert == "" {
				return fmt.Errorf("cert.agent-cert is required for data plane")
			}
			if c.Cert.AgentKey == "" {
				return fmt.Errorf("cert.agent-key is required for data plane")
			}
		}

		if c.ControlPlaneAddress == "" {
			return fmt.Errorf("control-plane-address is required for data plane")
		}
	}

	return nil
}

// UsesKubernetesManagementAPI reports whether control-plane state is stored in
// the target Kubernetes API instead of a separately deployed kcp instance.
func (c *DeployConfig) UsesKubernetesManagementAPI() bool {
	return c.Kubernetes != nil && c.Kubernetes.ManagementAPI == "kubernetes"
}

// EnvMode returns the environment mode.
func (c *DeployConfig) EnvMode() string {
	if c.Kubernetes != nil {
		return "Kubernetes"
	}
	if c.Docker != nil {
		return "Docker"
	}
	return "Raw"
}

// defaultSSHUser is the user embedded in the auto-derived Server SSH address.
const defaultSSHUser = "client"

// DefaultServerSSHPort is used when a deployment does not specify an SSH address.
const DefaultServerSSHPort = 2222

// SSHServerAddress resolves the control-plane Server SSH address in the form
// "user@host:port". When SSHAddress is explicitly set it is returned as-is;
// otherwise it is derived from ControlPlaneAddress by extracting its host and
// combining it with the default SSH user and Server SSH port. An empty string
// is returned when neither is available.
func (c *DeployConfig) SSHServerAddress() string {
	if c.SSHAddress != "" {
		return c.SSHAddress
	}
	host := hostFromAddress(c.ControlPlaneAddress)
	if host == "" {
		return ""
	}
	return fmt.Sprintf("%s@%s:%d", defaultSSHUser, host, DefaultServerSSHPort)
}

// hostFromAddress extracts the bare host from a control-plane address that may
// be a full URL (e.g. "https://rlark-server:8443"), a "host:port" pair, or a
// bare host. Any scheme and port are stripped.
func hostFromAddress(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	// Full URL with scheme, e.g. https://host:8443.
	if strings.Contains(addr, "://") {
		if u, err := url.Parse(addr); err == nil && u.Hostname() != "" {
			return u.Hostname()
		}
	}
	// host:port without scheme.
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	// Bare host.
	return addr
}

// ImagePullPolicy resolves the configured image pull policy for component
// containers, defaulting to corev1.PullAlways when unset. Only the Kubernetes
// and Docker environment modes carry the setting; other modes return the
// default.
func (c *DeployConfig) ImagePullPolicy() corev1.PullPolicy {
	var raw string
	switch {
	case c.Kubernetes != nil:
		raw = c.Kubernetes.ImagePullPolicy
	case c.Docker != nil:
		raw = c.Docker.ImagePullPolicy
	}
	switch corev1.PullPolicy(raw) {
	case corev1.PullAlways, corev1.PullIfNotPresent, corev1.PullNever:
		return corev1.PullPolicy(raw)
	default:
		return corev1.PullAlways
	}
}
