package controller

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	sharedreconcile "github.com/rlinf/rlark/apps/rlark/pkg/reconcile"
	"github.com/rlinf/rlark/apps/rlark/pkg/telemetry"
)

// Observation is the observed-state payload carried by a control-plane Result.
//
// It is empty because a control-plane state machine edits the typed Status of
// the object it already holds, instead of reporting an observation gathered
// from somewhere else. The data-plane Host, which does report such an
// observation, instantiates the same shared Result with a real payload type.
type Observation = struct{}

// Result is the control-plane instantiation of the shared reconcile result, so
// that the control plane and the data plane classify a pass against one set of
// Outcome and RetryClass values rather than two parallel vocabularies.
type Result = sharedreconcile.Result[Observation]

// Reason codes attached to a classified pass by the shell itself. They are a
// closed set: the shell never derives a reason from an error string or an
// object name, because these values are used as a metric label.
const (
	// ReasonSynced is the steady state: the pass finished and the next one
	// should be driven by a watch event.
	ReasonSynced = "Synced"
	// ReasonObjectGone means the object disappeared between the event and the
	// Get. There is nothing left to reconcile and nothing to report.
	ReasonObjectGone = "ObjectGone"
	// ReasonTerminal means the state machine declared the object finished and
	// declined to look at it.
	ReasonTerminal = "Terminal"
	// ReasonChildCleanupInProgress means the pass asked to come back because a
	// child it had stopped is not gone yet.
	ReasonChildCleanupInProgress = "ChildCleanupInProgress"
	// ReasonReconcileFailed is the catch-all for a state machine error.
	ReasonReconcileFailed = "ReconcileFailed"
	// ReasonStatusWriteFailed means the decision was made but could not be
	// persisted.
	ReasonStatusWriteFailed = "StatusWriteFailed"
	// ReasonStatusWriteConflict distinguishes the expected, benign case of
	// another writer having won a race from a genuine write failure.
	ReasonStatusWriteConflict = "StatusWriteConflict"
)

// Provider 指标 label 闭集。新增 Provider 必须同步扩这三个集合否则 label cardinality 会漂。
//
// provider — 每个实现一个稳定值，进程内同时只会有其中一部分（不会全显）。
// operation — 对应每个 Provider 接口的方法名，全小写。
// result — 二元闭集；reason 在 success 时固定填 ResultSuccess，error 时从下列选。
const (
	// Provider 名称
	ProviderPersistencePostgres     = "persistence_pg"
	ProviderPersistenceSecret       = "persistence_secret"
	ProviderDistributionEngine      = "distribution"
	ProviderInventoryStoreConfigMap = "inventory_store_configmap"

	// Operation
	OpSave          = "save"
	OpLoad          = "load"
	OpList          = "list"
	OpDelete        = "delete"
	OpReconcile     = "reconcile"
	OpInventoryLoad = "inventory_load"
	OpInventorySave = "inventory_save"

	// Result（二元闭集）
	ResultSuccess = "success"
	ResultError   = "error"

	// Reason（统一闭集，不同 Provider 各有子集）
	ReasonBackendUnavailable    = "backend_unavailable"
	ReasonBackendTimeout        = "timeout"
	ReasonBackendDecode         = "decode_failed"
	ReasonBackendWrite          = "write_failed"
	ReasonDuplicateKey          = "duplicate_key"
	ReasonDistInvalidDefinition = "invalid_definition"
	ReasonDistDiscoveryFailed   = "discovery_failed"
	ReasonDistApplyFailed       = "apply_failed"
	ReasonDistPruneFailed       = "prune_failed"
	ReasonDistStoreError        = "store_error"
	ReasonDistTargetsResolution = "targets_resolution_failed"
)

// Reconciler reconciles resources.
type Reconciler interface {
	Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error
	Status() client.StatusWriter
	ReconcileStateMachine(ctx context.Context, obj client.Object) (bool, error)
	IsTerminal(obj client.Object) bool
}

