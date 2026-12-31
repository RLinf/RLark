package component

import (
	"strings"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/deployment"
	"github.com/rlinf/rlark/apps/rlarkadm/pkg/component/constants"
)

func TestTenantNetworkDeployment(t *testing.T) {
	cfg := databaseTestConfig()
	w := *cfg.GatewayDB
	w.User, w.Password = "tenant_writer", "test-only-domain-password"
	cfg.TenantNetwork = &deployment.TenantNetworkConfig{Database: w, PoolCIDR: "10.241.0.0/16", PlatformCIDR: "10.240.0.0/24"}
	bootstrap, err := PostgreSQLBootstrapSQL(cfg)
	if err != nil || !strings.Contains(bootstrap, `CREATE ROLE "tenant_writer" LOGIN`) {
		t.Fatalf("writer bootstrap: %v", err)
	}
	for _, c := range ComponentsForPlane(cfg) {
		if c.Name != constants.ComponentControllerManager && c.Name != constants.ComponentGateway {
			continue
		}
		pod := Deployment(cfg, &c).Spec.Template.Spec
		args := strings.Join(pod.Containers[0].Args, " ")
		if c.Name == constants.ComponentGateway {
			if !strings.Contains(args, "--tenant-domain-writer=tenant_writer") || !strings.Contains(args, "--tenant-domain-pool-cidr=10.241.0.0/16") {
				t.Fatal(args)
			}
			continue
		}
		if !strings.Contains(args, "--tenant-domain-db-config="+constants.TenantDomainDBConfigPath) || !strings.Contains(args, "--global-domain-cidr=10.240.0.0/24") {
			t.Fatal(args)
		}
		var volume, mounted bool
		for _, v := range pod.Volumes {
			if v.Name == "tenant-domain-db" {
				volume = v.Secret != nil && v.Secret.SecretName == constants.TenantDomainDBSecret
			}
		}
		for _, v := range pod.Containers[0].VolumeMounts {
			if v.Name == "tenant-domain-db" {
				mounted = v.ReadOnly && v.MountPath == constants.TenantDomainDBConfigPath && v.SubPath == "db.yaml"
			}
		}
		if !volume || !mounted {
			t.Fatal("missing dedicated controller credential")
		}
	}
	cfg.TenantNetwork.Database.User = cfg.GatewayDB.User
	if err := cfg.ValidateDatabases(); err == nil {
		t.Fatal("accepted runtime user as controller")
	}
	cfg.TenantNetwork.Database = w
	cfg.TenantNetwork.PlatformCIDR = "10.241.1.0/24"
	if err := cfg.ValidateDatabases(); err == nil {
		t.Fatal("accepted overlapping prefixes")
	}
}

func TestTenantNetworkChart(t *testing.T) {
	if strings.Contains(renderChart(t), "--tenant-domain-") {
		t.Fatal("enabled tenant domains without tenant configuration")
	}
	args := "--set=tenantNetwork.poolCIDR=10.241.0.0/16,tenantNetwork.platformCIDR=10.240.0.0/24,tenantNetwork.database.user=writer,tenantNetwork.database.password=test-only,tenantNetwork.database.database=rlark_gateway,tenantNetwork.database.host=postgresql,tenantNetwork.database.port=5432"
	s := renderChart(t, args, "--set=postgresql.enabled=true,postgresql.user=bootstrap,postgresql.password=test-only")
	for _, want := range []string{"--tenant-domain-db-config=" + constants.TenantDomainDBConfigPath, "--global-domain-cidr=10.240.0.0/24", "mountPath: " + constants.TenantDomainDBConfigPath, "secretName: " + constants.TenantDomainDBSecret, "--tenant-domain-pool-cidr=10.241.0.0/16", "--tenant-domain-writer=writer", `CREATE ROLE "writer" LOGIN`} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q", want)
		}
	}
}
