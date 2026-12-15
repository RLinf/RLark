package controllermanager

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

// fakeClock lets a test advance time without sleeping.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newTestMonitor(check managementReachabilityCheck, gracePeriod time.Duration) (*managementHealthMonitor, *fakeClock) {
	clock := &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	return newManagementHealthMonitor(check, time.Hour, gracePeriod, clock.Now), clock
}

func TestManagementHealthMonitorHealthyWhileReachable(t *testing.T) {
	monitor, clock := newTestMonitor(func(context.Context) error { return nil }, time.Minute)

	// A reachable management API is reconfirmed by every probe, so the time
	// since the last confirmation never grows past the grace period.
	for i := 0; i < 4; i++ {
		clock.Advance(30 * time.Second)
		monitor.probe(context.Background())
	}

	if err := monitor.Healthz(nil); err != nil {
		t.Fatalf("expected healthy while reachable, got %v", err)
	}
}

func TestManagementHealthMonitorToleratesOutageWithinGracePeriod(t *testing.T) {
	monitor, clock := newTestMonitor(func(context.Context) error { return errors.New("i/o timeout") }, 5*time.Minute)

	monitor.probe(context.Background())
	clock.Advance(4 * time.Minute)

	if err := monitor.Healthz(nil); err != nil {
		t.Fatalf("expected healthy inside grace period, got %v", err)
	}
}

func TestManagementHealthMonitorFailsAfterSustainedOutage(t *testing.T) {
	dialErr := errors.New("dial tcp 10.0.0.1:6443: i/o timeout")
	monitor, clock := newTestMonitor(func(context.Context) error { return dialErr }, 5*time.Minute)

	monitor.probe(context.Background())
	clock.Advance(6 * time.Minute)

	err := monitor.Healthz(nil)
	if err == nil {
		t.Fatal("expected liveness failure after sustained outage")
	}
	// The dial error is the only clue an operator gets about which endpoint
	// went away, so it must survive wrapping.
	if !errors.Is(err, dialErr) {
		t.Fatalf("expected the dial error to stay in the chain, got %v", err)
	}
}

// A process that never reached the management API must also become unhealthy:
// the frozen kubeconfig case can point at a dead address from the very first
// connection attempt.
func TestManagementHealthMonitorFailsWhenNeverReachable(t *testing.T) {
	monitor, clock := newTestMonitor(func(context.Context) error { return errors.New("connection refused") }, time.Minute)

	clock.Advance(2 * time.Minute)
	monitor.probe(context.Background())

	if err := monitor.Healthz(nil); err == nil {
		t.Fatal("expected liveness failure when the management API was never reachable")
	}
}

func TestManagementHealthMonitorRecoveryResetsGracePeriod(t *testing.T) {
	var fail bool
	check := func(context.Context) error {
		if fail {
			return errors.New("i/o timeout")
		}
		return nil
	}
	monitor, clock := newTestMonitor(check, 5*time.Minute)

	fail = true
	monitor.probe(context.Background())
	clock.Advance(6 * time.Minute)
	if err := monitor.Healthz(nil); err == nil {
		t.Fatal("expected liveness failure before recovery")
	}

	fail = false
	monitor.probe(context.Background())
	clock.Advance(4 * time.Minute)
	fail = true
	monitor.probe(context.Background())

	if err := monitor.Healthz(nil); err != nil {
		t.Fatalf("expected the grace period to restart after recovery, got %v", err)
	}
}

// Shutdown cancels the probe context. Recording that cancellation as an outage
// would make the probe report a failure the management API never had.
func TestManagementHealthMonitorIgnoresCancelledProbe(t *testing.T) {
	monitor, clock := newTestMonitor(func(ctx context.Context) error { return ctx.Err() }, time.Minute)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	monitor.probe(ctx)
	clock.Advance(30 * time.Second)

	if err := monitor.Healthz(nil); err != nil {
		t.Fatalf("expected a cancelled probe to be ignored, got %v", err)
	}
	monitor.mu.Lock()
	lastErr := monitor.lastErr
	monitor.mu.Unlock()
	if lastErr != nil {
		t.Fatalf("expected a cancelled probe not to be recorded as an outage, got %v", lastErr)
	}
}

