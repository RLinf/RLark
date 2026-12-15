package server

import (
	"context"
	"fmt"
	"net"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	rlarkmetrics "github.com/rlinf/rlark/apps/rlark/pkg/metrics"
)

func (s *Server) registerUnsafeHTTPHandlers(r *gin.Engine) {
	api := r.Group("/api")
	api.GET("peer/:target", s.handlePeerConnectProxy)

	// livez: 纯进程存活探针。只判断 goroutine 没 panic、HTTP handler 能响应。
	// 不检查任何外部依赖——外部依赖故障不能通过重启进程修复。
	r.GET("/livez", func(c *gin.Context) { c.Status(http.StatusOK) })

	// healthz: 兼容别名，语义同 livez。
	r.GET("/healthz", func(c *gin.Context) { c.Status(http.StatusOK) })

	// readyz: 判断服务是否已完成启动里程碑并能安全接收请求。
	// peerBroadcasted 是进程启动到对外服务的关键屏障；DB 属于运行时可选依赖，
	// 不可用时通过 handler 层对证书签名/归档等特定路径返回错误，不阻塞整体 Ready。
	r.GET("/readyz", s.handleHealthCheck)
	r.GET("/metrics", gin.WrapH(promhttp.HandlerFor(
		prometheus.Gatherers{prometheus.DefaultGatherer, rlarkmetrics.Registry},
		promhttp.HandlerOpts{},
	)))
}

func (s *Server) runUnsafeHTTPServer(ctx context.Context) error {
	logger := log.FromContext(ctx)
	r := gin.New()
	r.Use(log.RequestIDMiddleware())
	r.Use(log.GinRecovery())
	r.Use(log.GinLogger())
	s.registerUnsafeHTTPHandlers(r)

	server := http.Server{
		Addr:    fmt.Sprintf(":%d", s.config.UnsafeHTTPPort),
		Handler: r,
	}

	l, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return fmt.Errorf("failed to listen on %s: %w", server.Addr, err)
	}

	go func() {
		<-ctx.Done()
		logger.Info("Shutting down unsafe HTTP server", "port", s.config.UnsafeHTTPPort)
		if err := server.Shutdown(context.Background()); err != nil {
			logger.Error(err, "Unsafe HTTP server shutdown error")
		}
	}()

	logger.Info("Starting unsafe HTTP server", "port", s.config.UnsafeHTTPPort)
	return server.Serve(l)
}

func (s *Server) handleHealthCheck(ctx *gin.Context) {
	if s.peerBroadcasted.Load() {
		ctx.JSON(http.StatusOK, gin.H{"status": "ok"})
	} else {
		ctx.JSON(http.StatusServiceUnavailable, gin.H{"status": "not ready"})
	}
}
