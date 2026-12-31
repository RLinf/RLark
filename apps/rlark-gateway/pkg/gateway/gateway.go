// Package gateway provides the application entry point and configuration.
package gateway

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"golang.org/x/sync/errgroup"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"

	versioned "github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	"github.com/rlinf/rlark/api/kubeclients/informers/externalversions"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/appdata"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/httpapi"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/proxy"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	rlarkmetrics "github.com/rlinf/rlark/apps/rlark/pkg/metrics"
)

// Config is the Gateway startup configuration.
type Config = httpapi.Config

// Gateway is the assembled HTTP application.
type Gateway struct {
	config        Config
	handler       *httpapi.Gateway
	applicationDB *appdata.Store
}

// DefaultConfig returns the supported startup defaults.
func DefaultConfig() Config { return httpapi.DefaultConfig() }

// NewGateway constructs the application without starting external work.
func NewGateway(config Config) *Gateway {
	return &Gateway{config: config, handler: httpapi.NewGateway(config)}
}

// RegisterRoutes mounts the application's existing HTTP routes.
func (g *Gateway) RegisterRoutes(r gin.IRouter) { g.handler.RegisterRoutes(r) }

// SetTenancy switches tenant resolution onto store-backed lookups. The
// composition root builds the stores and retains ownership of the underlying
// connection, so this package never opens or closes the tenant database.
func (g *Gateway) SetTenancy(stores httpapi.TenancyStores) { g.handler.SetTenancy(stores) }

// Run initializes dependencies and runs the HTTP listener.
func (g *Gateway) Run(ctx context.Context) (runErr error) {
	if g.config.NodeAllocationReader != "" && g.config.ApplicationDBConfigPath == "" {
		return fmt.Errorf("--node-allocation-reader requires --application-db-config")
	}
	if (g.config.TenantDomainPoolCIDR != "" || g.config.TenantDomainWriter != "") && g.config.ApplicationDBConfigPath == "" {
		return fmt.Errorf("tenant domain provisioning requires --application-db-config")
	}
	if g.config.StorageManaged && (g.config.ApplicationDBConfigPath == "" || !g.config.CoreSecurity || !g.config.CoreArchive) {
		return fmt.Errorf("managed Gateway requires --application-db-config, --core-security and --core-archive")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer func() {
		if g.applicationDB != nil {
			runErr = errors.Join(runErr, g.applicationDB.Close())
		}
	}()
	if err := g.init(ctx); err != nil {
		return err
	}
	eg, ctx := errgroup.WithContext(ctx)
	eg.Go(func() error { return g.handler.RunRegistryTargetSync(ctx) })
	eg.Go(func() error { g.handler.RunSSHPolicySync(ctx); return nil })
	eg.Go(func() error { defer cancel(); return g.runHTTPServer(ctx) })
	eg.Go(func() error { g.handler.RunAccessMaintenance(ctx); return nil })
	if err := eg.Wait(); err != nil {
		return fmt.Errorf("gateway run error: %w", err)
	}
	return nil
}

func (g *Gateway) init(ctx context.Context) error {
	logger := log.FromContext(ctx)
	restConfig, err := g.config.KubeClientConfig.BuildRestConfig()
	if err != nil {
		return fmt.Errorf("build Kubernetes rest config: %w", err)
	}
	kubeClient, err := versioned.NewForConfig(restConfig)
	if err != nil {
		return fmt.Errorf("create Kubernetes client: %w", err)
	}
	rawClient, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return fmt.Errorf("create raw Kubernetes client: %w", err)
	}
	namespace := g.config.KubeClientConfig.DefaultNamespace()
	provider := access.NewSecretUserProvider(rawClient, namespace)
	if g.config.ApplicationDBConfigPath != "" {
		resources, err := metadata.NewForConfig(restConfig)
		if err != nil {
			return fmt.Errorf("create workload metadata client: %w", err)
		}
		provider, err = g.initializeApplicationData(ctx, rawClient, resources, namespace)
		if err != nil {
			return err
		}
		if err := g.importLegacyNodeGrants(ctx, kubeClient); err != nil {
			return fmt.Errorf("import historical default-tenant node allocations: %w", err)
		}
	}
	users := access.NewUserSystemProvider(provider)
	key, err := access.LoadSigningKey(ctx, rawClient, namespace)
	if err != nil {
		return fmt.Errorf("load JWT signing key: %w", err)
	}

	factory := externalversions.NewSharedInformerFactory(kubeClient, 30*time.Minute)
	podLister := factory.Rlinf().V1alpha1().Pods().Lister()
	factory.StartWithContext(ctx)
	synced := factory.WaitForCacheSyncWithContext(ctx)
	if err := synced.AsError(); err != nil {
		return fmt.Errorf("wait for pod informer cache sync: %w", err)
	}
	if err := g.handler.InitializeResources(httpapi.Dependencies{
		KubeClient: kubeClient, RawClient: rawClient, PodLister: podLister, Users: users,
		UsersAuthoritative: g.config.UseDatabaseUserSystem && g.config.ApplicationDBConfigPath != "", JWTSigningKey: key,
	}); err != nil {
		return fmt.Errorf("initialize image usage: %w", err)
	}
	if g.config.EnableSecretBackend {
		return fmt.Errorf("Gateway Secret archive backend is unsupported; configure core archive service")
	}
	if g.config.DBConfigPath != "" {
		logger.Info("legacy Gateway database file supplies tenant resolution only; archived resources use the core archive service")
	}

	adminCertPEM, adminKeyPEM, caCertPEM, err := proxy.AdminCertificates(rawClient, namespace)
	if err != nil {
		return fmt.Errorf("get admin certs: %w", err)
	}
	cert, err := tls.X509KeyPair(adminCertPEM, adminKeyPEM)
	if err != nil {
		return fmt.Errorf("load admin keypair: %w", err)
	}
	caPool := x509.NewCertPool()
	if !caPool.AppendCertsFromPEM(caCertPEM) {
		return fmt.Errorf("failed to parse CA cert")
	}
	g.handler.SetServerTransport(&http.Transport{TLSClientConfig: &tls.Config{
		Certificates: []tls.Certificate{cert}, RootCAs: caPool,
	}})
	return nil
}

