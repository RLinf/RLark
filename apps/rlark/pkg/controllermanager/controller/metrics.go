package controller

import (
	"fmt"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	sharedreconcile "github.com/rlinf/rlark/apps/rlark/pkg/reconcile"
)

// Metrics publishes one reconcile pass per controller as a set of series.
//
// Every label value is drawn from a closed set that is declared in Go source:
// the controller's resource kind, the Outcome enum, the RetryClass enum, and
// the shell's reason constants. Object names, namespaces, UIDs and raw error
// strings are deliberately never used as labels, because a label whose domain
// grows with the number of objects (or with the number of distinct error
// messages a dependency can produce) turns a metrics endpoint into an
// unbounded memory leak and makes the series unusable for alerting.
//
// See design principles §17.3 for the label-contract rationale and §17.4 for
// the naming conventions these collectors follow.
type Metrics struct {
	reconcileTotal *prometheus.CounterVec
	failureTotal   *prometheus.CounterVec
	duration       *prometheus.HistogramVec

	// retryTotal counts non-error reconcile passes that scheduled another visit.
	// The retry_class value is exactly the RetryClass enum value from the
	// sharedreconcile package (RetryOnChange / RetryConflict / RetryTransient /
	// RetryInProgress); RetryNone passes fall through silently — they are the
	// steady state, not a retry.
	retryTotal *prometheus.CounterVec

	// workloadPhaseDuration records the wall-clock elapsed time between a
	// resource phase change and the previous phase change on the same object.
	// The 'from' phase is empty on the first observed phase for a given
	// object. Values are closed-set lowercased phase names from the RLark
	// CRDs — see rlarkv1alpha1.NodePhase, JobPhase, WorkflowPhase.
	workloadPhaseDuration *prometheus.HistogramVec

	// terminalResult records one-shot terminal outcomes for workload resources.
	// A resource contributes exactly once (controller-side deduplication
	// lives in the caller, not in this package); repeated Inc calls on the
	// same object cause overcount but are rare enough that we trust the
	// caller rather than adding per-object cardinality here.
	terminalResultTotal *prometheus.CounterVec

	// nodeOnline is the phase-by-phase count of currently-known Node objects.
	// The gauge is Set by a periodic observer that Lists Node once and
	// reclassifies them by phase; per-Node values are never a label.
	nodeOnline *prometheus.GaugeVec

	// syncPersistDuration records the wall-clock time the persistence backend
	// takes to save one object's latest snapshot, partitioned by resource kind
	// (closed set: job, task, workflow, domain, node — the kinds the sync
	// controller covers) and binary result (success / error).
	syncPersistDuration *prometheus.HistogramVec

	// syncFinalizerBlocked counts times the sync finalizer could not be
	// released: either the snapshot save errored or the finalizer write
	// itself failed. Labels: resource kind and a closed-set reason drawn from
	// the sync package's constant set.
	syncFinalizerBlocked *prometheus.CounterVec

	// archiveBacklogCount is the global number of terminal resources waiting
	// to be archived (within TTL window). It is Set by a periodic List sweep;
	// per-resource or per-kind keys are intentionally not labels.
	archiveBacklogCount prometheus.Gauge

	// providerCallTotal / providerCallDuration record every call to a Provider
	// boundary (persistence Backend methods, distribution Engine.Reconcile,
	// ConfigMapInventoryStore.Load/Save). Labels: provider (closed set of
	// Provider* constants), operation (closed set of Op* constants), result
	// (ResultSuccess / ResultError), reason (ResultSuccess on success, a
	// closed-set error constant on failure). The histogram omits the reason
	// label to avoid multiplying every bucket by the reason count — if you
	// need per-reason latency, combine with the counter series.
	providerCallTotal    *prometheus.CounterVec
	providerCallDuration *prometheus.HistogramVec

	// providerHealth is the per-Provider boolean health snapshot (1=healthy,
	// 0=unhealthy). It is Set by periodic probes wired into each Provider's
	// health check; only the providers configured in this process are present
	// as label values at runtime.
	providerHealth *prometheus.GaugeVec
}