// ObservedGenerationRecorder is implemented by a Reconciler whose resource
// carries Status.ObservedGeneration.
//
// The field is advanced by the shell rather than by each state machine, because
// its contract is "the Spec at this generation has been fully processed". Only
// the shell knows whether the pass actually completed: a state machine that
// returns an error, or that asks to come back for child cleanup, has not
// finished with the current Spec and must not claim it has. Returning true
// means the object was modified and needs to be persisted.
type ObservedGenerationRecorder interface {
	SetObservedGeneration(obj client.Object, generation int64) bool
}

// ErrRequeueAfterChildCleanup asks the generic reconciler to retry after a
// child resource has had time to finish stopping or deletion.
//
// It stays a sentinel error, rather than becoming a Result value, because it is
// returned from deep inside the Job and Workflow state machines, where the
// intermediate frames only forward errors. The shell is responsible for turning
// it back into an explicit classification.
var ErrRequeueAfterChildCleanup = errors.New("requeue after child cleanup")

const ChildCleanupRequeue = time.Second

// Shell is the single entry point every control-plane controller funnels its
// reconcile pass through. It owns the three concerns that were previously
// duplicated (or simply missing) per controller: turning a retry class into a
// concrete jittered interval, recording the pass, and emitting events.
//
// The zero value is usable and silent: no metrics, no events, platform default
// intervals without jitter. Production wiring goes through NewShell so that
// jitter is always on.
type Shell struct {
	Backoff  sharedreconcile.Backoff
	Metrics  *Metrics
	Recorder record.EventRecorder
}

// NewShell returns a Shell with the platform default backoff, including jitter.
func NewShell(metrics *Metrics, recorder record.EventRecorder) Shell {
	return Shell{
		Backoff:  sharedreconcile.DefaultBackoff(),
		Metrics:  metrics,
		Recorder: recorder,
	}
}

// Run executes one reconcile pass and translates its classification into a
// controller-runtime result. Every call opens an OTel span so the reconcile
// phase is visible in traces whether the pass came directly from a Reconciler
// or through RunStateMachine's state-machine wrapper.
//
// # Span 语义
//
// Span 名固定为 `reconcile/<resourceKind>`（如 reconcile/job、reconcile/node、
// reconcile/job-sync）。resourceKind 是 controller 壳子的标签，不同于 CRD
// 的 Kind——后者在 resourceSpanAttrs 里单独上报，resourceKind 让 trace UI
// 可以按"哪个 controller 发起"过滤，而不是按 CRD Kind 过滤。
//
// Attrs 仅携带 caller 传入的闭集字段，不把 pass() 返回的 Result、err
// 或对象名塞到 attrs 里（那些是高基数字段，会炸 trace 后端索引）。错误
// 统一通过 telemetry.MarkError 走 status + exception.* 规范字段。
//
// # 错误处理与 span status
//
// pass() 返回 err → span 标记 ERROR，exception.message 里带 reason code
// （不是原始 err 字符串），reason code 是闭集 label 不会高基数。
// pass() 返回 nil err → span 保持默认 UNSET 状态（OTel 语义）。
//
// ErrRequeueAfterChildCleanup 是 pass 内部的正常语义分支（不是 error），
// 所以 pass 会吃掉它，返回 Result{OutcomeCleanupInProgress} + nil err，
// 这里不会 MarkError。
//
// # 与 controller-runtime 的关系
//
// err 原样返回给 controller-runtime workqueue，让 workqueue 自己的指数
// 退避生效——我们只是顺便把错误记进 trace，不影响 controller-runtime
// 对下次 reconcile 的调度节奏。Result.Reason 只写 metrics label 和 span
// 的 MarkError message，不改变对 workqueue 的行为。
func (s Shell) Run(
	ctx context.Context,
	resourceKind string,
	pass func(ctx context.Context) (Result, error),
) (ctrl.Result, error) {
	spanCtx, span := openReconcileSpan(ctx, resourceKind,
		// Run 版本拿不到完整的 namespaced name，所以 attrs 只带 kind；
		// 具体 identity 由 RunStateMachine 路径上的 resourceSpanAttrs 补齐。
		// 两条路径用同一个 openReconcileSpan 辅助函数，保证 attrs 顺序和
		// 命名不漂移。
		attribute.String("k8s.resource.kind", resourceKind),
	)
	defer span.End()

	started := time.Now()
	// pass 内部所有 Get / Status() / ReconcileStateMachine 都用 spanCtx，
	// 这样如果将来某步想再开子 span，就自然挂在 reconcile span 下面。
	result, err := pass(spanCtx)
	if err != nil {
		// 只把 reason code（闭集）写进 exception.message，把原始 err 交给
		// span.RecordError 走 exception.stacktrace 字段——这样 trace UI 里
		// 既有稳定 label 又能点进去看完整堆栈。
		telemetry.MarkError(spanCtx, err, fmt.Sprintf("reconcile pass failed: reason=%s", result.Reason))
	}
	s.Metrics.observe(resourceKind, result, err, time.Since(started))
	if err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: s.Backoff.Interval(result.Retry)}, nil
}

