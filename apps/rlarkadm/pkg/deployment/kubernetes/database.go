package kubernetes

import (
	"context"
	"fmt"
	"go.yaml.in/yaml/v2"

	"github.com/rlinf/rlark/apps/rlarkadm/pkg/component"
	"github.com/rlinf/rlark/apps/rlarkadm/pkg/component/constants"
	"github.com/rlinf/rlark/apps/rlarkadm/pkg/component/types"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// PrepareDatabaseSecrets keeps application and migration credentials in separate Secrets.
func PrepareDatabaseSecrets(ctx context.Context, client kubernetes.Interface, cfg *types.DeployConfig) error {
	if cfg.Plane != types.PlaneControl {
		return nil
	}
	if err := cfg.ValidateDatabases(); err != nil {
		return err
	}
	// A deployment update is not authorization to relocate durable data.
	connections := map[string]*types.DBConfig{"rlark-core-db": cfg.DB, "rlark-gateway-db": cfg.GatewayDB}
	if cfg.NodeAllocationDB != nil {
		connections[constants.NodeAllocationDBSecret] = cfg.NodeAllocationDB
	}
	if n := cfg.TenantNetwork; n != nil {
		connections[constants.TenantDomainDBSecret] = &n.Database
	}
	for name, next := range connections {
		secret, err := client.CoreV1().Secrets(constants.Namespace).Get(ctx, name, metav1.GetOptions{})
		if err == nil {
			if err := verifyDatabaseTarget(secret.Data["db.yaml"], next); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		} else if !apierrors.IsNotFound(err) {
			return err
		}
	}
	legacy, err := client.CoreV1().ConfigMaps(constants.Namespace).Get(ctx, "rlark-db-config", metav1.GetOptions{})
	if err == nil {
		if err := verifyDatabaseTarget([]byte(legacy.Data["db.yaml"]), cfg.DB); err != nil {
			return fmt.Errorf("legacy core database: %w", err)
		}
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	connections["rlark-core-db-migration"] = cfg.DBMigration
	connections["rlark-gateway-db-migration"] = cfg.GatewayDBMigration
	for name, config := range connections {
		data, err := component.DBConfigYAML(config)
		if err != nil {
			return err
		}
		if err := applyDatabaseSecret(ctx, client, name, map[string][]byte{"db.yaml": data}); err != nil {
			return err
		}
	}
	if cfg.Postgresql != nil && cfg.Postgresql.Enabled {
		if err := applyDatabaseSecret(ctx, client, "rlark-postgres-bootstrap", map[string][]byte{"user": []byte(cfg.Postgresql.User), "password": []byte(cfg.Postgresql.Password)}); err != nil {
			return err
		}
		sql, err := component.PostgreSQLBootstrapSQL(cfg)
		if err != nil {
			return err
		}
		return applyDatabaseSecret(ctx, client, "rlark-postgres-init", map[string][]byte{"init-db.sql": []byte(sql)})
	}
	return nil
}

func verifyDatabaseTarget(data []byte, next *types.DBConfig) error {
	var old types.DBConfig
	if err := yaml.Unmarshal(data, &old); err != nil {
		return fmt.Errorf("read stored database target: %w", err)
	}
	if old.Host != next.Host || old.Port != next.Port || old.Database != next.Database {
		return fmt.Errorf("database target change requires an explicit backup/restore migration; deployment refuses automatic relocation")
	}
	return nil
}

func applyDatabaseSecret(ctx context.Context, client kubernetes.Interface, name string, data map[string][]byte) error {
	namespace, err := client.CoreV1().Namespaces().Get(ctx, constants.Namespace, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if namespace.UID == "" {
		return fmt.Errorf("database Secret ownership requires a Namespace UID")
	}
	owner := metav1.OwnerReference{APIVersion: "v1", Kind: "Namespace", Name: namespace.Name, UID: namespace.UID}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: constants.Namespace, OwnerReferences: []metav1.OwnerReference{owner}, Labels: map[string]string{"rlark.io/storage-owner": "rlarkadm"}}, Data: data}
	old, err := client.CoreV1().Secrets(constants.Namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = client.CoreV1().Secrets(constants.Namespace).Create(ctx, secret, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	if old.Labels["rlark.io/storage-owner"] != "rlarkadm" {
		return fmt.Errorf("database Secret %s has unproven ownership", name)
	}
	owned := false
	for _, reference := range old.OwnerReferences {
		if reference.APIVersion == owner.APIVersion && reference.Kind == owner.Kind && reference.Name == owner.Name && reference.UID == owner.UID {
			owned = true
		}
	}
	if !owned {
		return fmt.Errorf("database Secret %s belongs to an unknown Namespace instance", name)
	}
	secret.ResourceVersion = old.ResourceVersion
	_, err = client.CoreV1().Secrets(constants.Namespace).Update(ctx, secret, metav1.UpdateOptions{})
	return err
}
