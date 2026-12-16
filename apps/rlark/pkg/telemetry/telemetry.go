// Package telemetry provides a thin OpenTelemetry tracing bootstrap layer that
// wires a TracerProvider to the process-wide otel.Tracer using the OTel
// standard environment variables.
//
// Tracing is OFF by default so a bare RLark deployment contacts no external
// vendor. Enable it by exporting OTEL_EXPORTER_OTLP_ENDPOINT (OTLP gRPC) or
// by calling Init with an explicit endpoint. All other OTEL_* variables
// (OTEL_SERVICE_NAME, OTEL_EXPORTER_OTLP_HEADERS, OTEL_TRACES_SAMPLER,
// OTEL_PROPAGATORS, ...) are honoured through the OTel SDK.
//
// Callers import this package only through pkg/log's public helpers: they
// never touch otel.TracerProvider or sdktrace directly.
package telemetry

import (
	"context"
	"fmt"
	"os"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
)

const (
	// envEndpoint is the OTel-standard env var. RLark does not introduce a
	// parallel knob; operators already familiar with Grafana Tempo / Jaeger /
	// OTel Collector use the same variable they use elsewhere.
	envEndpoint = "OTEL_EXPORTER_OTLP_ENDPOINT"
)

// ShutdownFunc flushes pending spans and releases the TracerProvider. The
// context bounds the flush so a slow collector cannot delay process exit
// indefinitely.
type ShutdownFunc func(ctx context.Context) error

func noopShutdown(context.Context) error { return nil }

// Init configures a TracerProvider backed by an OTLP gRPC exporter and
// registers W3C TraceContext propagation. When no OTLP endpoint is declared
// in OTEL_EXPORTER_OTLP_ENDPOINT Init is a no-op and returns the no-op
// shutdown; the process uses OTel's default no-op TracerProvider which
// records nothing but still allows Span calls in callers that want to attach
// attributes.
//
// serviceName sets the service.name resource attribute when OTEL_SERVICE_NAME
// is unset (the OTel SDK treats that env var as the canonical source). It is
// a best-effort helper so each binary in RLark (server, gateway,
// controller-manager, agent) shows up as a distinct service in the trace UI.
func Init(ctx context.Context, serviceName string) (ShutdownFunc, error) {
	endpoint := os.Getenv(envEndpoint)
	if endpoint == "" {
		return noopShutdown, nil
	}

	exporter, err := otlptrace.New(ctx,
		otlptracegrpc.NewClient(otlptracegrpc.WithEndpoint(endpoint)),
	)
	if err != nil {
		return nil, fmt.Errorf("create OTLP gRPC trace exporter (endpoint=%s): %w", endpoint, err)
	}

	res, err := buildResource(serviceName)
	if err != nil {
		return nil, fmt.Errorf("build telemetry resource: %w", err)
	}

	provider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(res),
	)

	// Global singletons — the rest of RLark calls otel.Tracer("rlark") and
	// otel.GetTextMapPropagator() without depending on this package directly.
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	return provider.Shutdown, nil
}

// buildResource assembles the service-level attributes. It merges in this order:
//
//  1. NewWithAttributes(semconv.SchemaURL, ...) supplies RLark's defaults — the
//     explicit serviceName acts as a fallback when OTEL_SERVICE_NAME is unset.
//  2. resource.Environment() picks up OTEL_RESOURCE_ATTRIBUTES, OTEL_SERVICE_NAME,
//     OTEL_SERVICE_VERSION so operators can enrich telemetry without touching
//     RLark source. It carries an empty SchemaURL so it cannot conflict.
//
// Merge(a, b) gives b priority. We put RLark defaults first (a) so that
// environment-provided attributes (b) override them, while SchemaURL comes
// from a (1.26.0) because Environment carries an empty one. This deliberately
// avoids resource.Default(), which was used in an earlier revision but carries
// a SchemaURL from the SDK's bundled semconv (currently 1.45.0) that conflicts
// with the 1.26.0 attributes RLark emits. Using Default() also stamped
// service.name to unknown_service:<binary> via its defaultServiceNameDetector,
// which we do not want.
func buildResource(serviceName string) (*resource.Resource, error) {
	attrs := []attribute.KeyValue{}
	if serviceName != "" {
		attrs = append(attrs, semconv.ServiceName(serviceName))
	}
	// a: RLark defaults + semconv SchemaURL(1.26.0)
	// b: env-loaded attrs with empty SchemaURL → env wins, our SchemaURL survives
	return resource.Merge(
		resource.NewWithAttributes(semconv.SchemaURL, attrs...),
		resource.Environment(),
	)
}

// Tracer returns the process-wide "rlark" tracer. Repeated calls return the
// same tracer; the underlying TracerProvider decides whether work actually
// happens, so callers never need to branch on the enabled flag.
func Tracer() trace.Tracer { return otel.Tracer("rlark") }