// RunStateMachine runs a Get / state-machine / status-write pass. Unlike Run,
// it knows the full namespace/name identity, so the span carries richer
// resource attributes that match the structured-log field vocabulary.
//
// # Span 与日志的字段联动
//
// 在开 span 之前先把 controller / resource / name / namespace 打进 logger
// （resourceFields），这样 runStateMachinePass 内部打的每一条 log 都自带
// 这些字段。openReconcileSpan 额外注入 trace_id / span_id 到 logger，
// 于是日志同时具备 identity 三元组和 OTel 关联锚点——grep 一条 log 就能
// 在 trace UI 里精确反查到这次 reconcile 的完整 span 树。
//
// resourceSpanAttrs 产出的 k8s.resource.kind / group / version / namespace /
// name / rlark.controller 六个 attr 与 resourceFields 产出的 log 字段
// 命名体系平行（k8s.namespace.name ≈ namespace，rlark.controller ≈ controller），
// 方便 Grafana Trace-to-Logs 插件用同一个字段名双向跳转。
//
// # 错误分支（全在 runStateMachinePass 内部消化）
//
//   - Get 404 → pass 返回 Result{Reason: ObjectGone} + nil err → span UNSET，
//     这是正常的 "对象在 watch 和 reconcile 之间消失了" 分支。
//   - Get 其他错 / ReconcileStateMachine 非哨兵错 → pass 返回 err → 这里
//     MarkError。
//   - ReconcileStateMachine 返回 ErrRequeueAfterChildCleanup → pass 吃掉
//     哨兵，返回 Result{OutcomeCleanupInProgress} + nil err → span UNSET，
//     调度节奏由 Backoff.Interval(ChildCleanupRequeue) 控制。
//   - IsTerminal → pass 直接返回 Result{Reason: Terminal} + nil err → span
//     UNSET。terminal 是稳态，不是 error。
//   - Status.Patch Conflict → pass 返回 err（Conflict 作为 err 往上冒）→
//     这里 MarkError，带 reason=StatusWriteConflict。
//
// 只有 pass 真正返回 err 的分支才会 MarkError；所有正常语义分支都保持
// span UNSET——OTel 的 span status 只用来表达"是否真的失败"，不用来表达
// "requeue" / "cleanup" 之类的业务状态。
func (s Shell) RunStateMachine(
	ctx context.Context,
	req ctrl.Request,
	obj client.Object,
	resourceKind string,
	r Reconciler,
) (ctrl.Result, error) {
	// 先给 logger 注入 identity 三元组，再开 span。顺序不能反：
	// runStateMachinePass 里的 r.Get 出错时需要用这个 logger 打 log，
	// 而 Get 之后的 ReconcileStateMachine 需要用 spanCtx 里的 span。
	logger := log.FromContext(ctx).WithValues(resourceFields(resourceKind, obj, req)...)
	ctx = log.WithLogger(ctx, logger)

	// resourceSpanAttrs 产出完整的 k8s identity attrs，Run 版本拿不到所以
	// 只能传 kind；这里两个辅助函数共享 attrs 字段命名，保证 trace UI
	// 用同一组 key。
	spanCtx, span := openReconcileSpan(ctx, resourceKind, resourceSpanAttrs(resourceKind, obj, req)...)
	defer span.End()

	started := time.Now()
	// runStateMachinePass 把 state-machine 的全部分支（Get 404、IsTerminal、
	// ErrRequeueAfterChildCleanup、patch conflict 等）都归约成 Result + err，
	// 让这里只关心两件事：是否 MarkError、是否 observe metrics。
	result, err := s.runStateMachinePass(spanCtx, req, obj, resourceKind, r)
	if err != nil {
		telemetry.MarkError(spanCtx, err, fmt.Sprintf("state machine failed: reason=%s", result.Reason))
	}
	s.Metrics.observe(resourceKind, result, err, time.Since(started))
	if err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: s.Backoff.Interval(result.Retry)}, nil
}

