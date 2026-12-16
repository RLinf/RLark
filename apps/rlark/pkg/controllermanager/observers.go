package controllermanager

import (
	"context"
	"reflect"
	"time"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/archive"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/controller"
)

// observerTickInterval is the cadence at which the periodic resource-count
// observers scan the cluster and republish their gauge values. They do not
// emit events or drive state, so a ~30s interval keeps the metrics reasonably
// fresh without hammering the API server.
const observerTickInterval = 30 * time.Second

// nodePhaseObserver Lists all Node objects once per tick, classifies each by
// Status.Phase, and Sets the phase-bucketed gauge on the shared Metrics.
// Per-Node identifiers are deliberately not a label — a gauge whose domain
// grows with the node count would be an unbounded cardinality leak.
//
// Disappeared phases are reset to zero each tick so the gauge does not retain
// stale values after all nodes of a phase have transitioned away.
type nodePhaseObserver struct {
	client   client.Client
	metrics  *controller.Metrics
	interval time.Duration
	known    map[string]struct{} // all phase labels we have ever emitted
}

func (o *nodePhaseObserver) NeedLeaderElection() bool { return true }

func (o *nodePhaseObserver) Start(ctx context.Context) error {
	interval := o.interval
	if interval <= 0 {
		interval = observerTickInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := o.scan(ctx); err != nil {
			ctrl.Log.V(1).Info("node phase observer scan failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func (o *nodePhaseObserver) scan(ctx context.Context) error {
	var nodes rlarkv1alpha1.NodeList
	if err := o.client.List(ctx, &nodes); err != nil {
		return err
	}
	counts := map[string]int{}
	for i := range nodes.Items {
		phase := string(nodes.Items[i].Status.Phase)
		if phase == "" {
			// An empty Status.Phase means the controller has not yet classified
			// the node — we do not invent a label value for it so stale gauges
			// do not accumulate spurious phase buckets.
			continue
		}
		counts[phase]++
	}
	if o.known == nil {
		o.known = map[string]struct{}{}
	}
	// Reset the gauge to zero for any previously-seen phase that no longer
	// appears in this tick's counts. Without this, a phase whose last Node
	// transitioned away would keep its stale count forever.
	for phase := range o.known {
		if _, stillPresent := counts[phase]; !stillPresent {
			o.metrics.SetNodeOnlineCount(phase, 0)
		}
	}
	for phase, n := range counts {
		o.metrics.SetNodeOnlineCount(phase, n)
		o.known[phase] = struct{}{}
	}
	return nil
}

// archiveBacklogObserver counts terminal-but-not-yet-archived objects across
// every resource kind that the archive controller handles and publishes the
// global total as a single gauge. We deliberately do not partition by resource
// kind — operator alerting cares about "something is stuck in the archive
// queue" rather than "Job has more backlog than Workflow".
//
// List targets are hard-coded rather than derived from archive.DefaultRegistry
// generically because the ArchivableResource interface exposes NewObject() but
// not NewList(), and we want to avoid reflecting into list constructors on a
// hot path. When a new archived resource is registered, add its List type to
// archivedResourceLists below.
type archiveBacklogObserver struct {
	client   client.Client
	metrics  *controller.Metrics
	interval time.Duration
	ttl      time.Duration
}

func (o *archiveBacklogObserver) NeedLeaderElection() bool { return true }

func (o *archiveBacklogObserver) Start(ctx context.Context) error {
	interval := o.interval
	if interval <= 0 {
		interval = observerTickInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := o.scan(ctx); err != nil {
			ctrl.Log.V(1).Info("archive backlog observer scan failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// archivedResourceLists pairs every resource kind the archive controller
// handles with a typed List pointer and a predicate that classifies a single
// item. Extend this slice when a new ArchivableResource is registered.
var archivedResourceLists = []struct {
	list    client.ObjectList
	isTerm  func(client.Object) bool
	endTime func(client.Object) *time.Time
}{
	{list: &rlarkv1alpha1.JobList{}, isTerm: (&archive.JobResource{}).IsTerminal, endTime: (&archive.JobResource{}).GetEndTime},
	{list: &rlarkv1alpha1.WorkflowList{}, isTerm: (&archive.WorkflowResource{}).IsTerminal, endTime: (&archive.WorkflowResource{}).GetEndTime},
}

func (o *archiveBacklogObserver) scan(ctx context.Context) error {
	ttl := o.ttl
	if ttl <= 0 {
		ttl = archive.DefaultArchiveTTL
	}
	now := time.Now()
	var total int
	for _, entry := range archivedResourceLists {
		if err := o.client.List(ctx, entry.list); err != nil {
			return err
		}
		// controller-runtime's typed lists all satisfy the pattern of having
		// an Items []client.Object-like field.
		items := extractListItems(entry.list)
		for _, obj := range items {
			if !entry.isTerm(obj) {
				continue
			}
			origin := entry.endTime(obj)
			if origin == nil {
				// No recorded end time — conservatively treat as "not yet ready
				// to archive" so we do not undercount backlogs of fresh terminal
				// objects whose archive controller has not yet observed a TTL tick.
				origin = &now
			}
			if now.Sub(*origin) < ttl {
				total++
			}
		}
	}
	o.metrics.SetArchiveBacklogCount(total)
	return nil
}

// extractListItems walks the Items field of a controller-runtime typed list
// via reflection. The typed lists used above all have Items []T where T is a
// value type (e.g. []Job, []Workflow), so we take the address of each slice
// element — it is *Job / *Workflow that satisfies client.Object, not the
// value. Returns an empty slice (never nil) when reflection fails.
func extractListItems(list client.ObjectList) []client.Object {
	v := reflect.ValueOf(list)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil
	}
	f := v.FieldByName("Items")
	if !f.IsValid() || f.Kind() != reflect.Slice {
		return nil
	}
	var out []client.Object
	for i := 0; i < f.Len(); i++ {
		// Take the address of each slice element — the value itself (e.g. Job)
		// doesn't satisfy client.Object; the pointer does.
		elem := f.Index(i).Addr().Interface()
		obj, ok := elem.(client.Object)
		if !ok {
			continue
		}
		out = append(out, obj)
	}
	return out
}

// runProviderHealthLoop runs one periodic Provider health probe until ctx is
// canceled. probe is a closure the caller supplies — e.g. wrappedBackend.HealthProbe — so this helper is not coupled to any particular Provider type.
// Each probe is bounded to 2s; cadence is 30s to align with the other periodic
// observers in this package. On start-up an immediate probe avoids having a
// stale zero-valued gauge for the first tick interval.
func runProviderHealthLoop(
	ctx context.Context,
	metrics *controller.Metrics,
	probe func(context.Context) bool,
	provider string,
) {
	const healthTimeout = 2 * time.Second
	const cadence = 30 * time.Second
	// Initial probe immediately — gauge should be populated before any
	// reconcile-driven reads can occur.
	probeCtx, probeCancel := context.WithTimeout(ctx, healthTimeout)
	metrics.SetProviderHealth(provider, probe(probeCtx))
	probeCancel()
	t := time.NewTicker(cadence)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pCtx, pCancel := context.WithTimeout(ctx, healthTimeout)
			metrics.SetProviderHealth(provider, probe(pCtx))
			pCancel()
		}
	}
}

// providerHealthRunnable wraps runProviderHealthLoop as a manager.Runnable so
// its lifecycle (start, stop) is managed by the controller-runtime manager.
// A raw goroutine started in New() would either leak or get canceled when
// the constructor returns.
type providerHealthRunnable struct {
	probe    func(context.Context) bool
	metrics  *controller.Metrics
	provider string
}

func (p *providerHealthRunnable) NeedLeaderElection() bool { return true }

func (p *providerHealthRunnable) Start(ctx context.Context) error {
	runProviderHealthLoop(ctx, p.metrics, p.probe, p.provider)
	return nil
}
