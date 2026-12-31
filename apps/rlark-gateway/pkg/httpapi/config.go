package httpapi

import (
	"os"
	"time"

	"github.com/spf13/pflag"

	"github.com/rlinf/rlark/apps/rlark/pkg/configs"
)

// Config holds the configuration for the API gateway.
type Config struct {
	ClusterAccessEndpoints []string
	// Address is the address the API gateway binds to.
	Address string

	// KubeClientConfig is the Kubernetes client configuration.
	KubeClientConfig configs.KubernetesClientConfig

	// DBConfigPath is the file path to the database configuration (e.g., YAML or JSON).
	DBConfigPath string

	// ApplicationDBConfigPath selects Gateway-owned application storage.
	// Required before serving tenant-aware routes.
	ApplicationDBConfigPath          string
	StorageManaged                   bool
	ApplicationDBMigrationConfigPath string
	// NodeAllocationReader is the PostgreSQL role granted access to the scheduling view.
	NodeAllocationReader string

	// TenantDomainWriter receives only the tenant columns needed by the default-domain controller.
	TenantDomainWriter string
	// TenantDomainPoolCIDR supplies /24 networks from a deployment-reserved IPv4 prefix.
	TenantDomainPoolCIDR string

	// CoreSecurity selects Server-owned SSH key APIs during staged rollout.
	CoreSecurity bool
	CoreArchive  bool

	// RegistrySelfService enables tenant members to maintain tenant registry credentials.
	RegistrySelfService bool
	// StorageURLTTLSeconds is the maximum duration of a single-object GET URL.
	StorageURLTTLSeconds int64

	// ServerAddress is the address of the rlark-server for certificate signing.
	ServerAddress string

	// JWTTokenTTL is the lifetime of a UI access token.
	JWTTokenTTL time.Duration
	// TenantMVP restricts the tenant console API to the single-workspace product.
	TenantMVP bool

	// EnableSecretBackend 启用 Secret Backend（测试/CI 模式）。
	// 未配置 PostgreSQL 时，用 K8s Secret 存归档快照。
	EnableSecretBackend bool

	// SyncResources 指定哪些资源走持久化 Backend 查询（PG 或 Secret）。
	// 默认已同步的资源：jobs, tasks, workflows, nodes。
	// 未列出的资源（如 pods, domains, addons）走 KCP 查询。
	SyncResources []string

	// UseDatabaseUserSystem 启用数据库用户系统（取代 legacy Secret 认证）。
	UseDatabaseUserSystem bool
}

// DefaultConfig returns a Config with sensible defaults.
func DefaultConfig() Config {
	return Config{
		ClusterAccessEndpoints: []string{"*"},
		NodeAllocationReader:   os.Getenv("RLARK_NODE_ALLOCATION_READER"),
		Address:                ":8080",
		TenantDomainWriter:     os.Getenv("RLARK_TENANT_DOMAIN_WRITER"),
		TenantDomainPoolCIDR:   os.Getenv("RLARK_TENANT_DOMAIN_POOL_CIDR"),
		RegistrySelfService:    true,
		StorageURLTTLSeconds:   300,
		ServerAddress:          "https://rlark-server.rlark-system.svc:8443",
		JWTTokenTTL:            8 * time.Hour,
		KubeClientConfig:       configs.DefaultKubernetesClientConfig(),
		SyncResources:          []string{"jobs", "tasks", "workflows", "nodes"},
	}
}

// SetupFlags registers command-line flags for the configuration.
func (c *Config) SetupFlags(fs *pflag.FlagSet) {
	fs.StringSliceVar(&c.ClusterAccessEndpoints, "cluster-access-endpoints", c.ClusterAccessEndpoints, "Direct Kubernetes endpoints: * allows global unicast addresses (including private networks); use host:port=IP rules to restrict, or an empty value to disable.")
	fs.StringVar(&c.TenantDomainWriter, "tenant-domain-writer", c.TenantDomainWriter, "Existing PostgreSQL role used by the tenant default-domain controller")
	fs.StringVar(&c.TenantDomainPoolCIDR, "tenant-domain-pool-cidr", c.TenantDomainPoolCIDR, "Reserved IPv4 /16 to /24 prefix to split into /24 tenant networks")
	fs.BoolVar(&c.RegistrySelfService, "registry-self-service", c.RegistrySelfService, "Allow tenant members with resource.write to manage their tenant's image registries.")
	fs.Int64Var(&c.StorageURLTTLSeconds, "storage-url-ttl-seconds", c.StorageURLTTLSeconds, "Maximum lifetime of a storage object download URL, from 1 to 300 seconds.")
	fs.StringVar(&c.Address, "addr", c.Address, "The address the API gateway binds to.")
	fs.StringVar(&c.DBConfigPath, "db-config", c.DBConfigPath, "Deprecated archive selection marker: a nonempty value enables core archive APIs; the file is not read.")
	fs.StringVar(&c.ApplicationDBConfigPath, "application-db-config", c.ApplicationDBConfigPath, "PostgreSQL config for Gateway settings and default accounts; imports legacy Secrets once before serving.")
	fs.StringVar(&c.NodeAllocationReader, "node-allocation-reader", c.NodeAllocationReader, "Grant SELECT on the node scheduling view to this existing PostgreSQL role during initialization")
	fs.BoolVar(&c.StorageManaged, "storage-managed", c.StorageManaged, "Require Gateway PostgreSQL and core services")
	fs.StringVar(&c.ApplicationDBMigrationConfigPath, "application-db-migration-config", c.ApplicationDBMigrationConfigPath, "Application database owner connection for automatic startup initialization")
	fs.BoolVar(&c.CoreSecurity, "core-security", c.CoreSecurity, "Use Server SSH key APIs over admin mTLS. Required with a PostgreSQL key store.")
	fs.BoolVar(&c.CoreArchive, "core-archive", c.CoreArchive, "Use core snapshot query and synchronous Job restore; requires Server PostgreSQL.")
	fs.StringVar(&c.ServerAddress, "server-address", c.ServerAddress, "The address of the rlark-server for certificate signing.")
	fs.BoolVar(&c.TenantMVP, "tenant-mvp", c.TenantMVP, "Limit the tenant API to single-workspace accounts and MVP administration.")
	fs.DurationVar(&c.JWTTokenTTL, "jwt-token-ttl", c.JWTTokenTTL, "The lifetime of UI JWT access tokens.")
	fs.BoolVar(&c.EnableSecretBackend, "enable-secret-backend", c.EnableSecretBackend, "Unsupported legacy option; Gateway startup rejects Secret archive storage.")
	fs.StringSliceVar(&c.SyncResources, "sync-resources", c.SyncResources, "Resources that query from persistence backend (jobs, tasks, workflows, nodes). Others query from KCP.")
	fs.BoolVar(&c.UseDatabaseUserSystem, "use-database-user-system", c.UseDatabaseUserSystem, "Enable database-backed user authentication system.")

	c.KubeClientConfig.SetupFlags(fs)
}