// runStateMachinePass is the inner state-machine logic extracted from the old
// RunStateMachine body. It reads ctx (already wrapped with logger + span) and
// returns the classified Result + error.
func (s Shell) runStateMachinePass(
	ctx context.Context,
	req ctrl.Request,
	obj client.Object,
	resourceKind string,
	r Reconciler,
) (Result, error) {
	logger := log.FromContext(ctx)

	if err := r.Get(ctx, req.NamespacedName, obj); err != nil {
		if apierrors.IsNotFound(err) {
			return Result{
				Outcome: sharedreconcile.OutcomeDropped,
				Reason:  ReasonObjectGone,
				Retry:   sharedreconcile.RetryDirective{Class: sharedreconcile.RetryNone},
			}, nil
		}
		return Result{Reason: ReasonReconcileFailed}, err
	}

	if r.IsTerminal(obj) {
		return Result{
			Outcome: sharedreconcile.OutcomeSucceeded,
			Reason:  ReasonTerminal,
			Retry:   sharedreconcile.RetryDirective{Class: sharedreconcile.RetryNone},
		}, nil
	}

	// Snapshot before the state machine edits the object in place, so the
	// status write can be a patch of exactly what this pass changed rather
	// than a full-object update that would clobber fields owned by other
	// writers.
	before := obj.DeepCopyObject().(client.Object)

	// Observe workload phase transition and terminal result BEFORE the state
	// machine mutates the object in place. We capture the before-phase now
	// so the comparison after ReconcileStateMachine can be exact.
	beforePhase := phaseOf(before)

	changed, err := r.ReconcileStateMachine(ctx, obj)
	afterPhase := phaseOf(obj)
	if beforePhase != afterPhase {
		// Calculate elapsed BEFORE writing the new timestamp so we read the
		// OLD value from the snapshot. Writing to before would also clobber
		// the Patch base, hiding the timestamp update from the API server.
		var elapsed time.Duration
		if last := statusLastChangeTime(before); last != nil && !last.Time.IsZero() {
			elapsed = time.Since(last.Time)
		} else if !obj.GetCreationTimestamp().Time.IsZero() {
			elapsed = time.Since(obj.GetCreationTimestamp().Time)
		}
		now := metav1.Now()
		setStatusLastChangeTime(obj, now)
		changed = true
		// Emit phase-duration / terminal-result metrics only when the Metrics
		// collector is wired up; the timestamp write itself never depends on it.
		if s.Metrics != nil {
			s.Metrics.ObservePhaseDuration(resourceKind, beforePhase, afterPhase, elapsed)
			if isTerminalPhase(resourceKind, afterPhase) && !isTerminalPhase(resourceKind, beforePhase) {
				s.Metrics.ObserveTerminalResult(resourceKind, afterPhase)
			}
		}
	}
	awaitingCleanup := errors.Is(err, ErrRequeueAfterChildCleanup)
	if err != nil && !awaitingCleanup {
		logger.Error(err, "reconcile failed")
		s.Warnf(obj, ReasonReconcileFailed, "Reconcile failed: %v", err)
		return Result{Reason: ReasonReconcileFailed}, err
	}

	if !awaitingCleanup {
		if recorder, ok := r.(ObservedGenerationRecorder); ok {
			if recorder.SetObservedGeneration(obj, obj.GetGeneration()) {
				changed = true
			}
		}
	}

	if changed {
		if writeErr := r.Status().Patch(ctx, obj, client.MergeFrom(before)); writeErr != nil {
			if apierrors.IsConflict(writeErr) {
				logger.V(1).Info("status patch conflict", "error", writeErr)
				return Result{Reason: ReasonStatusWriteConflict}, writeErr
			}
			s.Warnf(obj, ReasonStatusWriteFailed, "Status write failed: %v", writeErr)
			return Result{Reason: ReasonStatusWriteFailed}, writeErr
		}
	}

	if awaitingCleanup {
		return Result{
			Outcome: sharedreconcile.OutcomeCleanupInProgress,
			Reason:  ReasonChildCleanupInProgress,
			Retry: sharedreconcile.RetryDirective{
				Class: sharedreconcile.RetryInProgress,
				After: ChildCleanupRequeue,
			},
		}, nil
	}

	return Result{
		Outcome: sharedreconcile.OutcomeSucceeded,
		Reason:  ReasonSynced,
		Retry:   sharedreconcile.RetryDirective{Class: sharedreconcile.RetryOnChange},
	}, nil
}

