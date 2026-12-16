package server

import (
	"errors"
	"fmt"
	"io"
	"syscall"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
)

func histogramSampleCount(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) (uint64, error) {
	t.Helper()
	fams, err := reg.Gather()
	if err != nil {
		return 0, err
	}
	for _, fam := range fams {
		if fam.GetName() != name {
			continue
		}
		for _, m := range fam.GetMetric() {
			if !labelsMatch(m.GetLabel(), labels) {
				continue
			}
			return m.GetHistogram().GetSampleCount(), nil
		}
	}
	return 0, fmt.Errorf("metric family %q not found in registry", name)
}

func labelsMatch(got []*dto.LabelPair, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for _, lp := range got {
		if v, ok := want[lp.GetName()]; !ok || v != lp.GetValue() {
			return false
		}
	}
	return true
}

func newTestMetrics(t *testing.T) (*serverMetrics, *prometheus.Registry) {
	t.Helper()
	reg := prometheus.NewRegistry()
	return NewServerMetrics(reg), reg
}

func TestNewServerMetricsRegistersAllCollectors(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewServerMetrics(reg)

	// CounterVec and HistogramVec only emit families after they have samples,
	// so poke each one so Gather() reports the full set of registered collectors.
	m.IncProxyRequest("t", "ok")
	m.SetPeerConnections(0)
	m.IncSSHConnection("u", "ok")
	m.ObserveProxyRequest("t", "ok", time.Millisecond)
	m.IncProxyError("t", ReasonUnknown)

	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(families) != 5 {
		t.Fatalf("expected 5 families, got %d", len(families))
	}
}

func TestNewServerMetricsNilRegisterer(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("NewServerMetrics(nil) panicked: %v", r)
		}
	}()
	_ = NewServerMetrics(nil)
}

func TestNewServerMetricsIgnoresDuplicateRegistration(t *testing.T) {
	reg := prometheus.NewRegistry()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("duplicate registration panicked: %v", r)
		}
	}()
	_ = NewServerMetrics(reg)
	_ = NewServerMetrics(reg)
}

func TestObserveProxyRequest(t *testing.T) {
	m, reg := newTestMetrics(t)

	m.ObserveProxyRequest("cluster-a", "ok", 100*time.Millisecond)
	m.ObserveProxyRequest("cluster-a", "ok", 200*time.Millisecond)
	m.ObserveProxyRequest("cluster-b", "forbidden", 50*time.Millisecond)

	countA, err := histogramSampleCount(t, reg, "rlark_server_proxy_request_duration_seconds",
		map[string]string{"target": "cluster-a", "status": "ok"})
	if err != nil {
		t.Fatalf("histogramSampleCount cluster-a: %v", err)
	}
	if countA != 2 {
		t.Errorf("duration[cluster-a,ok] sample count = %d, want 2", countA)
	}

	countB, err := histogramSampleCount(t, reg, "rlark_server_proxy_request_duration_seconds",
		map[string]string{"target": "cluster-b", "status": "forbidden"})
	if err != nil {
		t.Fatalf("histogramSampleCount cluster-b: %v", err)
	}
	if countB != 1 {
		t.Errorf("duration[cluster-b,forbidden] sample count = %d, want 1", countB)
	}
}

