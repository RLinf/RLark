package distributed

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	"github.com/rlinf/rlark/apps/rlark/pkg/reconcile"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/util/workqueue"
)

// PassResult reuses the common reconciliation outcome/retry vocabulary. It is
// not Task status: ObservationPublished means a pass published current backend
// evidence, not that a workload has reached semantic success.
type PassResult = reconcile.Result[Observation]

// ReconcilePass adds an explicit scheduling outcome to a node pass. A fresh
// post-publication read ensures cleanup progress is classified from current
// state rather than from assumed effect results.
func (n *Node) ReconcilePass(ctx context.Context, key string) (PassResult, error) {
	if err := n.Reconcile(ctx, key); err != nil {
		return classifyPass(err), err
	}
	a, err := n.access.Get(ctx, key)
	if err != nil {
		return classifyPass(err), err
	}
	if a.Observation == nil || a.Observation.AssignmentUID != a.Ref.UID || a.Observation.Version != a.Version {
		err = fault.New(fault.Conflict, "target changed after observation publication")
		return classifyPass(err), err
	}
	if a.Stopped && !CleanupConfirmed(a) {
		return PassResult{Outcome: reconcile.OutcomeCleanupInProgress, Retry: reconcile.RetryDirective{Class: reconcile.RetryInProgress}, Reason: "CleanupPending"}, nil
	}
	return PassResult{Outcome: reconcile.OutcomeSucceeded, Retry: reconcile.RetryDirective{Class: reconcile.RetryNone}, Reason: "ObservationPublished"}, nil
}

func classifyPass(err error) PassResult {
	result := PassResult{Outcome: reconcile.OutcomeRetrying, Retry: reconcile.RetryDirective{Class: reconcile.RetryTransient}, Reason: "DependencyUnavailable"}
	switch {
	case fault.Is(err, fault.NotFound), apierrors.IsNotFound(err):
		result.Outcome, result.Retry.Class, result.Reason = reconcile.OutcomeDropped, reconcile.RetryNone, "TargetMissing"
	case fault.Is(err, fault.Conflict), apierrors.IsConflict(err):
		result.Retry.Class, result.Reason = reconcile.RetryConflict, "TargetChanged"
	case fault.Is(err, fault.PermissionDenied):
		result.Outcome, result.Retry.Class, result.Reason = reconcile.OutcomeBlocked, reconcile.RetryOnChange, "AuthorizationDenied"
	case fault.Is(err, fault.InvalidArgument), fault.Is(err, fault.FailedPrecondition):
		result.Outcome, result.Retry.Class, result.Reason = reconcile.OutcomeBlocked, reconcile.RetryOnChange, "TargetRejected"
	}
	return result
}

type RunnerOptions struct {
	Workers  int
	Resync   time.Duration
	Timeout  time.Duration
	RetryMin time.Duration
	RetryMax time.Duration
	// Report is optional diagnostics, invoked concurrently by workers. It must
	// be concurrency-safe, return promptly and not drive execution decisions.
	Report func(string, PassResult, error)
}

// Runner is an explicitly started node shell. No goroutine or I/O is created by
// NewRunner. One instance owns one Run at a time; Run may be restarted after exit.
type Runner struct {
	source  WorkSource
	options RunnerOptions
	running atomic.Bool
}

// WorkSource provides current keys and classified passes to the same explicit
// scheduling shell for node and control-side execution. It owns no goroutines.
type WorkSource interface {
	ListKeys(context.Context) ([]string, error)
	ReconcilePass(context.Context, string) (PassResult, error)
}

type nodeSource struct{ *Node }

func (n nodeSource) ListKeys(ctx context.Context) ([]string, error) {
	records, err := n.access.List(ctx)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(records))
	for _, a := range records {
		keys = append(keys, a.Key)
	}
	return keys, nil
}

func NewRunner(node *Node, options RunnerOptions) (*Runner, error) {
	if node == nil {
		return nil, fmt.Errorf("node runner requires node")
	}
	return NewWorkRunner(nodeSource{node}, options)
}

// NewWorkRunner shares scheduling, backoff and shutdown without giving the
// neutral shell access to management Tasks, credentials or concrete providers.
func NewWorkRunner(source WorkSource, options RunnerOptions) (*Runner, error) {
	if source == nil || options.Workers < 1 || options.Resync <= 0 || options.Timeout <= 0 || options.RetryMin <= 0 || options.RetryMax < options.RetryMin {
		return nil, fmt.Errorf("node runner requires workers and positive resync, timeout and bounded retry intervals")
	}
	return &Runner{source: source, options: options}, nil
}

type jitterLimiter struct {
	workqueue.TypedRateLimiter[string]
	max time.Duration
}

func (l jitterLimiter) When(key string) time.Duration {
	delay := l.TypedRateLimiter.When(key)
	// Add up to 20% jitter without exceeding the configured upper bound.
	extra := time.Duration(float64(delay) * 0.2 * rand.Float64())
	if extra > l.max-delay {
		return l.max
	}
	return delay + extra
}

func (r *Runner) Run(ctx context.Context) error {
	if !r.running.CompareAndSwap(false, true) {
		return fmt.Errorf("node runner is already running")
	}
	defer r.running.Store(false)
	if err := ctx.Err(); err != nil {
		return err
	}
	options := r.options
	limiter := jitterLimiter{TypedRateLimiter: workqueue.NewTypedItemExponentialFailureRateLimiter[string](options.RetryMin, options.RetryMax), max: options.RetryMax}
	queue := workqueue.NewTypedRateLimitingQueue[string](limiter)
	var workers sync.WaitGroup
	defer func() { queue.ShutDown(); workers.Wait() }()
	for range options.Workers {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for {
				key, shutdown := queue.Get()
				if shutdown {
					return
				}
				passCtx, cancel := context.WithTimeout(ctx, options.Timeout)
				result, err := r.source.ReconcilePass(passCtx, key)
				cancel()
				if options.Report != nil {
					options.Report(key, result, err)
				}
				switch result.Retry.Class {
				case reconcile.RetryTransient, reconcile.RetryConflict:
					queue.AddRateLimited(key)
				case reconcile.RetryInProgress:
					queue.Forget(key)
					queue.AddAfter(key, options.RetryMin)
				default:
					queue.Forget(key)
				}
				queue.Done(key)
			}
		}()
	}
	// A complete startup/periodic scan repairs lost notifications. Failed lists
	// enqueue nothing; they are not successful empty snapshots. Scan failures
	// use a separate bounded backoff so a node cannot hammer an unavailable API.
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			scanCtx, cancel := context.WithTimeout(ctx, options.Timeout)
			keys, err := r.source.ListKeys(scanCtx)
			cancel()
			if err != nil {
				if options.Report != nil {
					options.Report("", classifyPass(err), err)
				}
				timer.Reset(limiter.When("scan"))
				continue
			}
			limiter.Forget("scan")
			for _, key := range keys {
				queue.Add(key)
			}
			timer.Reset(options.Resync)
		}
	}
}
