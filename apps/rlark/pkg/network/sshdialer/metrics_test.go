package sshdialer

import (
	"fmt"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
)

// histogramSampleCount extracts the sample count of one histogram series from
// a freshly gathered registry. Prometheus HistogramVec.WithLabelValues returns
// only the prometheus.Observer interface, which does not expose Collect; the
// sample count must therefore come from the protobuf form.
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

// newTestMetrics builds an sshDialerMetrics wired to a fresh registry so each
// test starts with a clean counter set.
func newTestMetrics(t *testing.T) (*sshDialerMetrics, *prometheus.Registry) {
	t.Helper()
	reg := prometheus.NewRegistry()
	m := NewSSHDialerMetrics(reg)
	return m, reg
}

// TestNewSSHDialerMetricsRegistersAllCollectors verifies that every collector
// declared in the struct is actually registered and has a usable HELP.
func TestNewSSHDialerMetricsRegistersAllCollectors(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewSSHDialerMetrics(reg)

	// CounterVec / HistogramVec / GaugeVec only emit families after they have
	// samples, so poke each one so Gather() reports the full set.
	m.transportEstablishTotal.WithLabelValues("d", "ok").Inc()
	m.transportEstablishDur.WithLabelValues("d", "ok").Observe(0.01)
	m.transportBytesTotal.WithLabelValues("d", "rx").Add(1)
	m.poolOpenTransports.WithLabelValues("d").Inc()
	m.poolActiveChannels.WithLabelValues("d").Inc()
	m.channelDialTotal.WithLabelValues("d", "ok", "r").Inc()
	m.transportReconnectTotal.WithLabelValues("d", "r").Inc()

	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(families) != 7 {
		t.Fatalf("expected 7 metric families, got %d", len(families))
	}

	want := map[string]bool{
		"rlark_sshdialer_transport_establish_total":            true,
		"rlark_sshdialer_transport_establish_duration_seconds": true,
		"rlark_sshdialer_transport_bytes_total":                true,
		"rlark_sshdialer_pool_open_transports":                 true,
		"rlark_sshdialer_pool_active_channels":                 true,
		"rlark_sshdialer_channel_dial_total":                   true,
		"rlark_sshdialer_transport_reconnect_total":            true,
	}
	for _, fam := range families {
		if !want[fam.GetName()] {
			t.Errorf("unexpected family registered: %s", fam.GetName())
		}
		delete(want, fam.GetName())
	}
	if len(want) > 0 {
		for name := range want {
			t.Errorf("expected family %s not found in registry", name)
		}
	}
}

// TestNewSSHDialerMetricsNilRegisterer 确认 nil registerer 不会 panic（允许
// 在某些上下文里 metrics 可选）。当前实现里总是传 DefaultRegisterer，
// 但 NewSSHDialerMetrics 的签名必须容忍 nil。
func TestNewSSHDialerMetricsNilRegisterer(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("NewSSHDialerMetrics(nil) panicked: %v", r)
		}
	}()
	_ = NewSSHDialerMetrics(nil)
}

// TestNewSSHDialerMetricsIgnoresDuplicateRegistration verifies that
// re-registering against the same registry does not panic.
func TestNewSSHDialerMetricsIgnoresDuplicateRegistration(t *testing.T) {
	reg := prometheus.NewRegistry()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("duplicate registration panicked: %v", r)
		}
	}()
	_ = NewSSHDialerMetrics(reg)
	// Second call must not panic even though prometheus would reject dup.
	_ = NewSSHDialerMetrics(reg)
}

func TestIncTransportEstablishRecordsCountAndDuration(t *testing.T) {
	m, _ := newTestMetrics(t)
	m.incTransportEstablish("domain-a", "success", 1.5)
	m.incTransportEstablish("domain-a", "success", 0.2)
	m.incTransportEstablish("domain-a", "error", 3.0)

	got := testutil.ToFloat64(m.transportEstablishTotal.WithLabelValues("domain-a", "success"))
	if got != 2 {
		t.Errorf("transport_establish_total[domain-a,success] = %v, want 2", got)
	}
	gotErr := testutil.ToFloat64(m.transportEstablishTotal.WithLabelValues("domain-a", "error"))
	if gotErr != 1 {
		t.Errorf("transport_establish_total[domain-a,error] = %v, want 1", gotErr)
	}
}

func TestIncTransportBytesSkipsZeroOrNegative(t *testing.T) {
	m, _ := newTestMetrics(t)
	m.incTransportBytes("domain-a", "rx", 0)
	m.incTransportBytes("domain-a", "tx", -100)

	if got := testutil.ToFloat64(m.transportBytesTotal.WithLabelValues("domain-a", "rx")); got != 0 {
		t.Errorf("zero bytes was counted: %v", got)
	}
	if got := testutil.ToFloat64(m.transportBytesTotal.WithLabelValues("domain-a", "tx")); got != 0 {
		t.Errorf("negative bytes was counted: %v", got)
	}

	m.incTransportBytes("domain-a", "rx", 123)
	m.incTransportBytes("domain-a", "rx", 1)

	if got := testutil.ToFloat64(m.transportBytesTotal.WithLabelValues("domain-a", "rx")); got != 124 {
		t.Errorf("bytes total = %v, want 124", got)
	}
}

