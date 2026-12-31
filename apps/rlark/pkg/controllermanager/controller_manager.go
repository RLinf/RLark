package controllermanager

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"golang.org/x/sync/errgroup"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/archive"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/cluster"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/controller"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/domain"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/job"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/node"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/replication"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/sweep"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/sync"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/task"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/upgrade"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/workflow"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	rlarkmetrics "github.com/rlinf/rlark/apps/rlark/pkg/metrics"
	archivestore "github.com/rlinf/rlark/apps/rlark/pkg/persistence"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// Reconciler reconciles resources.
type Reconciler interface {
	SetupWithManager(ctrl.Manager) error
}

var (
	scheme = runtime.NewScheme()
)

// cacheSyncProbeTimeout bounds how long a single readiness probe waits for the
// informer cache. It is short on purpose: the probe only has to answer "synced
// yet?", and the kubelet will ask again.
const cacheSyncProbeTimeout = 2 * time.Second

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(rlarkv1alpha1.AddToScheme(scheme))
}

// ControllerManager owns the controller-runtime manager together with the
// runnables that must not be subject to its startup ordering.
type ControllerManager struct {
	mgr     manager.Manager
	monitor *managementHealthMonitor
}

// Start runs the manager and, when configured, the management reachability
// monitor, and returns when either stops.
//
// The monitor runs beside the manager instead of as one of its runnables.
// controller-runtime starts non-cache runnables only after every informer
// cache has synced, and a management API the process can no longer reach is
// exactly what keeps those caches from syncing: registered as a runnable, the
// monitor would never probe in the one scenario it exists for. It is also not
// gated on leader election, because a replica that lost the management API
// cannot renew the leader lease either.
func (c *ControllerManager) Start(ctx context.Context) error {
	if c.monitor == nil {
		return c.mgr.Start(ctx)
	}
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() error { return c.monitor.Start(ctx) })
	group.Go(func() error { return c.mgr.Start(ctx) })
	return group.Wait()
}