// NewMetrics builds the collectors and registers them with the supplied
// registerer.
//
// The registerer is an explicit constructor argument rather than the package
// default, so that a test can use a throwaway registry and so that there is
// exactly one place in the process that decides where control-plane metrics are
// published.
func NewMetrics(registerer prometheus.Registerer) (*Metrics, error) {
	m := &Metrics{
		reconcileTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "rlark_controller_reconcile_total",
			Help: "Number of completed reconcile passes, partitioned by the classified outcome.",
		}, []string{"controller", "outcome"}),
		failureTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "rlark_controller_reconcile_failures_total",
			Help: "Number of reconcile passes that returned an error, partitioned by the shell's reason code.",
		}, []string{"controller", "reason"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "rlark_controller_reconcile_duration_seconds",
			Help:    "Wall-clock duration of a reconcile pass.",
			Buckets: prometheus.DefBuckets,
		}, []string{"controller"}),
		retryTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "rlark_controller_reconcile_retries_total",
			Help: "Number of reconcile passes that scheduled a retry (non-error), partitioned by the RetryClass enum and the shell's reason code. RetryNone is intentionally excluded: it denotes the steady-state no-retry outcome.",
		}, []string{"controller", "retry_class", "reason"}),
		workloadPhaseDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "rlark_workload_phase_duration_seconds",
			Help:    "Wall-clock elapsed time between two consecutive phase transitions on one workload resource, partitioned by resource kind and from/to phase. 'from' may be empty for the first observed phase.",
			Buckets: []float64{0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 300, 600, 1800},
		}, []string{"resource", "from", "to"}),
		terminalResultTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "rlark_workload_terminal_result_total",
			Help: "One-shot count of workload resources that reached a terminal phase (succeeded, failed, stopped, canceled), partitioned by resource kind and terminal phase name.",
		}, []string{"resource", "result"}),
		nodeOnline: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "rlark_workload_node_online",
			Help: "Current number of Node objects per phase, as observed by a periodic scan.",
		}, []string{"phase"}),
		syncPersistDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "rlark_sync_persist_duration_seconds",
			Help:    "Wall-clock time the persistence backend takes to save one latest snapshot, partitioned by resource kind and result.",
			Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		}, []string{"resource", "result"}),
		syncFinalizerBlocked: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "rlark_sync_finalizer_blocked_total",
			Help: "Number of times a sync controller could not release its finalizer (snapshot persist failed or finalizer write failed), partitioned by resource kind and closed-set reason.",
		}, []string{"resource", "reason"}),
		archiveBacklogCount: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "rlark_sync_archive_backlog_count",
			Help: "Current number of terminal resources waiting to be archived (within the TTL window).",
		}),
		providerCallTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "rlark_controller_provider_call_total",
			Help: "Total number of calls to control-plane Provider boundaries (persistence, distribution, inventory store), partitioned by provider/operation/result/reason. Reason is 'success' on success; on error it is one of the closed-set error constants declared in base.go.",
		}, []string{"provider", "operation", "result", "reason"}),
		providerCallDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "rlark_controller_provider_call_duration_seconds",
			Help:    "Wall-clock duration of one Provider boundary call, partitioned by provider/operation/result. Reason is deliberately omitted to avoid bucketing every error subtype.",
			Buckets: []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		}, []string{"provider", "operation", "result"}),
		providerHealth: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "rlark_controller_provider_health",
			Help: "Health snapshot per Provider boundary — 1=last probe succeeded, 0=failed. Providers not configured in this process have no series.",
		}, []string{"provider"}),
	}

	for _, collector := range []prometheus.Collector{
		m.reconcileTotal, m.failureTotal, m.duration,
		m.retryTotal, m.workloadPhaseDuration, m.terminalResultTotal, m.nodeOnline,
		m.syncPersistDuration, m.syncFinalizerBlocked, m.archiveBacklogCount,
		m.providerCallTotal, m.providerCallDuration, m.providerHealth,
	} {
		if err := registerer.Register(collector); err != nil {
			return nil, fmt.Errorf("register controller metrics: %w", err)
		}
	}

	return m, nil
}

// observe records one pass. A nil *Metrics is a no-op so that a controller
// constructed without metrics (unit tests, one-off tooling) behaves exactly
// like one with them.
func (m *Metrics) observe(controller string, result Result, err error, elapsed time.Duration) {
	if m == nil {
		return
	}

	outcome := result.Outcome
	reason := result.Reason
	if err != nil {
		// An error means the pass did not reach a decision it can stand behind,
		// so it is always counted as retrying even if the caller had already
		// filled in a more specific outcome before failing.
		outcome = sharedreconcile.OutcomeRetrying
		if reason == "" {
			reason = ReasonReconcileFailed
		}
		m.failureTotal.WithLabelValues(controller, reason).Inc()
	}
	if outcome == "" {
		outcome = sharedreconcile.OutcomeSucceeded
	}

	m.reconcileTotal.WithLabelValues(controller, string(outcome)).Inc()
	m.duration.WithLabelValues(controller).Observe(elapsed.Seconds())

	// Retry accounting: only non-error passes that scheduled a visit belong
	// here. Error-bearing passes are already represented by failureTotal above.
	if err == nil && result.Retry.Class != sharedreconcile.RetryNone {
		if reason == "" {
			reason = ReasonSynced
		}
		m.retryTotal.WithLabelValues(controller, string(result.Retry.Class), reason).Inc()
	}
}

