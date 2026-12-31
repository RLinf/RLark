package httpapi

import (
	"context"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	ca "github.com/rlinf/rlark/apps/rlark-gateway/pkg/clusteraccess"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	rlarkmetrics "github.com/rlinf/rlark/apps/rlark/pkg/metrics"
	"time"
)

type accessMetrics struct {
	operations *prometheus.CounterVec
	latency    *prometheus.HistogramVec
	sessions   *prometheus.GaugeVec
}

// RegisterAccessMetrics binds a per-server registry before the listener starts.
// Operations: logs, terminal, lookup, get, delete, credential, test, mode.
// Modes: direct, relay, unknown. Results: success, failed, denied, unavailable.
func (g *Gateway) RegisterAccessMetrics(reg prometheus.Registerer) {
	m := &accessMetrics{
		operations: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: rlarkmetrics.Namespace, Subsystem: subsystem, Name: "cluster_access_operations_total", Help: "Cluster access operations by transport and outcome."}, []string{"operation", "mode", "result"}),
		latency:    prometheus.NewHistogramVec(prometheus.HistogramOpts{Namespace: rlarkmetrics.Namespace, Subsystem: subsystem, Name: "cluster_access_duration_seconds", Help: "Pod log read or terminal preparation time in seconds."}, []string{"operation", "mode"}),
		sessions:   prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: rlarkmetrics.Namespace, Subsystem: subsystem, Name: "cluster_access_sessions", Help: "Active browser terminal sessions."}, []string{"mode"}),
	}
	reg.MustRegister(m.operations, m.latency, m.sessions)
	g.accessMetrics = m
}

func (g *Gateway) observeAccess(ctx context.Context, op string, p ca.Profile, target, tenantID, result string) {
	mode := string(p.Mode)
	if p.Mode != ca.Direct && p.Mode != ca.Relay {
		mode = "unknown"
	}
	if g.accessMetrics != nil {
		g.accessMetrics.operations.WithLabelValues(op, mode, result).Inc()
	}
	actor, _ := ca.AuditIdentity(ctx)
	log.FromContext(ctx).WithName("audit").Info("cluster access decision", "operation", op, "actor", actor, "tenant", tenantID, "cluster", p.Name, "clusterUID", p.UID, "targetUID", target, "revision", p.Revision, "mode", mode, "result", result)
}

func accessResult(status int) string {
	switch {
	case status == 401 || status == 403 || status == 404:
		return "denied"
	case status >= 500:
		return "unavailable"
	case status >= 400:
		return "failed"
	default:
		return "success"
	}
}

// Audit refusals before JWT/admin middleware returns, without recording input.
func (g *Gateway) auditRefusals(c *gin.Context) {
	c.Next()
	status := c.Writer.Status()
	if status != 401 && status != 403 && status != 404 {
		return
	}
	var op string
	switch c.FullPath() {
	case "/api/v1/clusters/:cluster_id/access":
		if c.Request.Method == "GET" {
			op = "get"
		} else {
			op = "delete"
		}
	case "/api/v1/clusters/:cluster_id/access/credential":
		op = "credential"
	case "/api/v1/clusters/:cluster_id/access/test":
		op = "test"
	case "/api/v1/clusters/:cluster_id/access/mode":
		op = "mode"
	case "/api/v1/rlinf.io/v1alpha1/jobs/:name/logs":
		op = "logs"
	case "/api/v1/rlinf.io/v1alpha1/pods/:name/terminal":
		op = "terminal"
	default:
		return
	}
	ctx := ca.WithAuditIdentity(c.Request.Context(), c.GetString(authSubjectKey), log.RequestIDFromContext(c.Request.Context()))
	g.observeAccess(ctx, op, ca.Profile{}, "", "", "denied")
}

func (g *Gateway) measureAccess(op string, mode ca.Mode, start time.Time) {
	if g.accessMetrics != nil {
		g.accessMetrics.latency.WithLabelValues(op, string(mode)).Observe(time.Since(start).Seconds())
	}
}
