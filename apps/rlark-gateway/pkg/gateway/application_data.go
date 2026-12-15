package gateway

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/appdata"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/httpapi"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

func (g *Gateway) initializeApplicationData(ctx context.Context, client kubernetes.Interface, namespace string) (users access.UserProvider, initErr error) {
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
	if err := store.VerifyInitialized(ctx); err != nil {
		return nil, fmt.Errorf("verify application runtime permissions: %w", err)
	}
	g.handler.SetApplicationSettings(store)
	return access.NewDatabaseUserProvider(store), nil
}
