package controllermanager

import (
	"testing"
	"time"

	"github.com/spf13/pflag"
	"k8s.io/client-go/rest"
)

func TestDefaultControllerConcurrency(t *testing.T) {
	config := DefaultConfig()
	got := config.ControllerConcurrency
	if got.Job != 8 || got.Task != 8 || got.Workflow != 8 || got.Node != 8 || got.Domain != 8 || got.Cluster != 8 ||
		got.JobSync != 8 || got.TaskSync != 8 || got.WorkflowSync != 8 || got.NodeSync != 8 ||
		got.Archive != 8 {
		t.Fatalf("default controller concurrency = %+v, want all 8", got)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("default controller concurrency is invalid: %v", err)
	}
}

func TestControllerConcurrencyFlags(t *testing.T) {
	config := DefaultConfig()
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	config.SetupFlags(fs)
	if err := fs.Parse([]string{
		"--job-controller-workers=1",
		"--task-controller-workers=2",
		"--workflow-controller-workers=3",
		"--node-controller-workers=4",
		"--domain-controller-workers=5",
		"--cluster-controller-workers=6",
		"--job-sync-controller-workers=7",
		"--task-sync-controller-workers=8",
		"--workflow-sync-controller-workers=9",
		"--node-sync-controller-workers=10",
		"--archive-controller-workers=11",
	}); err != nil {
		t.Fatal(err)
	}
	want := ControllerConcurrencyConfig{
		Job: 1, Task: 2, Workflow: 3, Node: 4, Domain: 5, Cluster: 6,
		JobSync: 7, TaskSync: 8, WorkflowSync: 9, NodeSync: 10,
		Archive: 11,
	}
	if config.ControllerConcurrency != want {
		t.Fatalf("controller concurrency = %+v, want %+v", config.ControllerConcurrency, want)
	}
}

func TestControllerConcurrencyValidation(t *testing.T) {
	config := defaultControllerConcurrencyConfig()
	config.Domain = 0
	if err := config.Validate(); err == nil {
		t.Fatal("expected validation error for zero Domain workers")
	}
}

func TestNodeHeartbeatFlagsAndValidation(t *testing.T) {
	config := DefaultConfig()
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	config.SetupFlags(fs)
	if err := fs.Parse([]string{"--node-heartbeat-timeout=90s", "--node-heartbeat-grace-period=20s"}); err != nil {
		t.Fatal(err)
	}
	if config.NodeHeartbeatTimeout != 90*time.Second || config.NodeHeartbeatGracePeriod != 20*time.Second {
		t.Fatalf("node heartbeat config = timeout %s, grace %s", config.NodeHeartbeatTimeout, config.NodeHeartbeatGracePeriod)
	}
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}
	config.NodeHeartbeatGracePeriod = -time.Second
	if err := config.Validate(); err == nil {
		t.Fatal("expected validation error for negative grace period")
	}
}

func TestLeaderElectionFlags(t *testing.T) {
	config := DefaultConfig()
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	config.SetupFlags(fs)
	if err := fs.Parse([]string{"--leader-election=false", "--leader-election-key=custom-lock"}); err != nil {
		t.Fatal(err)
	}
	if config.LeaderElection.Enabled || config.LeaderElection.Key != "custom-lock" {
		t.Fatalf("leader election config = %+v", config.LeaderElection)
	}
}

func TestManagerOptionsDisabledLeaderElectionAllowsEmptyKey(t *testing.T) {
	config := DefaultConfig()
	config.LeaderElection.Enabled = false
	config.LeaderElection.Key = ""
	options, err := managerOptions(config, &rest.Config{Host: "https://127.0.0.1"})
	if err != nil {
		t.Fatalf("managerOptions() error = %v", err)
	}
	if options.LeaderElection {
		t.Fatal("leader election unexpectedly enabled")
	}
}

func TestManagerOptionsUsesLeaderElectionIdentity(t *testing.T) {
	config := DefaultConfig()
	config.KubeClientConfig.Namespace = "rlark-system"
	config.LeaderElection.Identity = "controller-1"
	options, err := managerOptions(config, &rest.Config{Host: "https://127.0.0.1"})
	if err != nil {
		t.Fatalf("managerOptions() error = %v", err)
	}
	if options.LeaderElectionResourceLockInterface == nil {
		t.Fatal("custom leader election lock was not configured")
	}
	if options.LeaderElectionResourceLockInterface.Identity() != "controller-1" {
		t.Fatalf("lock identity = %q, want controller-1", options.LeaderElectionResourceLockInterface.Identity())
	}
	if options.LeaderElectionResourceLockInterface.Describe() != "rlark-system/rlark-controller-manager" {
		t.Fatalf("lock = %q", options.LeaderElectionResourceLockInterface.Describe())
	}
}

func TestNodeAllocationConfigPrecedence(t *testing.T) {
	t.Setenv("RLARK_NODE_ALLOCATION_DB_CONFIG", "/etc/rlark/reader.yaml")
	cfg := DefaultConfig()
	if cfg.NodeAllocationDBConfigPath != "/etc/rlark/reader.yaml" || cfg.DBConfigPath != "" {
		t.Fatal("allocation connection must be independent of core storage")
	}
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	cfg.SetupFlags(fs)
	if err := fs.Parse([]string{"--node-allocation-db-config=/custom.yaml"}); err != nil || cfg.NodeAllocationDBConfigPath != "/custom.yaml" {
		t.Fatalf("explicit allocation config did not override environment: %v", err)
	}
}
