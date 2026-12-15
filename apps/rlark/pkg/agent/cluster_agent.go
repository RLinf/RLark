package agent

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"golang.org/x/sync/errgroup"
	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/addon"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/clusterupgradejob"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/delivery"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/node"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/pod"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task"
	kubernetesruntime "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/runtime/kubernetes"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	rlarkmetrics "github.com/rlinf/rlark/apps/rlark/pkg/metrics"
)

// clusterAgent manages cluster-level operations (controller manager).
type clusterAgent struct {
	a     *Agent
	start func(context.Context) error
}

// Build installs the complete cluster role without starting managers or watches.
func (c *clusterAgent) Build(ctx context.Context) error {
	logger := log.FromContext(ctx).WithName("clusterAgent")
	ctrl.SetLogger(logger)

	agentType := string(c.a.config.RuntimeKind())
	clusterID := c.a.config.ClientConfig.ServerNamespace
	logger.Info("agent configured", "agentType", agentType, "cluster", clusterID)
	if clusterID == "" {
		return fmt.Errorf("cluster ID is empty")
	}

	// Controller-runtime's metrics server uses its own registry (ctrlmetrics.Registry),
	// which its init() populates with workqueue/controller metrics and the
	// standard Go + Process collectors. RLark business packages register on
	// rlarkmetrics.Registry (agent, nodeserver, sshdialer, server, …) — that
	// registry deliberately omits the Go/Process collectors so merging it with
	// ctrlmetrics.Registry does not produce duplicate families. We disable the
	// built-in server here and start our own below that merges both registries
	// via prometheus.Gatherers so a single scrape sees every metric emitted in
	// the process.
	mm, err := ctrl.NewManager(c.a.managementConfig, ctrl.Options{
		Scheme:                 controllers.MgmtScheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: c.a.config.ProbeBindAddress,
		Cache: cache.Options{
			DefaultNamespaces: map[string]cache.Config{
				clusterID: {},
			},
		},
	})
	if err != nil {
		return fmt.Errorf("create management manager: %w", err)
	}
	// Liveness: 纯进程存活检查，不依赖任何外部资源
	// —— 外部故障不能通过重启修复（和 control-plane controller-manager 同原则）。
	if err := mm.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return fmt.Errorf("setup health check: %w", err)
	}
	// Readiness: informer cache 必须已同步，controller 才能安全处理工作。
	if err := mm.AddReadyzCheck("informer-cache-sync", func(req *http.Request) error {
		ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
		defer cancel()
		if !mm.GetCache().WaitForCacheSync(ctx) {
			return fmt.Errorf("informer cache has not synced")
		}
		return nil
	}); err != nil {
		return fmt.Errorf("setup ready check: %w", err)
	}
	mclient, err := client.New(c.a.managementConfig, client.Options{Scheme: controllers.MgmtScheme})
	if err != nil {
		return fmt.Errorf("create management direct client: %w", err)
	}

	bc := base.Controller{
		ManagementClient:    mclient,
		ManagementNamespace: clusterID,
		AgentType:           agentType,
		Image:               c.a.config.Image,
	}

	var lm interface {
		Start(ctx context.Context) error
		Add(manager.Runnable) error
	}
	var localManager ctrl.Manager

	switch rlarkv1alpha1.AgentType(agentType) {
	case rlarkv1alpha1.AgentTypeKubernetes:
		if c.a.localKubeConfig == nil {
			return fmt.Errorf("local kube config is required for kubernetes agent")
		}
		m, err := ctrl.NewManager(c.a.localKubeConfig, ctrl.Options{
			Scheme:  controllers.MgmtScheme,
			Metrics: metricsserver.Options{BindAddress: "0"},
		})
		if err != nil {
			return fmt.Errorf("create local manager: %w", err)
		}
		lclient, err := client.New(c.a.localKubeConfig, client.Options{Scheme: controllers.MgmtScheme})
		if err != nil {
			return fmt.Errorf("create local direct client: %w", err)
		}
		transport, err := rest.TransportFor(c.a.localKubeConfig)
		if err != nil {
			return fmt.Errorf("create local Kubernetes HTTP transport: %w", err)
		}
		bc.LocalKubeClient = lclient
		bc.LocalKubeCachedClient = m.GetClient()
		bc.LocalKubeHTTP = &http.Client{
			Transport: transport,
			Timeout:   10 * time.Second,
		}
		bc.LocalKubeAPIHost = c.a.localKubeConfig.Host
		bc.LocalKubeConfig = c.a.localKubeConfig
		lm = m
		localManager = m

	case rlarkv1alpha1.AgentTypeDocker:
		// TODO: initialize Docker controller manager
		return fmt.Errorf("docker agent is not implemented yet")

	case rlarkv1alpha1.AgentTypeRaw:
		// TODO: initialize Raw controller manager
		return fmt.Errorf("raw agent is not implemented yet")

	default:
		return fmt.Errorf("unknown AgentType: %s", agentType)
	}

	// Resolve the version-dependent Runtime capability once, before any Task is
	// realized, so that lowering stays a pure function of desired state and an
	// already-resolved capability.
	capabilities, err := c.resolveKubernetesCapabilities(ctx, bc.LocalKubeConfig)
	if err != nil {
		return err
	}
	execution := c.a.config.Execution
	execution.RestartableInitContainers = capabilities.NativeSidecarContainers

	// Setup Task controllers
	taskAssembly, err := task.BuildKubernetesTaskAssembly(ctx, task.KubernetesTaskAssemblyInput{
		ManagementClient: mclient, ManagementNamespace: clusterID,
		LocalClient: bc.LocalKubeClient, LocalCachedClient: bc.LocalKubeCachedClient,
		LocalHTTP: bc.LocalKubeHTTP, LocalAPIHost: bc.LocalKubeAPIHost, LocalConfig: bc.LocalKubeConfig,
		Mapper: localManager.GetRESTMapper(), Execution: execution,
		PullWorkers: c.a.config.ControllerConcurrency.TaskPull, PushWorkers: c.a.config.ControllerConcurrency.TaskRuntimePush,
		ResyncPeriod: c.a.config.TaskRuntimeResyncPeriod,
	})
	if err != nil {
		return fmt.Errorf("build Task execution assembly: %w", err)
	}
	if err := taskAssembly.Setup(mm, localManager); err != nil {
		return fmt.Errorf("install Task execution assembly: %w", err)
	}

	// Setup Node controllers
	nodeController := bc
	nodeController.PushMaxConcurrentReconciles = c.a.config.ControllerConcurrency.NodePush
	nc := node.NewNodeController(nodeController)
	if err := lm.Add(node.NewOfflineSweeper(nc, 0)); err != nil {
		return fmt.Errorf("setup node offline sweeper: %w", err)
	}
	if err := node.IndexLocalFields(ctx, localManager); err != nil {
		return fmt.Errorf("index local fields for node controller: %w", err)
	}
	if err := nc.SetupPullController(mm); err != nil {
		return fmt.Errorf("setup node pull controller: %w", err)
	}
	if err := nc.SetupPushController(lm); err != nil {
		return fmt.Errorf("setup node push controller: %w", err)
	}

	// Setup Pod controllers (push-only: reports local K8s Pods to management Pod CRs)
	podController := bc
	podController.PushMaxConcurrentReconciles = c.a.config.ControllerConcurrency.PodPush
	pc := pod.NewPodController(podController)
	if err := lm.Add(pod.NewOrphanSweeper(pc, c.a.config.PodOrphanSweepInterval, c.a.config.PodOrphanSweepPageSize, c.a.config.PodStaleTTL)); err != nil {
		return fmt.Errorf("setup pod orphan sweeper: %w", err)
	}
	if err := pc.SetupPullController(mm); err != nil {
		return fmt.Errorf("setup pod pull controller: %w", err)
	}
	if err := pc.SetupPushController(lm); err != nil {
		return fmt.Errorf("setup pod push controller: %w", err)
	}
	if err := pc.SetupSignalController(localManager, pod.SignalControllerConfig{
		Enabled:   !capabilities.NativeSidecarContainers,
		OwnerKind: batchv1.SchemeGroupVersion.WithKind("Job"),
	}); err != nil {
		return fmt.Errorf("setup pod signal controller: %w", err)
	}

	// Setup Addon controllers (pull-only: watches management Addon CRs and deploys to local cluster)
	addonController := bc
	addonController.PullMaxConcurrentReconciles = c.a.config.ControllerConcurrency.AddonPull
	ac := addon.NewAddonController(addonController)
	if err := ac.SetupPullController(mm); err != nil {
		return fmt.Errorf("setup addon pull controller: %w", err)
	}
	if err := ac.SetupPushController(lm); err != nil {
		return fmt.Errorf("setup addon push controller: %w", err)
	}

	// Setup ClusterUpgradeJob controller (pull-only: watches management ClusterUpgradeJob CRs and triggers upgrade on local cluster)
	clusterUpgradeJobController := bc
	clusterUpgradeJobController.PullMaxConcurrentReconciles = 1
	cujc := clusterupgradejob.NewClusterUpgradeJobController(clusterUpgradeJobController)
	if err := cujc.SetupPullController(mm); err != nil {
		return fmt.Errorf("setup cluster upgrade job pull controller: %w", err)
	}

	deliveryReconciler, err := delivery.New(c.a.localKubeConfig, mclient, bc.LocalKubeClient, clusterID)
	if err != nil {
		return fmt.Errorf("create delivery controller: %w", err)
	}
	if err := deliveryReconciler.Setup(mm, localManager); err != nil {
		return fmt.Errorf("setup delivery controller: %w", err)
	}

	// mergedMetricsHandler exposes every metric collected in this process:
	// controller-runtime's workqueue/controller metrics plus Go + Process
	// collectors live in ctrlmetrics.Registry (populated by its init()), while
	// RLark data-plane packages (agent, nodeserver, sshdialer, server, …)
	// register their collectors against rlarkmetrics.Registry. RLark's
	// registry does NOT include Go/Process collectors, so merging the two
	// Gatherers produces no duplicate families — unlike the previous
	// prometheus.DefaultGatherer merge which collided with ctrlmetrics.Registry's
	// own Go/Process collectors.
	mergedMetricsHandler := promhttp.HandlerFor(
		prometheus.Gatherers{ctrlmetrics.Registry, rlarkmetrics.Registry},
		promhttp.HandlerOpts{},
	)
	c.start = func(ctx context.Context) error {
		eg, runCtx := errgroup.WithContext(ctx)
		eg.Go(func() error { return mm.Start(runCtx) })
		eg.Go(func() error { return lm.Start(runCtx) })
		if bind := c.a.config.MetricsBindAddress; bind != "0" {
			srv := &http.Server{Addr: bind, Handler: mergedMetricsHandler}
			eg.Go(func() error {
				logger.Info("cluster agent merged metrics listening", "address", bind)
				return serveHTTP(runCtx, srv, srv.ListenAndServe)
			})
		}
		return eg.Wait()
	}
	return nil
}

