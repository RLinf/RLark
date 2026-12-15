package httpapi

import (
	"time"

	"github.com/spf13/pflag"

	"github.com/rlinf/rlark/apps/rlark/pkg/configs"
)

// Config holds the configuration for the API gateway.
type Config struct {
	// Address is the address the API gateway binds to.
	Address string

	// KubeClientConfig is the Kubernetes client configuration.
	KubeClientConfig configs.KubernetesClientConfig

	// DBConfigPath is the file path to the database configuration (e.g., YAML or JSON).
	DBConfigPath string

	// ApplicationDBConfigPath selects Gateway-owned application storage.
	// Empty retains the Secret-backed application path during migration rollout.
	ApplicationDBConfigPath          string
	StorageManaged                   bool
	ApplicationDBMigrationConfigPath string

	// CoreSecurity selects Server-owned SSH key APIs during staged rollout.
	CoreSecurity bool
	CoreArchive  bool

	// ServerAddress is the address of the rlark-server for certificate signing.
	ServerAddress string

	// JWTTokenTTL is the lifetime of a UI access token.
	JWTTokenTTL time.Duration

	// EnableSecretBackend 启用 Secret Backend（测试/CI 模式）。
	// 未配置 PostgreSQL 时，用 K8s Secret 存归档快照。
	EnableSecretBackend bool

	// SyncResources 指定哪些资源走持久化 Backend 查询（PG 或 Secret）。
	// 默认已同步的资源：jobs, tasks, workflows, nodes。
	// 未列出的资源（如 pods, domains, addons）走 KCP 查询。
	SyncResources []string
}

// DefaultConfig returns a Config with sensible defaults.
func DefaultConfig() Config {
	return Config{
		Address:          ":8080",
		ServerAddress:    "https://rlark-server.rlark-system.svc:8443",
		JWTTokenTTL:      8 * time.Hour,
		KubeClientConfig: configs.DefaultKubernetesClientConfig(),
		SyncResources:    []string{"jobs", "tasks", "workflows", "nodes"},
	}
}

// SetupFlags registers command-line flags for the configuration.
func (c *Config) SetupFlags(fs *pflag.FlagSet) {
	fs.StringVar(&c.Address, "addr", c.Address, "The address the API gateway binds to.")
	fs.StringVar(&c.DBConfigPath, "db-config", c.DBConfigPath, "Deprecated archive selection marker: a nonempty value enables core archive APIs; the file is not read.")
	fs.StringVar(&c.ApplicationDBConfigPath, "application-db-config", c.ApplicationDBConfigPath, "PostgreSQL config for Gateway settings and default accounts; imports legacy Secrets once before serving.")
	fs.BoolVar(&c.StorageManaged, "storage-managed", c.StorageManaged, "Require Gateway PostgreSQL and core services")
	fs.StringVar(&c.ApplicationDBMigrationConfigPath, "application-db-migration-config", c.ApplicationDBMigrationConfigPath, "Application database owner connection for automatic startup initialization")
	fs.BoolVar(&c.CoreSecurity, "core-security", c.CoreSecurity, "Use Server-owned SSH key APIs; requires Server database initialization and legacy key migration.")
	fs.BoolVar(&c.CoreArchive, "core-archive", c.CoreArchive, "Use core snapshot query and synchronous Job restore; requires Server PostgreSQL.")
	fs.StringVar(&c.ServerAddress, "server-address", c.ServerAddress, "The address of the rlark-server for certificate signing.")
	fs.DurationVar(&c.JWTTokenTTL, "jwt-token-ttl", c.JWTTokenTTL, "The lifetime of UI JWT access tokens.")
	fs.BoolVar(&c.EnableSecretBackend, "enable-secret-backend", c.EnableSecretBackend, "Unsupported legacy option; Gateway startup rejects Secret archive storage.")
	fs.StringSliceVar(&c.SyncResources, "sync-resources", c.SyncResources, "Resources that query from persistence backend (jobs, tasks, workflows, nodes). Others query from KCP.")

	c.KubeClientConfig.SetupFlags(fs)
}