// New creates a new instance.
func New(config Config) (result *ControllerManager, initErr error) {
	var database, allocationDB *db.DB
	defer func() {
		if initErr != nil && allocationDB != nil {
			initErr = errors.Join(initErr, allocationDB.Close())
		}
		if initErr != nil && database != nil {
			initErr = errors.Join(initErr, database.Close())
		}
	}()
	logger := log.GetLogger()
	ctrl.SetLogger(logger)
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("validate controller manager config: %w", err)
	}

	restConfig, err := config.KubeClientConfig.BuildRestConfig()
	if err != nil {
		return nil, fmt.Errorf("build Kubernetes client config: %w", err)
	}
	options, err := managerOptions(config, restConfig)
	if err != nil {
		return nil, err
	}
	mgr, err := ctrl.NewManager(restConfig, options)
	if err != nil {
		return nil, fmt.Errorf("create manager: %w", err)
	}
	// Every reconcile pass in this process is classified and recorded by the
	// same shell, so the collectors are registered once here and shared. The
	// EventRecorder is per controller because its name becomes the event
	// source, which is how an operator tells which controller spoke.
	reconcileMetrics, err := controller.NewMetrics(ctrlmetrics.Registry)
	if err != nil {
		return nil, fmt.Errorf("register controller metrics: %w", err)
	}
	shellFor := func(name string) controller.Shell {
		// GetEventRecorderFor is deprecated in favour of the events/v1 style
		// recorder, whose Eventf additionally requires a related object and an
		// action verb. Both recorders share one broadcaster and still write
		// core/v1 Events, so switching is an event-semantics change rather than
		// a correctness fix; it is deliberately kept out of this change.
		return controller.NewShell(reconcileMetrics, mgr.GetEventRecorderFor(name)) //nolint:staticcheck
	}

	replicationReconciler, err := replication.New(restConfig, mgr.GetClient())
	if err != nil {
		return nil, fmt.Errorf("create replication controller: %w", err)
	}
	replicationReconciler.Shell = shellFor("resource-replication-controller")

	var nodeAllocations job.NodeAllocationReader
	if config.NodeAllocationDBConfigPath != "" {
		allocationDB, err = db.OpenFromFileConfig(config.NodeAllocationDBConfigPath)
		if err != nil {
			return nil, fmt.Errorf("open node allocation database: %w", err)
		}
		nodeAllocations = job.PostgresNodeAllocations{DB: allocationDB.DB.DB}
	}
	if config.DomainDBConfigPath != "" {
		defaults, err := domain.NewDefaults(mgr.GetAPIReader(), mgr.GetClient(), config.DomainDBConfigPath, config.GlobalDomainCIDR)
		if err != nil {
			return nil, err
		}
		if err := mgr.Add(defaults); err != nil {
			return nil, err
		}
	}
	reconcilers := []Reconciler{
		replicationReconciler,
		&job.Reconciler{
			NodeAllocations:         nodeAllocations,
			Client:                  mgr.GetClient(),
			Scheme:                  scheme,
			MaxConcurrentReconciles: config.ControllerConcurrency.Job,
			Shell:                   shellFor("job-controller"),
		},
		&task.Reconciler{
			Client:                  mgr.GetClient(),
			Scheme:                  scheme,
			MaxConcurrentReconciles: config.ControllerConcurrency.Task,
			Shell:                   shellFor("task-controller"),
			Resync:                  config.TaskFreshness,
		},
		&node.Reconciler{
			Client:                  mgr.GetClient(),
			Scheme:                  scheme,
			MaxConcurrentReconciles: config.ControllerConcurrency.Node,
			LeaseTimeout:            config.NodeHeartbeatTimeout,
			LeaseGracePeriod:        config.NodeHeartbeatGracePeriod,
			Shell:                   shellFor("node-controller"),
		},
		&cluster.Reconciler{
			Client:                  mgr.GetClient(),
			Scheme:                  scheme,
			MaxConcurrentReconciles: config.ControllerConcurrency.Cluster,
			Shell:                   shellFor("cluster-controller"),
		},
		&domain.Reconciler{
			Client:                  mgr.GetClient(),
			Scheme:                  scheme,
			MaxConcurrentReconciles: config.ControllerConcurrency.Domain,
			Shell:                   shellFor("domain-controller"),

			KubeClientConfig: config.KubeClientConfig,
			ServerAddress:    config.ServerAddress,
		},
		&upgrade.Reconciler{
			Client:                  mgr.GetClient(),
			Scheme:                  scheme,
			MaxConcurrentReconciles: 1, // Only one instance to aggregate status
		},
	}

	// The sweeper reads through the API server rather than the informer cache:
	// it lists in pages, and the cache reader rejects a List that carries a
	// continue token. Writes still go through the cached client so the delete
	// and the mark are observed by the same controllers as any other write.
	orphanSweeper, err := sweep.New(mgr.GetAPIReader(), mgr.GetClient(), shellFor("orphan-sweeper"), config.OrphanSweep,
		domain.OrphanPeerRule(),
		job.OrphanTaskRule(),
	)
	if err != nil {
		return nil, fmt.Errorf("create orphan sweeper: %w", err)
	}
	reconcilers = append(reconcilers, orphanSweeper)

	// 初始化持久化后端：优先 PG，否则用 Secret（测试模式）
	var backend archivestore.Backend

	if config.StorageManaged && (config.DBConfigPath == "" || config.EnableSecretBackend) {
		return nil, fmt.Errorf("managed Controller Manager requires PostgreSQL and rejects Secret persistence")
	}
	if config.DBConfigPath != "" {
		dbConfig := db.DefaultConfig()
		data, err := os.ReadFile(config.DBConfigPath)
		if err != nil {
			return nil, fmt.Errorf("read database config file: %w", err)
		}
		if err := db.UnmarshalConfig(data, &dbConfig); err != nil {
			return nil, fmt.Errorf("unmarshal database config: %w", err)
		}
		database, err = db.Open(dbConfig)
		if err != nil {
			return nil, fmt.Errorf("open database: %w", err)
		}
		ctx := context.Background()
		verify := database.Migrate
		if config.StorageManaged {
			verify = database.VerifyMigrations
		}
		if err := verify(ctx); err != nil {
			return nil, fmt.Errorf("run database migrations: %w", err)
		}
		if err := mgr.AddReadyzCheck("postgresql", func(req *http.Request) error {
			ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
			defer cancel()
			return database.HealthCheck(ctx)
		}); err != nil {
			return nil, err
		}
		logger.Info("database connected and migrated")
		wrappedPG := archivestore.NewWrappedBackend(
			archivestore.NewPostgresBackend(database.DB),
			controller.ProviderPersistencePostgres,
			reconcileMetrics,
		)
		backend = wrappedPG
		// Register the health probe loop as a manager Runnable so its
		// lifecycle is tied to the manager: it starts when the manager starts
		// (after informer cache sync) and stops cleanly when the manager
		// stops. We deliberately do NOT start a raw goroutine here — that
		// would either leak (if context.Background) or get immediately
		// canceled when New() returns.
		if err := mgr.Add(&providerHealthRunnable{
			probe: func(ctx context.Context) bool {
				return wrappedPG.HealthProbe(ctx)
			},
			metrics:  reconcileMetrics,
			provider: controller.ProviderPersistencePostgres,
		}); err != nil {
			return nil, fmt.Errorf("register postgres health loop: %w", err)
		}
	} else if config.EnableSecretBackend {
		// Secret Backend：测试/CI 模式，用 K8s Secret 存归档快照。
		backend = archivestore.NewWrappedBackend(
			archivestore.NewSecretBackend(mgr.GetClient(), config.KubeClientConfig.DefaultNamespace()),
			controller.ProviderPersistenceSecret,
			reconcileMetrics,
		)
		logger.Info("using Secret backend for persistence (test mode)")
	} else {
		// Running without a persistence backend is a supported configuration,
		// not a failure: it only means the sync and archive controllers stay
		// off. Logging it at error level made every such deployment look broken
		// and trained operators to ignore real errors.
		logger.Info("no persistence backend configured; snapshot sync and archive controllers are disabled")
	}

	// Tenant administration state is owned outside the core, by the
	// user-platform extension, and lives in that extension's own store. This
	// process is not configured with that store, so the gate is left unset here
	// and the owner of tenant administration injects it. A nil gate keeps Job
	// derivation ungated instead of silently removing the controller.
	var workloadGate tenant.WorkloadGate

	// The Workflow controller is registered here rather than in the literal
	// above because it sits behind the tenant WorkloadGate, which is wired only
	// after configuration is resolved. It is always registered without a gate
	// when tenant administration is not configured, so derivation stays
	// ungated rather than the controller disappearing.
	reconcilers = append(reconcilers, &workflow.Reconciler{
		Client:                  mgr.GetClient(),
		Scheme:                  scheme,
		MaxConcurrentReconciles: config.ControllerConcurrency.Workflow,
		Shell:                   shellFor("workflow-controller"),
		WorkloadGate:            workloadGate,
	})

	// Start the sync and archive controllers only when a backend exists.
	if backend != nil {
		reconcilers = append(reconcilers,
			sync.NewJobReconciler(config.ControllerConcurrency.JobSync, mgr.GetClient(), backend, shellFor("job-sync-controller")),
			sync.NewTaskReconciler(config.ControllerConcurrency.TaskSync, mgr.GetClient(), backend, shellFor("task-sync-controller")),
			sync.NewWorkflowReconciler(config.ControllerConcurrency.WorkflowSync, mgr.GetClient(), backend, shellFor("workflow-sync-controller")),
			sync.NewNodeReconciler(config.ControllerConcurrency.NodeSync, mgr.GetClient(), backend, shellFor("node-sync-controller")),
		)

		for _, res := range archive.DefaultRegistry.Resources() {
			reconcilers = append(reconcilers, archive.NewReconciler(mgr.GetClient(), scheme, res,
				config.ControllerConcurrency.Archive, config.ArchiveTTL, shellFor(res.Kind()+"-archive-controller")),
			)
		}
	}

	for _, r := range reconcilers {
		if err := r.SetupWithManager(mgr); err != nil {
			return nil, fmt.Errorf("setup controller: %w", err)
		}
	}

	// Start a merged metrics server that exposes both controller-runtime's
	// internal workqueue/controller metrics plus Go + Process collectors
	// (registered on ctrlmetrics.Registry by controller-runtime's init())
	// and RLark collectors (registered on rlarkmetrics.Registry — server,
	// domain-side metrics, any other RLark package linked into this binary).
	// RLark's registry deliberately does NOT include Go/Process collectors so
	// merging the two Gatherers produces no duplicate families, unlike the
	// previous prometheus.DefaultGatherer merge which collided with
	// ctrlmetrics.Registry's own Go/Process collectors.
	// The server is added as a non-leader runnable so every replica exposes
	// scrapeable metrics (not just the elected leader).
	if bind := config.MetricsBindAddress; bind != "0" {
		mergedHandler := promhttp.HandlerFor(
			prometheus.Gatherers{ctrlmetrics.Registry, rlarkmetrics.Registry},
			promhttp.HandlerOpts{},
		)
		if err := mgr.Add(&metricsServerRunnable{addr: bind, handler: mergedHandler}); err != nil {
			return nil, fmt.Errorf("register merged metrics server: %w", err)
		}
	}

	// Liveness stays a pure process-liveness signal for dependencies the
	// process can recover from on its own: making it depend on the database
	// would turn a transient outage into a restart loop without buying any
	// recovery.
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return nil, fmt.Errorf("setup health check: %w", err)
	}
	// The management API is the one dependency the process cannot re-resolve
	// without restarting, because its address is read from the kubeconfig
	// exactly once at startup. A sustained outage therefore has to be a
	// liveness failure; the grace period keeps a transient one from
	// restarting anything.
	var monitor *managementHealthMonitor
	if config.ManagementUnreachableGracePeriod > 0 {
		check, err := newDiscoveryReachabilityCheck(restConfig)
		if err != nil {
			return nil, err
		}
		monitor = newManagementHealthMonitor(check, defaultManagementProbeInterval,
			config.ManagementUnreachableGracePeriod, time.Now)
		if err := mgr.AddHealthzCheck("management-api", monitor.Healthz); err != nil {
			return nil, fmt.Errorf("setup management health check: %w", err)
		}
	}
	// Readiness, by contrast, must be false while the informer cache is still
	// filling: a reconcile that runs against a partially populated cache sees a
	// child or a peer as absent and can act on that false conclusion.
	if err := mgr.AddReadyzCheck("informer-cache-sync", func(req *http.Request) error {
		ctx, cancel := context.WithTimeout(req.Context(), cacheSyncProbeTimeout)
		defer cancel()
		if !mgr.GetCache().WaitForCacheSync(ctx) {
			return fmt.Errorf("informer cache has not synced")
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("setup ready check: %w", err)
	}

	// Periodic observers publish aggregate gauge metrics (Node phase counts
	// and archive backlog size) that would be impossible from per-reconcile
	// passes because they describe global state. They run on the leader only
	// and stop cleanly when the manager stops.
	if err := mgr.Add(&nodePhaseObserver{
		client:  mgr.GetClient(),
		metrics: reconcileMetrics,
	}); err != nil {
		return nil, fmt.Errorf("register node phase observer: %w", err)
	}
	if err := mgr.Add(&archiveBacklogObserver{
		client:  mgr.GetClient(),
		metrics: reconcileMetrics,
		ttl:     config.ArchiveTTL,
	}); err != nil {
		return nil, fmt.Errorf("register archive backlog observer: %w", err)
	}

	managed := mgr
	for _, database := range []*db.DB{database, allocationDB} {
		if database != nil {
			managed = &storageManager{Manager: managed, database: database}
		}
	}
	return &ControllerManager{mgr: managed, monitor: monitor}, nil
}

// Close storage after the manager has stopped its controllers, including startup failures.
type storageManager struct {
	manager.Manager
	database *db.DB
}

func (m *storageManager) Start(ctx context.Context) error {
	return errors.Join(m.Manager.Start(ctx), m.database.Close())
}

// metricsServerRunnable serves merged Prometheus metrics for the control-plane
// controller-manager. It is not leader-election gated: every replica must
// expose a scrapeable endpoint so that Prometheus can scrape whichever pod is
// reachable regardless of leadership state.
type metricsServerRunnable struct {
	addr    string
	handler http.Handler
}

func (m *metricsServerRunnable) NeedLeaderElection() bool { return false }

func (m *metricsServerRunnable) Start(ctx context.Context) error {
	srv := &http.Server{Addr: m.addr, Handler: m.handler}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("merged metrics server on %s: %w", m.addr, err)
	}
	return nil
}

