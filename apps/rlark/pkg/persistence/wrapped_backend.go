package persistence

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/controller"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
)

// WrappedBackend wraps a persistence.Backend and emits provider_call_total /
// provider_call_duration_seconds observations on every method call. The
// wrapper is the single source of Provider metrics for Persistence — both
// controller-manager's sync path and Gateway's query path can share it.
//
// metrics may be nil; every observe call becomes a no-op when metrics is nil,
// which keeps wrappedBackends usable in unit tests.
//
// reason classification helpers below map a general error to one of the
// Reason* closed-set constants in base.go. The mapping is deliberately
// bounded so the reason label never grows with arbitrary error text.
type WrappedBackend struct {
	inner    Backend
	provider string // one of controller.ProviderPersistencePostgres / ProviderPersistenceSecret
	metrics  *controller.Metrics
}

// NewWrappedBackend wraps the supplied inner Backend. provider must be one of
// the controller.ProviderPersistence* constants; metrics may be nil.
func NewWrappedBackend(inner Backend, provider string, metrics *controller.Metrics) *WrappedBackend {
	return &WrappedBackend{inner: inner, provider: provider, metrics: metrics}
}

// classifyError maps a general error to one of the closed-set Provider reason
// constants. Unknown errors fall back to ReasonBackendWrite so every error has
// a label value — never a raw error string.
func classifyError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return controller.ReasonBackendTimeout
	}
	if errors.Is(err, context.Canceled) {
		// ctx 被取消通常是调用方主动取消（进程停止），不算 Provider 故障，
		// 但我们仍然计数并打一个明确标签，让 operator 能区分主动取消 vs Provider 失败。
		return controller.ReasonBackendUnavailable
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "duplicate key") || strings.Contains(msg, "unique"):
		return controller.ReasonDuplicateKey
	case strings.Contains(msg, "connection refused") || strings.Contains(msg, "no such host") || strings.Contains(msg, "i/o timeout"):
		return controller.ReasonBackendUnavailable
	case strings.Contains(msg, "decode") || strings.Contains(msg, "unmarshal") || strings.Contains(msg, "json"):
		return controller.ReasonBackendDecode
	default:
		return controller.ReasonBackendWrite
	}
}

// observe records one call's metric observation. It is a helper so every
// Backend method can defer one call without duplicating the start/elapsed/result/reason
// pattern.
func (w *WrappedBackend) observe(operation string, err error, elapsed time.Duration) {
	if err != nil {
		w.metrics.ObserveProviderCall(w.provider, operation, controller.ResultError, classifyError(err), elapsed)
		return
	}
	w.metrics.ObserveProviderCall(w.provider, operation, controller.ResultSuccess, controller.ResultSuccess, elapsed)
}

func (w *WrappedBackend) Save(ctx context.Context, m db.ResourceModel) error {
	start := time.Now()
	err := w.inner.Save(ctx, m)
	w.observe(controller.OpSave, err, time.Since(start))
	return err
}

func (w *WrappedBackend) Load(ctx context.Context, kind, namespace, name string) (*Resource, error) {
	start := time.Now()
	res, err := w.inner.Load(ctx, kind, namespace, name)
	w.observe(controller.OpLoad, err, time.Since(start))
	return res, err
}

func (w *WrappedBackend) List(ctx context.Context, kind string, opts db.ListOptions) (*ListResult, error) {
	start := time.Now()
	res, err := w.inner.List(ctx, kind, opts)
	w.observe(controller.OpList, err, time.Since(start))
	return res, err
}

func (w *WrappedBackend) Delete(ctx context.Context, kind, namespace, name string) error {
	start := time.Now()
	err := w.inner.Delete(ctx, kind, namespace, name)
	w.observe(controller.OpDelete, err, time.Since(start))
	return err
}

// HealthProbe executes a lightweight query against the wrapped backend and
// reports whether it succeeded. The probe does not modify state — for
// PostgresBackend it reuses db.HealthCheck; for SecretBackend it does a
// Get on a well-known Secret to verify reachability.
//
// Returns true if the backend is healthy. The caller is responsible for
// mapping the result to SetProviderHealth at its chosen cadence.
func (w *WrappedBackend) HealthProbe(ctx context.Context) bool {
	type probeable interface {
		HealthProbe(ctx context.Context) error
	}
	if p, ok := w.inner.(probeable); ok {
		return p.HealthProbe(ctx) == nil
	}
	// Fallback: do a List with an empty kind. This is a lightweight reachability
	// check — a backend that is down will fail at transport level, while a
	// validation error (empty kind is invalid) means the backend is alive and
	// answering. We treat transport errors as unhealthy.
	_, err := w.inner.List(ctx, "", db.ListOptions{})
	if err == nil {
		return true
	}
	// If the backend answers with a validation error (e.g. "empty kind"), it is
	// reachable. The classifyError heuristic cannot distinguish validation from
	// backend failure precisely, so we use the simpler rule: any error whose
	// message does NOT match the known "unavailable" patterns is treated as
	// healthy (the backend did answer). Transport-level failures are unhealthy.
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "connection refused"),
		strings.Contains(msg, "no such host"),
		strings.Contains(msg, "i/o timeout"),
		strings.Contains(msg, "network is unreachable"),
		strings.Contains(msg, "server closed the connection"),
		strings.Contains(msg, "tls handshake timeout"):
		return false
	default:
		return true
	}
}
