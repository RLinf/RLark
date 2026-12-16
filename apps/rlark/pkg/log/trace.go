package log

import (
	"context"

	"github.com/go-logr/logr"

	"github.com/rlinf/rlark/apps/rlark/pkg/telemetry"
)

// FieldTraceID is the structured-log field name that carries the OTel trace
// id. It mirrors FieldRequestID so operators can jump both ways between log
// lines and traces in their observability UI.
const FieldTraceID = "trace_id"

// FieldSpanID mirrors FieldTraceID for the current span. Together the two
// fields form a stable correlation key even when the trace id alone may not
// uniquely identify the specific reconciliation step.
const FieldSpanID = "span_id"

// WithTracing injects trace_id / span_id / request_id onto the context's
// logger, returning a derived context that propagates those values to every
// downstream call that uses FromContext. If no span is active or no request
// id was stamped, WithTracing is a no-op — callers never need a conditional.
func WithTracing(ctx context.Context) context.Context {
	logger := FromContext(ctx)
	attrs := make([]any, 0, 4)

	if tid := telemetry.TraceIDFromContext(ctx); tid != "" {
		attrs = append(attrs, FieldTraceID, tid)
	}
	if sid := telemetry.SpanIDFromContext(ctx); sid != "" {
		attrs = append(attrs, FieldSpanID, sid)
	}
	if rid := RequestIDFromContext(ctx); rid != "" {
		attrs = append(attrs, FieldRequestID, rid)
	}
	if len(attrs) == 0 {
		return ctx
	}
	return WithLogger(ctx, logger.WithValues(attrs...))
}

// FromContextTracing returns a logr.Logger already stamped with trace_id /
// span_id / request_id from ctx. When no span is active or no request id
// was injected, the returned logger has no extra fields — it is identical
// to FromContext.
func FromContextTracing(ctx context.Context) logr.Logger {
	if tid := telemetry.TraceIDFromContext(ctx); tid != "" {
		return FromContext(ctx).WithValues(
			FieldTraceID, tid,
			FieldSpanID, telemetry.SpanIDFromContext(ctx),
			FieldRequestID, RequestIDFromContext(ctx),
		)
	}
	return FromContext(ctx)
}
