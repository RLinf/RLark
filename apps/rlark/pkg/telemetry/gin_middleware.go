package telemetry

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
)

// requestIDGinContextKey mirrors the log package's RequestIDGinContextKey.
// Telemetry must not import pkg/log (it closes a cycle), so the string
// constant lives here byte-identical. The two packages are tied together by
// the shared semantic (gin context carries the request id as a plain string).
const requestIDGinContextKey = "rlark.requestID"

// GinTracing returns a gin middleware that creates an HTTP span for each
// request, stamps the incoming request_id as a span attribute (if any), and
// follows the OpenTelemetry HTTP semantic conventions.
//
// It is deliberately minimal: telemetry owns span creation, attrs, and error
// status, but does not touch the structured logger. Request_id / trace_id /
// span_id injection into the logger happens via pkg/log's
// TracingLogger middleware, which runs immediately after GinTracing in both
// server and gateway.
func GinTracing() gin.HandlerFunc {
	return func(c *gin.Context) {
		tracer := Tracer()
		// Extract incoming W3C TraceContext / Baggage from the request headers
		// so cross-service calls remain linked. otel.GetTextMapPropagator()
		// was configured by Init to honor OTEL_PROPAGATORS; defaults to
		// TraceContext + Baggage. Extraction is a no-op when headers are absent
		// — we start a new root span in that case.
		ctx := otel.GetTextMapPropagator().Extract(c.Request.Context(), propagationHTTPCarrier(c.Request.Header))
		spanCtx, span := tracer.Start(
			ctx,
			httpSpanName(c),
			trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(httpSpanAttrs(c)...),
		)

		// Read the request correlation id from the gin context.
		// RequestIDMiddleware runs before GinTracing in both server and
		// gateway so the value is present here when one was generated or
		// adopted from X-Request-Id.
		if id, ok := c.Get(requestIDGinContextKey); ok {
			if s, isStr := id.(string); isStr && s != "" {
				span.SetAttributes(RequestIDAttr(s))
			}
		}

		req := c.Request.WithContext(spanCtx)
		c.Request = req
		c.Set("otel.span", span)

		start := time.Now()
		c.Next()
		duration := time.Since(start)

		span.SetAttributes(
			semconv.HTTPResponseStatusCode(c.Writer.Status()),
			attribute.Float64("http.server.request.duration", duration.Seconds()),
		)
		if len(c.Errors) > 0 {
			span.SetStatus(codes.Error, c.Errors.ByType(gin.ErrorTypePrivate).String())
		} else if c.Writer.Status() >= 500 {
			span.SetStatus(codes.Error, "")
		}
		span.End()
	}
}

func httpSpanAttrs(c *gin.Context) []attribute.KeyValue {
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	return []attribute.KeyValue{
		semconv.HTTPRequestMethodKey.String(c.Request.Method),
		semconv.URLPath(c.Request.URL.Path),
		sanitizedQueryAttr(c.Request.URL.RawQuery),
		semconv.ServerAddress(c.Request.Host),
		attribute.String("url.scheme", scheme),
		semconv.UserAgentOriginal(c.Request.UserAgent()),
		semconv.ClientAddress(c.ClientIP()),
	}
}

// sensitiveQueryKeys is a lower-cased closed set of query-parameter keys that
// are never recorded in trace attributes, even when they appear on the whitelist.
// These are the common bearer-token / secret / signature parameter families
// that HTTP APIs pass through the query string. Keys are matched case-insensitive.
var sensitiveQueryKeys = map[string]struct{}{
	"token":         {},
	"access_token":  {},
	"accesstoken":   {},
	"bearer":        {},
	"auth":          {},
	"apikey":        {},
	"api_key":       {},
	"secret":        {},
	"client_secret": {},
	"password":      {},
	"passwd":        {},
	"credential":    {},
	"credentials":   {},
	"signature":     {},
	"sig":           {},
	"hmac":          {},
	"sign":          {},
	"x-api-key":     {},
	"x-auth-token":  {},
	"jwt":           {},
	"code":          {}, // OAuth auth code
	"state":         {}, // OAuth CSRF state
	"nonce":         {},
}

