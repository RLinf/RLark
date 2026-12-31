package kubernetes

import (
	"context"
	"strings"
	"testing"

	"github.com/rlinf/rlark/apps/rlarkadm/pkg/component"
	"github.com/rlinf/rlark/apps/rlarkadm/pkg/component/constants"
	"github.com/rlinf/rlark/apps/rlarkadm/pkg/component/types"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func databaseConfig() *types.DeployConfig {
	core := types.DBConfig{Host: "postgresql", Port: 5432, Database: "rlark_core", User: "core_runtime", Password: "core-test-only"}
	gateway := types.DBConfig{Host: "postgresql", Port: 5432, Database: "rlark_gateway", User: "gateway_runtime", Password: "gateway-test-only"}
	coreMigration, gatewayMigration := core, gateway
	coreMigration.User, gatewayMigration.User = "core_migration", "gateway_migration"
	return &types.DeployConfig{Plane: types.PlaneControl, DB: &core, GatewayDB: &gateway, DBMigration: &coreMigration, GatewayDBMigration: &gatewayMigration, Kubernetes: &types.KubernetesEnv{ManagementAPI: "kubernetes", ServerImage: "core:test", GatewayImage: "gateway:test", ImagePullSecrets: []string{"registry-auth"}}}
}

func TestDatabaseSecretsRepeatAndRefuseUnownedOrRelocated(t *testing.T) {
	ctx := context.Background()
	client := fake.NewClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: constants.Namespace, UID: "namespace-instance"}})
	cfg := databaseConfig()
	for range 2 {
		if err := PrepareDatabaseSecrets(ctx, client, cfg); err != nil {
			t.Fatal(err)
		}
	}
	secrets, err := client.CoreV1().Secrets(constants.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil || len(secrets.Items) != 4 {
		t.Fatalf("separate credentials missing: %v", err)
	}
	for _, s := range secrets.Items {
		if len(s.OwnerReferences) != 1 || s.OwnerReferences[0].UID != "namespace-instance" {
			t.Fatal("Secret lacks Namespace-instance ownership")
		}
	}
	cfg.DB.Database, cfg.DBMigration.Database = "new_core", "new_core"
	if err := PrepareDatabaseSecrets(ctx, client, cfg); err == nil || !strings.Contains(err.Error(), "relocation") {
		t.Fatalf("database relocation was not refused: %v", err)
	}
	cfg = databaseConfig()
	s, err := client.CoreV1().Secrets(constants.Namespace).Get(ctx, "rlark-core-db", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s.OwnerReferences[0].UID = "unknown-instance"
	if _, err := client.CoreV1().Secrets(constants.Namespace).Update(ctx, s, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := PrepareDatabaseSecrets(ctx, client, cfg); err == nil {
		t.Fatal("adopted Secret from another Namespace instance")
	}
}

func TestServicesMountOnlyTheirOwnInitializationCredentials(t *testing.T) {
	for _, native := range []bool{true, false} {
		for _, owner := range []string{"core", "gateway"} {
			t.Run(owner+map[bool]string{true: "-native", false: "-kcp"}[native], func(t *testing.T) {
				cfg := databaseConfig()
				if !native {
					cfg.Kubernetes.ManagementAPI = "kcp"
				}
				name := constants.ComponentServer
				if owner == "gateway" {
					name = constants.ComponentGateway
				}
				var selected types.Component
				for _, c := range component.ComponentsForPlane(cfg) {
					if c.Name == name {
						selected = c
					}
				}
				pod := component.Deployment(cfg, &selected).Spec.Template.Spec
				if len(pod.ImagePullSecrets) != 1 {
					t.Fatal("private registry credentials missing")
				}
				for _, v := range pod.Volumes {
					if v.Name == "db-owner" && (v.Secret == nil || v.Secret.SecretName != "rlark-"+owner+"-db-migration") {
						t.Fatal("service mounts another owner's database credentials")
					}
				}
				if native && !strings.Contains(strings.Join(pod.Containers[0].Args, " "), "--kube-namespace="+constants.Namespace) {
					t.Fatal("migration source Namespace differs from runtime")
				}
			})
		}
	}
}

func TestNodeAllocationSecret(t *testing.T) {
	ctx := t.Context()
	client := fake.NewClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: constants.Namespace, UID: "qa-instance"}})
	cfg := databaseConfig()
	reader := *cfg.GatewayDB
	reader.User, reader.Password = "reader", "reader-test-only"
	cfg.NodeAllocationDB = &reader
	for range 2 {
		if err := PrepareDatabaseSecrets(ctx, client, cfg); err != nil {
			t.Fatal(err)
		}
	}
	secrets := client.CoreV1().Secrets(constants.Namespace)
	s, err := secrets.Get(ctx, constants.NodeAllocationDBSecret, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want, err := component.DBConfigYAML(&reader)
	if err != nil || string(s.Data["db.yaml"]) != string(want) {
		t.Fatal("missing reader config")
	}
	s.OwnerReferences = nil
	if _, err = secrets.Update(ctx, s, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = PrepareDatabaseSecrets(ctx, client, cfg); err == nil {
		t.Fatal("adopted an unowned reader Secret")
	}
}
