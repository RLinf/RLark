package controllermanager

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
)

const (
	// defaultManagementProbeInterval is how often the monitor asks the
	// management API whether it is still reachable. It is well below the
	// grace period so a single lost reply cannot trip the probe.
	defaultManagementProbeInterval = 15 * time.Second
	// defaultManagementProbeTimeout bounds one reachability request. The
	// request only has to reach the endpoint, so a short bound keeps the
	// monitor responsive while the endpoint is blackholing traffic.
	defaultManagementProbeTimeout = 5 * time.Second
)

// managementReachabilityCheck reports whether the management API answers.
type managementReachabilityCheck func(context.Context) error

// newDiscoveryReachabilityCheck returns a check that asks the management API
// for its version. The endpoint is unauthenticated-by-default, cheap, and
// served before any logical cluster exists, so a failure means the endpoint
// itself is unreachable rather than that a particular resource is missing.
func newDiscoveryReachabilityCheck(restConfig *rest.Config) (managementReachabilityCheck, error) {
	probeConfig := rest.CopyConfig(restConfig)
	probeConfig.Timeout = defaultManagementProbeTimeout
	client, err := discovery.NewDiscoveryClientForConfig(probeConfig)
	if err != nil {
		return nil, fmt.Errorf("create management discovery client: %w", err)
	}
	return func(ctx context.Context) error {
		return client.RESTClient().Get().AbsPath("/version").Do(ctx).Error()
	}, nil
}

// managementHealthMonitor tracks how long the management API has been
// unreachable and exposes that as a liveness check.
//
// The process resolves its management endpoint once, at startup, from the
// kubeconfig it was given. When that endpoint moves -- a rebuilt management
// API server gets a new address, and a projected kubeconfig volume is not
// refreshed inside a running Pod -- the client keeps dialing an address that
// no longer exists and no amount of in-process retrying can recover. A
// restart is the only path back, so a sustained outage has to surface as a
// liveness failure.
//
// A transient outage must not do the same, because restarting then only
// delays recovery. The monitor therefore reports failure only after the
// management API has been continuously unreachable for the whole grace
// period.
type managementHealthMonitor struct {
	check       managementReachabilityCheck
	interval    time.Duration
	gracePeriod time.Duration
	now         func() time.Time

	mu          sync.Mutex
	lastSuccess time.Time
	lastErr     error
}

func newManagementHealthMonitor(check managementReachabilityCheck, interval, gracePeriod time.Duration, now func() time.Time) *managementHealthMonitor {
	return &managementHealthMonitor{
		check:       check,
		interval:    interval,
		gracePeriod: gracePeriod,
		now:         now,
		// Start the clock at construction time so a process that never
		// reaches the management API also becomes unhealthy once the
		// grace period elapses.
		lastSuccess: now(),
	}
}

// Start probes the management API until ctx is done.
func (m *managementHealthMonitor) Start(ctx context.Context) error {
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	m.probe(ctx)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			m.probe(ctx)
		}
	}
}

func (m *managementHealthMonitor) probe(ctx context.Context) {
	err := m.check(ctx)
	// A cancelled context means the process is shutting down, not that the
	// management API is gone; recording it would make the probe lie.
	if err != nil && ctx.Err() != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastErr = err
	if err == nil {
		m.lastSuccess = m.now()
	}
}

// Healthz fails once the management API has not been confirmed reachable for
// longer than the grace period.
//
// The verdict rests on lastSuccess alone, never on whether a probe recorded an
// error. "Confirmed unreachable" and "never confirmed reachable" have the same
// consequence for a process that cannot re-resolve its endpoint, so a monitor
// whose probe loop never started, stopped, or wedged must fail the check too
// rather than report health it never observed.
func (m *managementHealthMonitor) Healthz(*http.Request) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	unconfirmedFor := m.now().Sub(m.lastSuccess)
	if unconfirmedFor <= m.gracePeriod {
		return nil
	}
	if m.lastErr != nil {
		return fmt.Errorf("management API unreachable for %s (grace period %s): %w",
			unconfirmedFor.Truncate(time.Second), m.gracePeriod, m.lastErr)
	}
	return fmt.Errorf("management API reachability unconfirmed for %s (grace period %s)",
		unconfirmedFor.Truncate(time.Second), m.gracePeriod)
}