// resourceFields returns the canonical identity fields for one reconcile pass:
// the controller name, the resource kind, and the namespaced object name.
// Namespace is omitted for cluster-scoped objects instead of being logged empty.
func resourceFields(controller string, obj client.Object, req ctrl.Request) []any {
	fields := []any{
		log.FieldController, controller,
		log.FieldResource, kindOf(obj),
		log.FieldName, req.Name,
	}
	if req.Namespace != "" {
		fields = append(fields, log.FieldNamespace, req.Namespace)
	}
	return fields
}

// openReconcileSpan 是 Run / RunStateMachine 共用的 span 打开入口。
//
// # 为什么不把 tracer.Start 直接写在两个 Run 里
//
//  1. 统一 span 名前缀 `"reconcile/"` —— 这样 trace UI 里所有 reconcile
//     相关的 span 自然聚到一个目录下，不被别的 span（如 HTTP、Provider 调用）打散。
//  2. 统一 logger 注入顺序 —— 先 tracer.Start 再 log.WithTracing，保证
//     trace_id / span_id 一定是从 spanCtx 里取到的，不存在"先有 logger 后
//     有 span"的时序空窗。
//  3. 返回值里 spanCtx 是已经经过 log.WithTracing 的，所以 caller 拿到
//     之后直接把它传给 pass / runStateMachinePass 即可，后者内部打的 log
//     自动带 trace_id / span_id，不需要 caller 再手动 WithValues 一次。
//
// # attrs 参数设计
//
// attrs 由 caller 决定，不在这里硬编码。Run 版本拿不到对象名和 namespace，
// 只能传 kind；RunStateMachine 版本有完整 resource identity，所以传
// resourceSpanAttrs 的完整集合。如果这里硬编码了 identity 字段，Run 路径
// 就会产生一堆空值 attr（`k8s.resource.name=""`），对 trace UI 毫无意义。
//
// 当 attrs 为空（理论上不会，但防御性）时只设置 span name 和默认 kind。
// 不额外 SetAttributes(nil) 是因为 OTel SDK 对 nil attrs 的处理实现相关，
// 直接跳过最干净。
func openReconcileSpan(ctx context.Context, resourceKind string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	tracer := telemetry.Tracer()
	spanCtx, span := tracer.Start(ctx, "reconcile/"+resourceKind)
	if len(attrs) > 0 {
		span.SetAttributes(attrs...)
	}
	// 把 spanCtx 里的 trace_id / span_id 注入 logger，这样 downstream 任何
	// 只依赖 FromContext(ctx) 的代码都能自动获得 trace 关联锚点。
	// 注意 log.WithTracing 内部会判断当前 span 是否有有效 TraceID，
	// tracing disabled 时是 no-op。
	return log.WithTracing(spanCtx), span
}