// The check must not depend on a probe having recorded an error. A monitor
// whose probe loop never ran has observed nothing, and reporting health it
// never observed is what lets a process that cannot reach the management API
// stay alive indefinitely.
func TestManagementHealthMonitorFailsWhenNeverProbed(t *testing.T) {
	monitor, clock := newTestMonitor(func(context.Context) error { return nil }, time.Minute)

	clock.Advance(2 * time.Minute)

	if err := monitor.Healthz(nil); err == nil {
		t.Fatal("expected liveness failure when reachability was never confirmed")
	}
}

func TestManagementHealthMonitorStartStopsOnContextDone(t *testing.T) {
	probed := make(chan struct{}, 1)
	check := func(context.Context) error {
		select {
		case probed <- struct{}{}:
		default:
		}
		return nil
	}
	monitor, _ := newTestMonitor(check, time.Minute)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- monitor.Start(ctx) }()

	select {
	case <-probed:
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not probe immediately")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Start returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return after context cancellation")
	}
}

// neverSyncingCache reproduces the condition the monitor exists for: the
// management API the informers watch is gone, so no cache ever syncs.
type neverSyncingCache struct {
	cache.Cache
}

func (neverSyncingCache) Start(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

func (neverSyncingCache) WaitForCacheSync(ctx context.Context) bool {
	<-ctx.Done()
	return false
}

func reserveLoopbackAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve probe address: %v", err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("release probe address: %v", err)
	}
	return addr
}

func healthzStatus(t *testing.T, addr string) int {
	t.Helper()
	resp, err := http.Get("http://" + addr + "/healthz")
	if err != nil {
		return 0
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode
}

func waitForHealthzStatus(t *testing.T, addr string, want int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var got int
	for time.Now().Before(deadline) {
		got = healthzStatus(t, addr)
		if got == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected /healthz status %d, got %d", want, got)
}

// The monitor must keep probing while the informer caches are unsynced.
// controller-runtime starts non-cache runnables only after every cache has
// synced, so a monitor registered as a manager runnable would stay silent in
// exactly the situation it is meant to detect, and liveness would never fail.
func TestControllerManagerStartMonitorsWhileCachesNeverSync(t *testing.T) {
	addr := reserveLoopbackAddr(t)
	probed := make(chan struct{}, 1)
	clock := &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	check := func(context.Context) error {
		select {
		case probed <- struct{}{}:
		default:
		}
		return errors.New("dial tcp 10.0.0.1:6443: connect: connection refused")
	}
	monitor := newManagementHealthMonitor(check, 10*time.Millisecond, time.Minute, clock.Now)

	mgr, err := manager.New(&rest.Config{Host: "http://127.0.0.1:1"}, manager.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: addr,
		NewCache: func(*rest.Config, cache.Options) (cache.Cache, error) {
			return neverSyncingCache{}, nil
		},
	})
	if err != nil {
		t.Fatalf("create manager: %v", err)
	}
	if err := mgr.AddHealthzCheck("management-api", monitor.Healthz); err != nil {
		t.Fatalf("add health check: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		// Start is not expected to return: controller-runtime leaves its cache
		// start group only once every cache has signalled ready, and a cache
		// that cannot reach the API server never signals, not even after
		// cancellation. That is precisely why the process has to be ended from
		// the outside, and why the monitor must run beside the manager.
		_ = (&ControllerManager{mgr: mgr, monitor: monitor}).Start(ctx)
	}()

	select {
	case <-probed:
	case <-time.After(10 * time.Second):
		t.Fatal("the monitor never probed while the informer caches were unsynced")
	}

	waitForHealthzStatus(t, addr, http.StatusOK)
	clock.Advance(2 * time.Minute)
	waitForHealthzStatus(t, addr, http.StatusInternalServerError)
}

func TestConfigValidateRejectsNegativeManagementGracePeriod(t *testing.T) {
	config := DefaultConfig()
	config.ManagementUnreachableGracePeriod = -time.Second

	if err := config.Validate(); err == nil {
		t.Fatal("expected validation to reject a negative grace period")
	}
}
