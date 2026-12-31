package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"net"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/telemetry"
)

func (s *Server) registerHTTPSHandlers(r *gin.Engine) {
	api := r.Group("/api", s.handleCertCheck)
	api.Use(func(c *gin.Context) {
		meta := GetCertMetaFromContext(c)
		if GetCertMetaFromContext(c)[apis.MetaCertRole] == apis.NodeServiceRole && !strings.HasPrefix(c.Request.URL.Path, apis.NodeServicePath+"/") {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "NodeServiceScopeDenied"})
			return
		}
		if meta[apis.MetaCertRole] == "agent" && meta[apis.MetaAgentID] != "" {
			if err := s.checkClusterAgentMode(c.Request.Context(), meta[apis.MetaAgentID]); err != nil {
				status, reason := http.StatusServiceUnavailable, "ClusterScopeUnavailable"
				if errors.Is(err, errClusterManagementModeMismatch) {
					status, reason = http.StatusForbidden, "ClusterManagementModeMismatch"
				}
				c.AbortWithStatusJSON(status, gin.H{"error": reason})
				return
			}
		}
		c.Next()
	})

	// Peer connection and proxy endpoints
	api.GET("connect", s.handleProxyConnect)
	api.Any("proxy/:target/*path", s.handleProxy)
	api.Any("podproxy/:target/*path", s.handlePodProxy)
	api.Any("taskproxy/:target/*path", s.handleTaskProxy)
	api.GET("terminal/:target/:namespace/:pod", s.handleTerminalProxy)

	// Sign and revoke certificate endpoints
	core := api.Group("/core/v1")
	core.POST("/certificates/issue", s.handleIssueCertificate)
	core.POST("/certificates/access", s.handleAccessCredentials)
	core.POST("/certificates/access/:id/revoke", s.handleAccessCredentials)
	core.POST("/certificates/domain-policy", s.handleDomainCredentialPolicy)
	core.POST("/certificates/revocations", s.handleCertificateRevocation)
	s.registerPublicKeyRoutes(core)
	s.registerSnapshotRoutes(core)
	node := api.Group("/agent/node")
	node.POST("session", s.handleNodeSession)
	node.DELETE("session", s.handleNodeSessionEnd)
	node.POST("heartbeat", s.handleNodeHeartbeat)
	node.GET("desired", s.handleNodeDesired)
	node.PUT("observation", s.handleNodeObservation)
	node.GET("universalpods", s.handleUniversalPodTargets)
	node.GET("universalpods/:name", s.handleUniversalPodTarget)
	node.PUT("universalpods/:name/observation", s.handleUniversalPodObservation)

	// Kubernetes API proxy endpoint
	kubernetes := api.Group("/kubernetes")
	kubernetes.Any("*path", s.handleKubernetesProxy)
}

func (s *Server) runHTTPSServer(ctx context.Context) error {
	logger := log.FromContext(ctx)
	r := gin.New()
	// Middleware ordering matters for tracing correlation:
	//   1. request_id — injects X-Request-Id onto ctx + logger
	//   2. tracing    — creates the OTel span and picks up request_id as a span attr
	//   3. tracing logger — stamps trace_id / span_id onto the logger
	//   4. recovery / access log — use the enriched logger for every panic / access line
	r.Use(log.RequestIDMiddleware())
	r.Use(telemetry.GinTracing())
	r.Use(log.TracingLogger())
	r.Use(log.GinRecovery())
	r.Use(log.GinLogger())
	s.registerHTTPSHandlers(r)

	certPool := x509.NewCertPool()
	for _, ca := range s.ca {
		if ca.Cert != nil {
			certPool.AddCert(ca.Cert)
		}
	}
	tlsCert, err := tls.X509KeyPair(s.tls.CertPEM, s.tls.KeyPEM)
	if err != nil {
		return fmt.Errorf("failed to load server TLS certificate: %w", err)
	}
	server := http.Server{
		Addr:    fmt.Sprintf(":%d", s.config.HTTPSPort),
		Handler: r,
		TLSConfig: &tls.Config{
			ClientAuth:   tls.RequireAndVerifyClientCert,
			ClientCAs:    certPool,
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{tlsCert},
			NextProtos:   []string{"http/1.1"},
		},
		TLSNextProto: map[string]func(*http.Server, *tls.Conn, http.Handler){},
	}

	l, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return fmt.Errorf("failed to listen on %s: %w", server.Addr, err)
	}
	tlsListener := tls.NewListener(l, server.TLSConfig)

	go func() {
		<-ctx.Done()
		logger.Info("Shutting down HTTP server", "port", s.config.HTTPSPort)
		if err := server.Shutdown(context.Background()); err != nil {
			logger.Error(err, "HTTP server shutdown error")
		}
	}()

	logger.Info("Starting HTTPS server", "port", s.config.HTTPSPort)
	return server.Serve(tlsListener)
}
