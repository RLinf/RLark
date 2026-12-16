package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/trace"
)

func TestTracerDefaultIsNoop(t *testing.T) {
	// telemetry.Init is never called in tests, so Tracer() should return
	// the SDK's default no-op tracer. No-op spans still have a valid SpanContext
	// but one that reports !IsValid().
	ctx := context.Background()
	tracer := Tracer()
	_, span := tracer.Start(ctx, "test")
	defer span.End()

	sc := span.SpanContext()
	if sc.IsValid() {
		t.Fatal("default tracer should be no-op but span context is valid")
	}
	if TraceIDFromContext(ctx) != "" {
		t.Fatal("empty context must return empty trace id")
	}
	if SpanIDFromContext(ctx) != "" {
		t.Fatal("empty context must return empty span id")
	}
}

func TestRequestIDAttr(t *testing.T) {
	a := RequestIDAttr("req-123")
	if a.Value.AsString() != "req-123" {
		t.Fatalf("expected req-123, got %v", a.Value)
	}
}

func TestResourceAttrs(t *testing.T) {
	attrs := ResourceAttrs("rlinf.io", "v1alpha1", "Job", "default", "my-job")
	values := map[string]string{}
	for _, a := range attrs {
		values[string(a.Key)] = a.Value.AsString()
	}
	checks := map[string]string{
		"k8s.resource.group":   "rlinf.io",
		"k8s.resource.version": "v1alpha1",
		"k8s.resource.kind":    "Job",
		"k8s.namespace.name":   "default",
		"k8s.resource.name":    "my-job",
	}
	for k, want := range checks {
		if got, ok := values[k]; !ok || got != want {
			t.Errorf("attribute %q: want %q got %q", k, want, got)
		}
	}
}

// TestSpanFromContext_NoSpan verifies SpanFromContext returns a no-op span
// when the context has none. Callers should never need a nil check.
func TestSpanFromContext_NoSpan(t *testing.T) {
	span := SpanFromContext(context.Background())
	if span == nil {
		t.Fatal("SpanFromContext must never return nil")
	}
	if span.SpanContext().IsValid() {
		t.Fatal("span should be no-op")
	}
}

// TestSpanFromContext_WithSpan verifies SpanFromContext recovers a span that
// was previously attached to context via trace.SpanFromContext. We attach
// one manually because the default tracer is no-op and does not create real
// contexts through Start().
func TestSpanFromContext_WithSpan(t *testing.T) {
	// Use trace.NewSpanContext to make a valid but synthetic span context.
	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10},
		SpanID:     trace.SpanID{0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18},
		TraceFlags: trace.FlagsSampled,
		Remote:     true,
	})
	ctx := trace.ContextWithSpanContext(context.Background(), sc)

	if tid := TraceIDFromContext(ctx); tid != "0102030405060708090a0b0c0d0e0f10" {
		t.Fatalf("trace_id: want %s got %s", "0102030405060708090a0b0c0d0e0f10", tid)
	}
	if sid := SpanIDFromContext(ctx); sid != "1112131415161718" {
		t.Fatalf("span_id: want %s got %s", "1112131415161718", sid)
	}
}

func TestInit_NoEndpoint(t *testing.T) {
	ctx := context.Background()
	shutdown, err := Init(ctx, "test-svc")
	if err != nil {
		t.Fatalf("Init without endpoint must succeed: %v", err)
	}
	if shutdown == nil {
		t.Fatal("shutdown function must never be nil")
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown on no-op provider must be error-free: %v", err)
	}
}
