package gateway

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/appdata"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/httpapi"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenantstore"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"
)

func (g *Gateway) initializeApplicationData(ctx context.Context, client kubernetes.Interface, resources metadata.Interface, namespace string) (users access.UserProvider, initErr error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cfg, err := appdata.LoadConfig(g.config.ApplicationDBConfigPath)
	if err != nil {
		return nil, err
	}
	store, err := appdata.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	// Run closes the connection on every exit, including partial initialization.
	g.applicationDB = store
	initialize := store.Initialize
	initializeAccess := store.InitializeClusterAccess
	// schemaDB is the connection used for DDL. Without a migration connection
	// the runtime role is expected to own the schema.
	schemaDB := store.DB()
	if g.config.ApplicationDBMigrationConfigPath != "" {
		ownerConfig, err := appdata.LoadConfig(g.config.ApplicationDBMigrationConfigPath)
		if err != nil {
			return nil, err
		}
		if ownerConfig.Host != cfg.Host || ownerConfig.Port != cfg.Port || ownerConfig.Database != cfg.Database || ownerConfig.SSLMode != cfg.SSLMode {
			return nil, fmt.Errorf("application initialization and runtime connections must target the same database")
		}
		owner, err := appdata.Open(ctx, ownerConfig)
		if err != nil {
			return nil, err
		}
		defer func() { initErr = errors.Join(initErr, owner.Close()) }()
		initialize = owner.Initialize
		schemaDB = owner.DB()
		initializeAccess = owner.InitializeClusterAccess
	}
	if err := initialize(ctx, func(ctx context.Context) (appdata.LegacyData, error) {
		if err := access.EnsureAuthSecret(ctx, client, namespace); err != nil {
			return appdata.LegacyData{}, err
		}
		settings, err := httpapi.LoadLegacyApplicationSettings(ctx, client, namespace)
		if err != nil {
			return appdata.LegacyData{}, err
		}
		secret, err := client.CoreV1().Secrets(namespace).Get(ctx, common.UIAuthSecretName, metav1.GetOptions{})
		if err != nil {
			return appdata.LegacyData{}, err
		}
		users, err := access.ImportSecretCredentials(ctx, secret)
		if err != nil {
			return appdata.LegacyData{}, err
		}
		hashes := map[string]string{}
		for _, user := range users {
			hashes[user.Username] = user.PasswordHash
		}
		return appdata.LegacyData{Settings: settings, PasswordHashes: hashes}, nil
	}); err != nil {
		return nil, fmt.Errorf("initialize application data: %w", err)
	}
	if _, _, err := store.LoadSettings(ctx); err != nil {
		return nil, fmt.Errorf("verify application runtime permissions: %w", err)
	}
	// Tenancy lives in the same extension database: tenant rows describe who
	// owns core resources, so they belong to Gateway application data rather
	// than to the core resource store. The schema is created through the
	// migration connection when one is configured, because the runtime role may
	// not hold DDL rights. The store shares this pool; Run closes it.
	if err := tenantstore.InitializeWithNodeReader(ctx, schemaDB, g.config.NodeAllocationReader); err != nil {
		return nil, fmt.Errorf("initialize tenancy schema: %w", err)
	}
	if err := tenantstore.ConfigureDomainPool(ctx, schemaDB, g.config.TenantDomainPoolCIDR, g.config.TenantDomainWriter); err != nil {
		return nil, fmt.Errorf("configure tenant default networks: %w", err)
	}
	tenancy := tenantstore.NewTenancyStore(bun.NewDB(store.DB(), pgdialect.New())).WithWorkloadCounter(workloadCounter{resources: resources})
	credentials, err := store.ListCredentials(ctx)
	if err != nil {
		return nil, fmt.Errorf("read application credentials: %w", err)
	}
	for _, credential := range credentials {
		if err := tenancy.SeedCredential(ctx, credential.ID, credential.PasswordHash); err != nil {
			return nil, err
		}
	}
	g.SetTenancy(tenancy)
	g.handler.SetApplicationSettings(store)
	accessCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	if err := initializeAccess(accessCtx); err != nil {
		log.FromContext(ctx).Error(err, "cluster access schema unavailable; retaining relay")
	} else {
		g.handler.SetClusterAccess(store)
	}
	if g.config.UseDatabaseUserSystem {
		return access.NewTenantDatabaseUserSystemProvider(store.DB()), nil
	}
	return access.NewStoreUserProvider(tenancy, tenancy), nil
}

func (g *Gateway) importLegacyNodeGrants(ctx context.Context, client versioned.Interface) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	store := tenantstore.NewTenancyStore(bun.NewDB(g.applicationDB.DB(), pgdialect.New()))
	return store.ImportDefaultNodeGrants(ctx, func(ctx context.Context, cutoff time.Time) ([]string, error) {
		return httpapi.LegacyDefaultNodes(ctx, client, cutoff)
	})
}