func (g *Gateway) runHTTPServer(ctx context.Context) error {
	logger := log.FromContext(ctx)
	r := gin.New()
	r.Use(log.GinRecovery())
	r.Use(log.GinLogger())
	r.Use(httpapi.MetricsMiddleware())
	g.RegisterRoutes(r)
	accessRegistry := prometheus.NewRegistry()
	g.handler.RegisterAccessMetrics(accessRegistry)
	g.handler.RegisterNeutralRoute(r, http.MethodGet, "/metrics", gin.WrapH(promhttp.HandlerFor(
		prometheus.Gatherers{prometheus.DefaultGatherer, rlarkmetrics.Registry, accessRegistry},
		promhttp.HandlerOpts{},
	)))

	// livez: 纯进程存活探针。只判断 goroutine 没 panic、HTTP handler 能响应。
	// 不检查任何外部依赖——外部依赖故障不能通过重启进程修复。
	g.handler.RegisterNeutralRoute(r, http.MethodGet, "/livez", func(c *gin.Context) { c.Status(http.StatusOK) })

	// healthz: 兼容别名，语义同 livez。
	g.handler.RegisterNeutralRoute(r, http.MethodGet, "/healthz", func(c *gin.Context) { c.Status(http.StatusOK) })

	// readyz: 判断 Gateway 是否已完成初始化并能安全接收请求。
	// 进程活着意味着 factory.WaitForCacheSync 已成功（init 失败会导致进程退出）。
	// applicationDB 属于运行时可选依赖，不可用时 auth login / system-config handler
	// 会返回 503，但 CRUD、K8s 代理、节点管理等核心能力不受影响——降级不阻塞 Ready。
	g.handler.RegisterNeutralRoute(r, http.MethodGet, "/readyz", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	if err := g.handler.ValidateRoutes(r); err != nil {
		return err
	}
	server := http.Server{Addr: g.config.Address, Handler: r}
	l, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return fmt.Errorf("failed to listen on %s: %w", server.Addr, err)
	}
	shutdownCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	shutdownDone := make(chan error, 1)
	go func() {
		<-shutdownCtx.Done()
		logger.Info("Shutting down unsafe HTTP server", "address", g.config.Address)
		deadline, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		err := server.Shutdown(deadline)
		if err != nil {
			// Shutdown timed out or errored — force-close all in-flight
			// connections so the shutdown goroutine doesn't block forever.
			logger.Error(err, "Unsafe HTTP server shutdown error; closing remaining connections")
			err = errors.Join(err, server.Close())
		}
		shutdownDone <- err
	}()
	logger.Info("Starting unsafe HTTP server", "address", g.config.Address)
	serveErr := server.Serve(l)
	cancel()
	shutdownErr := <-shutdownDone
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return errors.Join(serveErr, shutdownErr)
}
