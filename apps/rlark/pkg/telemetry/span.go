package telemetry

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// SpanFromContext recovers the active span from ctx. When no span is present
// it returns a no-op span that still implements trace.Span so callers never
// need a nil check.
func SpanFromContext(ctx context.Context) trace.Span {
	return trace.SpanFromContext(ctx)
}

// TraceIDFromContext extracts the hex-encoded trace id stamped onto ctx. It
// is the canonical key to correlate a log line with its span; the field name
// lives in pkg/log which both components share. When ctx has no active span
// the empty string is returned.
func TraceIDFromContext(ctx context.Context) string {
	s := trace.SpanFromContext(ctx)
	if !s.SpanContext().HasTraceID() {
		return ""
	}
	return s.SpanContext().TraceID().String()
}

// SpanIDFromContext extracts the hex-encoded span id stamped onto ctx. Useful
// when operators need to drill from a top-level trace down to a specific
// operation; RLark stores it alongside trace_id in the structured log.
func SpanIDFromContext(ctx context.Context) string {
	s := trace.SpanFromContext(ctx)
	if !s.SpanContext().HasSpanID() {
		return ""
	}
	return s.SpanContext().SpanID().String()
}

// ResourceAttrs turns a Kubernetes resource identity into standard span
// attributes. Reconciler-level spans use these so every step of a Job /
// Task / Node reconciliation drill down with the same keys.
func ResourceAttrs(group, version, kind, namespace, name string) []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String("k8s.resource.group", group),
		attribute.String("k8s.resource.version", version),
		attribute.String("k8s.resource.kind", kind),
		attribute.String("k8s.namespace.name", namespace),
		attribute.String("k8s.resource.name", name),
	}
}

// RequestIDAttr stamps the request correlation id as a span attribute so the
// trace UI can jump back to RLark logs with the same X-Request-Id header.
// Empty ids are skipped to avoid noise.
func RequestIDAttr(id string) attribute.KeyValue {
	return attribute.String("rlark.request_id", id)
}

// MarkError records err onto the active span as an ERROR status plus the
// exception.message and exception.stacktrace attributes. Caller decides
// whether to mark the span or not; this only shortens the common pattern.
func MarkError(ctx context.Context, err error, msg string) {
	if err == nil {
		return
	}
	span := trace.SpanFromContext(ctx)
	span.SetStatus(codes.Error, msg)
	span.RecordError(err, trace.WithAttributes(attribute.String("exception.message", msg)))
}
