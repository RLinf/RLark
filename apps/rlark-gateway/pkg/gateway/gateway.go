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

// Run initializes dependencies and runs the HTTP listener.
func (g *Gateway) Run(ctx context.Context) (runErr error) {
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
	var eg errgroup.Group
	eg.Go(func() error { return g.runHTTPServer(ctx) })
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
	users := access.NewSecretUserProvider(rawClient, namespace)
	if g.config.ApplicationDBConfigPath != "" {
		users, err = g.initializeApplicationData(ctx, rawClient, namespace)
		if err != nil {
			return err
		}
	}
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
		KubeClient: kubeClient, RawClient: rawClient, PodLister: podLister, Users: users, JWTSigningKey: key,
	}); err != nil {
		return fmt.Errorf("initialize image usage: %w", err)
	}
	if g.config.EnableSecretBackend {
		return fmt.Errorf("Gateway Secret archive backend is unsupported; configure core archive service")
	}
	if g.config.DBConfigPath != "" {
		logger.Info("using core archive service; legacy Gateway database file is not read")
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
	r.GET("/metrics", gin.WrapH(promhttp.HandlerFor(
		prometheus.Gatherers{prometheus.DefaultGatherer, rlarkmetrics.Registry},
		promhttp.HandlerOpts{},
	)))

	// livez: 纯进程存活探针。只判断 goroutine 没 panic、HTTP handler 能响应。
	// 不检查任何外部依赖——外部依赖故障不能通过重启进程修复。
	r.GET("/livez", func(c *gin.Context) { c.Status(http.StatusOK) })

	// healthz: 兼容别名，语义同 livez。
	r.GET("/healthz", func(c *gin.Context) { c.Status(http.StatusOK) })

	// readyz: 判断 Gateway 是否已完成初始化并能安全接收请求。
	// 进程活着意味着 factory.WaitForCacheSync 已成功（init 失败会导致进程退出）。
	// applicationDB 属于运行时可选依赖，不可用时 auth login / system-config handler
	// 会返回 503，但 CRUD、K8s 代理、节点管理等核心能力不受影响——降级不阻塞 Ready。
	r.GET("/readyz", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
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