// resourceSpanAttrs 把一次 reconcile 涉及的对象 identity 翻译成 OTel span
// attributes。六个字段全是稳定、低基数的闭集：
//
// | attr key                | 值来源                                  | 说明                                             |
// | ----------------------- | --------------------------------------- | ------------------------------------------------ |
// | k8s.resource.kind       | obj.GetObjectKind().GVK.Kind 或 reflect  | CRD Kind（如 "Job"、"Node"）。fallback 到 Go type |
// | k8s.resource.name       | req.Name                                | 对象名。高基数但 OTel 允许 —— 它是 trace drill 的主键 |
// | k8s.resource.version    | obj.GetObjectKind().GVK.Version         | "v1alpha1" / "v1"                                |
// | k8s.resource.group      | obj.GetObjectKind().GVK.Group           | "rlinf.io"，为空时省略（legacy 核心类型）          |
// | k8s.namespace.name      | req.Namespace                           | 集群级对象为空，省略                              |
// | rlark.controller        | resourceKind                            | shell 的 controller 标签（如 "job"、"node-sync"），区别于 CRD Kind |
//
// attr key 的命名刻意对齐 Kubernetes OTel semantic conventions 提案（
// https://github.com/open-telemetry/semantic-conventions/blob/main/docs/kubernetes/），
// 这样将来升级 semconv version 时不需要改源码，只需替换 import path。
// rlark.controller 是 RLark 自有的维度，放在 `rlark.*` 私有 namespace 下，
// 避免和 semconv 的 `k8s.*` 顶层维度混淆。
//
// Cluster-scoped resource（如 Node、Domain）的 req.Namespace 为空，我们
// 不把空字符串塞进 attr 里——grep `k8s.namespace.name=""` 是 trace UI 的噪声。
func resourceSpanAttrs(resourceKind string, obj client.Object, req ctrl.Request) []attribute.KeyValue {
	gvk := obj.GetObjectKind().GroupVersionKind()
	attrs := []attribute.KeyValue{
		attribute.String("k8s.resource.kind", firstNonEmpty(gvk.Kind, kindOf(obj))),
		attribute.String("k8s.resource.name", req.Name),
		attribute.String("k8s.resource.version", gvk.Version),
	}
	if group := gvk.Group; group != "" {
		attrs = append(attrs, attribute.String("k8s.resource.group", group))
	}
	if req.Namespace != "" {
		attrs = append(attrs, attribute.String("k8s.namespace.name", req.Namespace))
	}
	// resourceKind 是 controller-local label ("job", "cluster", ...)
	// parallel to the controller field the log already emits. It lets the
	// trace UI filter by the controller the span came from, independent of
	// the concrete CRD kind.
	attrs = append(attrs, attribute.String("rlark.controller", resourceKind))
	return attrs
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// kindOf reports the canonical Kubernetes kind of obj. The typed object usually
// has no TypeMeta populated, so fall back to the Go type name, which matches the
// CRD kind for the registered RLark types.
func kindOf(obj runtime.Object) string {
	if kind := obj.GetObjectKind().GroupVersionKind().Kind; kind != "" {
		return kind
	}
	t := reflect.TypeOf(obj)
	if t == nil {
		return ""
	}
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t.Name()
}

// Warnf emits a Warning event. It is a no-op without a recorder so that a
// controller under unit test does not need one.
func (s Shell) Warnf(obj runtime.Object, reason, format string, args ...any) {
	s.eventf(obj, corev1.EventTypeWarning, reason, format, args...)
}

// Eventf emits a Normal event.
func (s Shell) Eventf(obj runtime.Object, reason, format string, args ...any) {
	s.eventf(obj, corev1.EventTypeNormal, reason, format, args...)
}

// phaseOf extracts the Status.Phase field from an RLark object using
// reflection. Every RLark CRD exposes Status.Phase as a string (or a
// string-aliased phase type) so this generic helper works uniformly for
// Job, Workflow, Node, Task, Domain, etc.
//
// Returns an empty string when the object has no Status/Phase field —
// callers must tolerate this (e.g. a freshly Get'd object with no phase set).
func phaseOf(obj client.Object) string {
	v := reflect.ValueOf(obj)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return ""
	}
	statusField := v.FieldByName("Status")
	if !statusField.IsValid() {
		return ""
	}
	if statusField.Kind() == reflect.Pointer {
		statusField = statusField.Elem()
	}
	if statusField.Kind() != reflect.Struct {
		return ""
	}
	phaseField := statusField.FieldByName("Phase")
	if !phaseField.IsValid() {
		return ""
	}
	return phaseField.String()
}