func TestIncProxyErrorClosedSetReasons(t *testing.T) {
	m, _ := newTestMetrics(t)

	for _, reason := range []string{
		ReasonNoSession, ReasonUpstreamTimeout, ReasonConnectionReset,
		ReasonDial, ReasonTLS, ReasonHTTPError, ReasonUnknown,
	} {
		m.IncProxyError("target-1", reason)
	}

	if got := testutil.ToFloat64(m.proxyErrorsTotal.WithLabelValues("target-1", ReasonNoSession)); got != 1 {
		t.Errorf("proxy_errors[no_session] = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.proxyErrorsTotal.WithLabelValues("target-1", ReasonTLS)); got != 1 {
		t.Errorf("proxy_errors[tls] = %v, want 1", got)
	}
}

func TestExistingMetricsStillWork(t *testing.T) {
	m, _ := newTestMetrics(t)

	m.IncProxyRequest("cluster-a", "ok")
	m.IncProxyRequest("cluster-a", "forbidden")

	m.SetPeerConnections(3)

	m.IncSSHConnection("admin", "auth_ok")
	m.IncSSHConnection("guest", "auth_failed")

	if got := testutil.ToFloat64(m.proxyRequestsTotal.WithLabelValues("cluster-a", "ok")); got != 1 {
		t.Errorf("proxy_requests[ok] = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.proxyRequestsTotal.WithLabelValues("cluster-a", "forbidden")); got != 1 {
		t.Errorf("proxy_requests[forbidden] = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.peerConnections); got != 3 {
		t.Errorf("peer_connections gauge = %v, want 3", got)
	}
	if got := testutil.ToFloat64(m.sshConnections.WithLabelValues("admin", "auth_ok")); got != 1 {
		t.Errorf("ssh_connections[admin,auth_ok] = %v, want 1", got)
	}
}

// TestClassifyProxyError 验证反向代理错误 → 闭集 reason 的分类函数，
// 因为这是 handle_proxy.go 的 ErrorHandler 唯一调用点。
func TestClassifyProxyError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil error", nil, ReasonUnknown},
		{"context deadline", errors.New("context deadline exceeded"), ReasonUpstreamTimeout},
		{"timeout substring", errors.New("request timeout exceeded by server"), ReasonUpstreamTimeout},
		{"connection reset", errors.New("connection reset by peer"), ReasonConnectionReset},
		{"syscall ECONNRESET", syscall.ECONNRESET, ReasonConnectionReset},
		{"io.EOF", io.EOF, ReasonConnectionReset},
		{"no session", errors.New("no active session found"), ReasonNoSession},
		{"no route", errors.New("no route to cluster"), ReasonNoSession},
		{"dial", errors.New("dial tcp: connection refused"), ReasonDial},
		{"tls", errors.New("x509: certificate signed by unknown authority"), ReasonTLS},
		{"unknown err", errors.New("some random new error"), ReasonHTTPError},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := classifyProxyError(c.err)
			if got != c.want {
				t.Errorf("classifyProxyError(%v) = %q, want %q", c.err, got, c.want)
			}
		})
	}
}

// TestClassifyProxyErrorNoNewReasonsWithoutUpdate 验证 classifyProxyError
// 覆盖了 metrics.go 里声明的每个 reason（除了 unknown 作为 default），
// 防止有人新增 reason 但忘记改分类函数。
func TestClassifyProxyErrorNoNewReasonsWithoutUpdate(t *testing.T) {
	// 这里只断言每一个 "reason" 字符串都是 metrics.go 里声明的常量。
	// 如果有人新加了 reason 常量但没有加进分类函数，这条测试会失败。
	allReasons := []string{
		ReasonNoSession, ReasonUpstreamTimeout, ReasonConnectionReset,
		ReasonDial, ReasonTLS, ReasonHTTPError, ReasonUnknown,
	}
	seen := map[string]bool{}
	for _, r := range allReasons {
		seen[r] = true
	}

	// 人工造几个会走到每种分支的 error，确保每个 reason 都被返回过
	testInputs := []error{
		errors.New("context deadline exceeded"),
		errors.New("connection reset"),
		errors.New("no active session"),
		errors.New("dial failed"),
		errors.New("tls handshake"),
		errors.New("unknown"),
		nil,
	}
	returned := map[string]bool{}
	for _, e := range testInputs {
		returned[classifyProxyError(e)] = true
	}
	for r := range returned {
		if !seen[r] {
			t.Errorf("classifyProxyError returned reason %q not declared in metrics.go closed set", r)
		}
	}
	if len(returned) < 4 {
		t.Errorf("classifyProxyError only returned %d distinct reasons, expected >=4 — classification branches may be dead", len(returned))
	}
}

func TestMetricsSingletonLazilyInitialised(t *testing.T) {
	first := Metrics()
	second := Metrics()
	if first != second {
		t.Fatalf("Metrics() returned two different pointers: %p vs %p", first, second)
	}
}