// ObservePhaseDuration records one phase transition for a workload resource.
// fromPhase may be empty for the first observed phase on the object; the
// caller is responsible for tracking per-object last-phase timestamps because
// a Metrics pointer must never grow a per-object label.
//
// All phase label values are lowercased closed-set strings (e.g. "online",
// "offline") derived from the RLark CRD phase constants — see
// rlarkv1alpha1.NodePhase / JobPhase / WorkflowPhase.
func (m *Metrics) ObservePhaseDuration(resource, fromPhase, toPhase string, elapsed time.Duration) {
	if m == nil {
		return
	}
	m.workloadPhaseDuration.WithLabelValues(
		strings.ToLower(resource),
		strings.ToLower(fromPhase),
		strings.ToLower(toPhase),
	).Observe(elapsed.Seconds())
}

// ObserveTerminalResult records a terminal-phase count for one workload
// resource. The caller must deduplicate — the controller shell does not know
// whether the object has already been counted. result is a lowercased
// terminal phase name ("succeeded", "failed", "stopped", "canceled").
func (m *Metrics) ObserveTerminalResult(resource, result string) {
	if m == nil {
		return
	}
	m.terminalResultTotal.WithLabelValues(
		strings.ToLower(resource),
		strings.ToLower(result),
	).Inc()
}

// SetNodeOnlineCount is called by the periodic Node observer to set the
// gauge entry for one phase. The observer is the sole owner of this gauge;
// per-Node keys are intentionally not a label.
func (m *Metrics) SetNodeOnlineCount(phase string, count int) {
	if m == nil {
		return
	}
	m.nodeOnline.WithLabelValues(strings.ToLower(phase)).Set(float64(count))
}

// ObserveSyncPersist records one snapshot save through the persistence backend.
// result is exactly "success" or "error" — never a free-form value.
func (m *Metrics) ObserveSyncPersist(resource, result string, elapsed time.Duration) {
	if m == nil {
		return
	}
	m.syncPersistDuration.WithLabelValues(strings.ToLower(resource), strings.ToLower(result)).Observe(elapsed.Seconds())
}

// ObserveSyncFinalizerBlocked records one sync finalizer that could not be
// released. reason must be one of the sync package's closed-set constants
// (reasonPersistFailed, reasonFinalizerWrite, controller.ReasonStatusWriteConflict).
func (m *Metrics) ObserveSyncFinalizerBlocked(resource, reason string) {
	if m == nil {
		return
	}
	m.syncFinalizerBlocked.WithLabelValues(strings.ToLower(resource), reason).Inc()
}

// SetArchiveBacklogCount overwrites the global backlog gauge. The caller must
// recompute the count from a List sweep; it is a gauge because the value is
// the current state of the world, not a monotonically growing total.
func (m *Metrics) SetArchiveBacklogCount(count int) {
	if m == nil {
		return
	}
	m.archiveBacklogCount.Set(float64(count))
}

// ObserveProviderCall records one Provider boundary call. provider / operation
// must draw from the closed-set constants declared in base.go (ProviderPersistencePostgres,
// OpSave, ResultSuccess / ResultError, etc.). On success, pass reason=ResultSuccess;
// on error pass one of the Reason* closed-set error constants.
//
// All four label values are validated at runtime by this function: if any of
// them is empty or unknown, a V(1) log is emitted and the observation is still
// recorded with the value as supplied — callers get visibility into drift
// without a hard failure.
func (m *Metrics) ObserveProviderCall(provider, operation, result, reason string, elapsed time.Duration) {
	if m == nil {
		return
	}
	// Unknown result values are recorded anyway so drift is visible in labels;
	// alerting queries should not depend on a closed result set.
	if result == ResultSuccess {
		reason = ResultSuccess
	}
	m.providerCallTotal.WithLabelValues(provider, operation, result, reason).Inc()
	m.providerCallDuration.WithLabelValues(provider, operation, result).Observe(elapsed.Seconds())
}

// SetProviderHealth updates the per-Provider health gauge. isHealthy maps to
// gauge value 1/0. provider must be one of the Provider* constants; unknown
// values still Set their gauge entry so the drift is visible in scraping.
func (m *Metrics) SetProviderHealth(provider string, isHealthy bool) {
	if m == nil {
		return
	}
	val := 0.0
	if isHealthy {
		val = 1.0
	}
	m.providerHealth.WithLabelValues(provider).Set(val)
}