func managerOptions(config Config, restConfig *rest.Config) (ctrl.Options, error) {
	options := ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: config.ProbeBindAddress,
		LeaderElection:         config.LeaderElection.Enabled,
	}
	if !config.LeaderElection.Enabled {
		return options, nil
	}

	leNamespace, leName, err := config.LeaderElection.NamespaceAndName(config.KubeClientConfig.DefaultNamespace())
	if err != nil {
		return ctrl.Options{}, fmt.Errorf("resolve leader election key: %w", err)
	}
	if err := config.LeaderElection.Validate(config.KubeClientConfig.DefaultNamespace()); err != nil {
		return ctrl.Options{}, fmt.Errorf("validate leader election config: %w", err)
	}
	options.LeaderElectionID = leName
	options.LeaderElectionNamespace = leNamespace
	if config.LeaderElection.Identity != "" {
		clientset, err := kubernetes.NewForConfig(restConfig)
		if err != nil {
			return ctrl.Options{}, fmt.Errorf("create leader election client: %w", err)
		}
		lock, err := config.LeaderElection.ResourceLock(clientset, config.KubeClientConfig.DefaultNamespace())
		if err != nil {
			return ctrl.Options{}, fmt.Errorf("create leader election lock: %w", err)
		}
		options.LeaderElectionResourceLockInterface = lock
	}
	if config.LeaderElection.LeaseDuration > 0 {
		options.LeaseDuration = &config.LeaderElection.LeaseDuration
		options.RenewDeadline = &config.LeaderElection.RenewDeadline
		options.RetryPeriod = &config.LeaderElection.RetryPeriod
	}
	return options, nil
}