// Run starts an already built cluster role.
func (c *clusterAgent) Run(ctx context.Context) error {
	if c.start == nil {
		return fmt.Errorf("cluster role must be built before starting")
	}
	return c.start(ctx)
}

// legacySidecarContainersEnv is the deprecated switch that predates the
// --sidecar-containers option. It is still honored so that existing
// deployments keep working, and only while the option is left at auto.
const legacySidecarContainersEnv = "KUBERNETES_SUPPORT_SIDECAR_FEATURE"

// resolveKubernetesCapabilities turns the configured sidecar containers mode
// into the capability the Kubernetes Runtime lowering must assume. The
// automatic mode discovers the local API Server version and fails instead of
// guessing, because a wrong assumption silently changes realized Pod shape.
func (c *clusterAgent) resolveKubernetesCapabilities(ctx context.Context, localConfig *rest.Config) (kubernetesruntime.Capabilities, error) {
	logger := log.FromContext(ctx).WithName("clusterAgent")
	mode, err := kubernetesruntime.ParseSidecarContainersMode(c.a.config.SidecarContainers)
	if err != nil {
		return kubernetesruntime.Capabilities{}, err
	}
	if mode == kubernetesruntime.SidecarContainersAuto && os.Getenv(legacySidecarContainersEnv) == "false" {
		logger.Info("the "+legacySidecarContainersEnv+" environment variable is deprecated, use --sidecar-containers=disabled instead",
			"sidecarContainersMode", string(kubernetesruntime.SidecarContainersDisabled))
		mode = kubernetesruntime.SidecarContainersDisabled
	}
	var discoverer kubernetesruntime.ServerVersionDiscoverer
	if mode == kubernetesruntime.SidecarContainersAuto {
		discoverer, err = kubernetesruntime.NewServerVersionDiscoverer(localConfig)
		if err != nil {
			return kubernetesruntime.Capabilities{}, err
		}
	}
	capabilities, err := kubernetesruntime.ResolveCapabilities(ctx, mode, discoverer)
	if err != nil {
		return kubernetesruntime.Capabilities{}, fmt.Errorf("resolve Kubernetes Runtime capabilities: %w", err)
	}
	logger.Info("resolved Kubernetes Runtime capabilities",
		"sidecarContainersMode", string(mode), "nativeSidecarContainers", capabilities.NativeSidecarContainers)
	return capabilities, nil
}