// isTerminalPhase reports whether resourceKind + phase together form a
// terminal phase for that resource. The mapping is closed-set so that a
// caller can never accidentally miscount a non-terminal phase as terminal.
//
// Terminal means the object has reached a steady-state end condition it
// cannot naturally recover from on its own:
//   - job: succeeded, failed, stopped
//   - workflow: succeeded, failed, stopped (stopping is a transient intermediate)
//   - node: no terminal — nodes can always return online
//   - all others: false (controllers that do not use RunStateMachine and
//     therefore never reach this check)
func isTerminalPhase(kind, phase string) bool {
	switch kind {
	case "job", "workflow":
		return phase == "Succeeded" || phase == "Failed" || phase == "Stopped"
	}
	return false
}

// setStatusLastChangeTime writes now into the object's Status.LastStatusChangeTime
// field using reflection. The field exists on every RLark CRD Status (Node, Job,
// Workflow — Task is next on the list). If the field is missing or unexported
// this function silently skips; callers must not rely on the write succeeding.
func setStatusLastChangeTime(obj client.Object, now metav1.Time) {
	v := reflect.ValueOf(obj)
	if v.Kind() != reflect.Pointer {
		return
	}
	v = v.Elem()
	statusField := v.FieldByName("Status")
	if !statusField.IsValid() {
		return
	}
	if statusField.Kind() == reflect.Pointer {
		statusField = statusField.Elem()
	}
	if statusField.Kind() != reflect.Struct {
		return
	}
	phaseField := statusField.FieldByName("Phase")
	if !phaseField.IsValid() {
		return
	}
	lastField := statusField.FieldByName("LastStatusChangeTime")
	if !lastField.IsValid() || lastField.Kind() != reflect.Pointer {
		return
	}
	lastField.Set(reflect.ValueOf(&now))
}

// statusLastChangeTime returns the object's Status.LastStatusChangeTime pointer
// via reflection, or nil if the field is absent / nil.
func statusLastChangeTime(obj client.Object) *metav1.Time {
	v := reflect.ValueOf(obj)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil
	}
	statusField := v.FieldByName("Status")
	if !statusField.IsValid() {
		return nil
	}
	if statusField.Kind() == reflect.Pointer {
		statusField = statusField.Elem()
	}
	if statusField.Kind() != reflect.Struct {
		return nil
	}
	lastField := statusField.FieldByName("LastStatusChangeTime")
	if !lastField.IsValid() || lastField.Kind() != reflect.Pointer || lastField.IsNil() {
		return nil
	}
	return lastField.Interface().(*metav1.Time)
}

func (s Shell) eventf(obj runtime.Object, eventType, reason, format string, args ...any) {
	if s.Recorder == nil || obj == nil {
		return
	}
	s.Recorder.Eventf(obj, eventType, reason, format, args...)
}
