package nodeserver

import (
	"fmt"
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

func newTestMetrics(t *testing.T) (*nodeServerMetrics, *prometheus.Registry) {
	t.Helper()
	reg := prometheus.NewRegistry()
	return NewNodeServerMetrics(reg), reg
}

func TestNewNodeServerMetricsRegistersAllCollectors(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewNodeServerMetrics(reg)

	// CounterVec / HistogramVec only emit families after they have samples.
	// The two plain collectors (connectionsTotal, connectionsActive) do
	// emit immediately; poke the four Vec ones so Gather() reports all six.
	m.dialTotal.WithLabelValues("direct", "ok").Inc()
	m.sshReconnectTotal.WithLabelValues("d").Inc()
	m.proxyRequestDur.WithLabelValues(PathUpstream, ReasonProxyStatusSuccess).Observe(0.001)
	m.proxyErrorsTotal.WithLabelValues(PathUpstream, ReasonDialTargetFailed).Inc()

	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(families) != 6 {
		t.Fatalf("expected 6 families, got %d", len(families))
	}

	want := map[string]bool{
		"rlark_nodeserver_connections_total":              true,
		"rlark_nodeserver_connections_active":             true,
		"rlark_nodeserver_dial_total":                     true,
		"rlark_nodeserver_ssh_reconnect_total":            true,
		"rlark_nodeserver_proxy_request_duration_seconds": true,
		"rlark_nodeserver_proxy_errors_total":             true,
	}
	for _, fam := range families {
		if !want[fam.GetName()] {
			t.Errorf("unexpected family: %s", fam.GetName())
		}
		delete(want, fam.GetName())
	}
	for name := range want {
		t.Errorf("missing expected family: %s", name)
	}
}

func TestNewNodeServerMetricsNilRegisterer(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("NewNodeServerMetrics(nil) panicked: %v", r)
		}
	}()
	_ = NewNodeServerMetrics(nil)
}

func TestNewNodeServerMetricsIgnoresDuplicateRegistration(t *testing.T) {
	reg := prometheus.NewRegistry()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("duplicate registration panicked: %v", r)
		}
	}()
	_ = NewNodeServerMetrics(reg)
	_ = NewNodeServerMetrics(reg)
}

func TestObserveProxyRequestWithDifferentPaths(t *testing.T) {
	m, reg := newTestMetrics(t)

	m.ObserveProxyRequest(PathUpstream, ReasonProxyStatusSuccess, 150*time.Millisecond)
	m.ObserveProxyRequest(PathLocalService, ReasonProxyStatusSuccess, 5*time.Millisecond)
	m.ObserveProxyRequest(PathUpstream, ReasonProxyStatusRelay, 200*time.Millisecond)

	for _, tc := range []struct {
		path, status string
		want         uint64
	}{
		{PathUpstream, ReasonProxyStatusSuccess, 1},
		{PathLocalService, ReasonProxyStatusSuccess, 1},
		{PathUpstream, ReasonProxyStatusRelay, 1},
	} {
		count, err := histogramSampleCount(t, reg, "rlark_nodeserver_proxy_request_duration_seconds",
			map[string]string{"path": tc.path, "status": tc.status})
		if err != nil {
			t.Fatalf("histogramSampleCount(%s,%s): %v", tc.path, tc.status, err)
		}
		if count != tc.want {
			t.Errorf("duration[%s,%s] sample count = %d, want %d", tc.path, tc.status, count, tc.want)
		}
	}
}

func TestIncProxyErrorClosedSetReasons(t *testing.T) {
	m, _ := newTestMetrics(t)

	for _, reason := range []string{
		ReasonReadTargetFailed, ReasonCredLookupFailed, ReasonDialTargetFailed,
		ReasonDialLocalFailed, ReasonWriteTargetFailed, ReasonRelayError,
		ReasonContextCanceled,
	} {
		m.IncProxyError(PathUpstream, reason)
	}

	// local_service path 单独一个 reason
	m.IncProxyError(PathLocalService, ReasonDialLocalFailed)

	if got := testutil.ToFloat64(m.proxyErrorsTotal.WithLabelValues(PathUpstream, ReasonRelayError)); got != 1 {
		t.Errorf("proxy_errors[upstream,relay_error] = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.proxyErrorsTotal.WithLabelValues(PathLocalService, ReasonDialLocalFailed)); got != 1 {
		t.Errorf("proxy_errors[local_service,dial_local_failed] = %v, want 1", got)
	}
}

func TestExistingMetricsStillWork(t *testing.T) {
	m, _ := newTestMetrics(t)

	m.IncConnections()
	m.IncConnections()

	m.IncActive()
	m.IncActive()
	m.DecActive()

	m.IncDial("direct", "success")
	m.IncDial("direct", "error")
	m.IncDial("ssh", "success")

	m.IncSSHReconnect("domain-x")

	if got := testutil.ToFloat64(m.connectionsTotal); got != 2 {
		t.Errorf("connections_total = %v, want 2", got)
	}
	if got := testutil.ToFloat64(m.connectionsActive); got != 1 {
		t.Errorf("connections_active = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.dialTotal.WithLabelValues("direct", "success")); got != 1 {
		t.Errorf("dial[direct,success] = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.dialTotal.WithLabelValues("direct", "error")); got != 1 {
		t.Errorf("dial[direct,error] = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.dialTotal.WithLabelValues("ssh", "success")); got != 1 {
		t.Errorf("dial[ssh,success] = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.sshReconnectTotal.WithLabelValues("domain-x")); got != 1 {
		t.Errorf("ssh_reconnect[domain-x] = %v, want 1", got)
	}
}

func TestOnReconnectCallback(t *testing.T) {
	// OnReconnect 返回一个 closure，可以直接传进 sshdialer.Config.OnReconnect。
	// 因为 sshdialer 还没 import nodeserver 的闭包，这里只是确认它能被调用而不 panic。
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("OnReconnect callback panicked: %v", r)
		}
	}()
	cb := OnReconnect()
	cb("domain-any")
}

func TestMetricsSingletonLazilyInitialised(t *testing.T) {
	first := Metrics()
	second := Metrics()
	if first != second {
		t.Fatalf("Metrics() returned two different pointers: %p vs %p", first, second)
	}
}