// allowedQueryKeys is a lower-cased whitelist of query-parameter keys that
// ARE recorded. Keys not in this set are dropped entirely — they are not
// masked with [REDACTED]; they simply do not appear. This is the safer
// default: unknown query params are treated as potentially sensitive.
//
// To add a new non-sensitive query key, add it here (lower-cased).
var allowedQueryKeys = map[string]struct{}{
	"limit":     {},
	"offset":    {},
	"page":      {},
	"pagesize":  {},
	"page_size": {},
	"sort":      {},
	"order":     {},
	"q":         {},
	"query":     {},
	"filter":    {},
	"namespace": {},
	"name":      {},
	"label":     {},
	"labels":    {},
	"field":     {},
	"fields":    {},
	"status":    {},
	"phase":     {},
	"type":      {},
	"kind":      {},
	"dryrun":    {},
	"dry_run":   {},
	"timeout":   {},
	"wait":      {},
	"watch":     {},
	"resource":  {},
	"version":   {},
	"include":   {},
	"exclude":   {},
	"detail":    {},
	"expand":    {},
	"format":    {},
	"output":    {},
	"pretty":    {},
}

// sanitizedQueryAttr filters RawQuery and returns only the whitelisted,
// non-sensitive keys. Keys not in the whitelist or in the sensitive set
// are silently dropped. The output is sorted by key for deterministic
// trace attribute values.
func sanitizedQueryAttr(raw string) attribute.KeyValue {
	if raw == "" {
		return attribute.String("url.query", "")
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		// Malformed query — record only a sentinel so we know filtering happened.
		return attribute.String("url.query", "[malformed]")
	}
	var kept []string
	for key, vals := range values {
		lk := strings.ToLower(key)
		if _, isSensitive := sensitiveQueryKeys[lk]; isSensitive {
			continue
		}
		if _, isAllowed := allowedQueryKeys[lk]; !isAllowed {
			continue
		}
		for _, v := range vals {
			kept = append(kept, key+"="+url.QueryEscape(v))
		}
	}
	if len(kept) == 0 {
		return attribute.String("url.query", "")
	}
	sort.Strings(kept)
	return attribute.String("url.query", strings.Join(kept, "&"))
}

// httpSpanName prefers the Gin matched route template (e.g.
// "/api/core/v1/certificates/issue") so the trace UI groups by endpoint and
// avoids cardinality blow-up from dynamic ids. Falls back to method + path.
func httpSpanName(c *gin.Context) string {
	if fp := c.FullPath(); fp != "" {
		return c.Request.Method + " " + fp
	}
	return c.Request.Method + " " + c.Request.URL.Path
}

// propagationHTTPCarrier adapts http.Header to the OTel TextMapCarrier
// interface for context extraction/injection. It is a thin bridge that avoids
// pulling in the full OTel contrib instrumentation set for a 2-method adapter.
type propagationHTTPCarrier http.Header

func (h propagationHTTPCarrier) Get(key string) string {
	return http.Header(h).Get(key)
}

func (h propagationHTTPCarrier) Set(key, value string) {
	http.Header(h).Set(key, value)
}

func (h propagationHTTPCarrier) Keys() []string {
	keys := make([]string, 0, len(h))
	for k := range http.Header(h) {
		keys = append(keys, k)
	}
	return keys
}

// InjectTraceContext writes W3C TraceContext and Baggage headers into the
// supplied http.Request's Header so the downstream service receives the
// current span context. Callers pass the ctx carrying the span — typically
// a gin request context or a reconcile pass ctx — and the function does
// nothing when the OTel propagator is unset.
func InjectTraceContext(ctx context.Context, req *http.Request) {
	if req == nil {
		return
	}
	otel.GetTextMapPropagator().Inject(ctx, propagationHTTPCarrier(req.Header))
}