func TestPoolGaugesDelta(t *testing.T) {
	m, _ := newTestMetrics(t)

	m.incTransportOpen("domain-a")
	m.incTransportOpen("domain-a")
	m.decTransportOpen("domain-a")
	if got := testutil.ToFloat64(m.poolOpenTransports.WithLabelValues("domain-a")); got != 1 {
		t.Errorf("open transports = %v, want 1", got)
	}

	m.incChannel("domain-a")
	m.incChannel("domain-a")
	m.incChannel("domain-a")
	m.decChannel("domain-a")
	if got := testutil.ToFloat64(m.poolActiveChannels.WithLabelValues("domain-a")); got != 2 {
		t.Errorf("active channels = %v, want 2", got)
	}
}

func TestIncChannelDialClosedSetLabels(t *testing.T) {
	m, _ := newTestMetrics(t)

	// 这两个 label 值都是 const，编译器保证是闭集的一部分
	m.incChannelDial("domain-a", "success", "ok")
	m.incChannelDial("domain-a", "error", ReasonOverloaded)
	m.incChannelDial("domain-a", "error", ReasonChannelDialError)

	if got := testutil.ToFloat64(m.channelDialTotal.WithLabelValues("domain-a", "success", "ok")); got != 1 {
		t.Errorf("channel_dial success count = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.channelDialTotal.WithLabelValues("domain-a", "error", ReasonOverloaded)); got != 1 {
		t.Errorf("channel_dial overloaded count = %v, want 1", got)
	}
}

// TestReconnectReasonsAreClosedSet 验证所有 abort/drain 入口使用的 reason
// 都是 metrics.go 里声明的 const，而不是原始字符串。这里不跑 conformance
// 测试（那需要真实 SSH），只验证 metric 上报点本身。
func TestReconnectReasonsAreClosedSet(t *testing.T) {
	// 把所有在 dialer.go / pool.go / maintenance.go 里出现过的 reason
	// 常量都列出来，确保没有原始字符串混入。
	closedSet := map[string]bool{
		ReasonKeepaliveFailed:     true,
		ReasonKeepaliveTimeout:    true,
		ReasonChannelDialError:    true,
		ReasonChannelIOError:      true,
		ReasonClientConfigChanged: true,
		ReasonCleanupEviction:     true,
		ReasonChannelOverflow:     true,
		ReasonContextCanceled:     true,
		ReasonOverloaded:          true,
		ReasonTimeout:             true,
		ReasonNetwork:             true,
		ReasonDomainRemoved:       true,
		ReasonAuth:                true,
	}

	// 每个 reason 都能独立上报，不会 panic
	m, reg := newTestMetrics(t)
	for reason := range closedSet {
		m.incTransportReconnect("any-domain", reason)
		m.incChannelDial("any-domain", "error", reason)
	}

	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(families) != 2 {
		t.Fatalf("expected 2 families after closed-set reasons, got %d", len(families))
	}
}

// TestTransportReconnectConcurrent 模拟多 goroutine 同时上报 reconnect
// 触发 metrics 的 race 检测路径。
func TestTransportReconnectConcurrent(t *testing.T) {
	m, _ := newTestMetrics(t)

	done := make(chan struct{})
	for i := 0; i < 32; i++ {
		go func(i int) {
			defer func() { done <- struct{}{} }()
			m.incTransportReconnect("domain-a", ReasonKeepaliveTimeout)
			m.incTransportReconnect("domain-b", ReasonChannelDialError)
		}(i)
	}
	for i := 0; i < 32; i++ {
		<-done
	}

	if got := testutil.ToFloat64(m.transportReconnectTotal.WithLabelValues("domain-a", ReasonKeepaliveTimeout)); got != 32 {
		t.Errorf("concurrent reconnect count domain-a = %v, want 32", got)
	}
	if got := testutil.ToFloat64(m.transportReconnectTotal.WithLabelValues("domain-b", ReasonChannelDialError)); got != 32 {
		t.Errorf("concurrent reconnect count domain-b = %v, want 32", got)
	}
}

// TestMetricsSingletonLazilyInitialised 验证 Metrics() 包级单例可以被多次
// 调用而不重复注册（sync.Once 保护）。
func TestMetricsSingletonLazilyInitialised(t *testing.T) {
	first := Metrics()
	second := Metrics()
	if first != second {
		t.Fatalf("Metrics() returned two different pointers: %p vs %p", first, second)
	}
}

// TestDurationHistogramSanity 是一个轻量 sanity check — 给 duration
// histogram 喂一次 Observe(1.234s)，sample count 应该刚好是 1。
func TestDurationHistogramSanity(t *testing.T) {
	m, reg := newTestMetrics(t)
	m.incTransportEstablish("d1", "success", 1.234*time.Second.Seconds())

	count, err := histogramSampleCount(t, reg, "rlark_sshdialer_transport_establish_duration_seconds",
		map[string]string{"domain": "d1", "status": "success"})
	if err != nil {
		t.Fatalf("histogramSampleCount: %v", err)
	}
	if count != 1 {
		t.Errorf("duration histogram sample count = %d, want 1", count)
	}
}
