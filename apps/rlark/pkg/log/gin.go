package log

import (
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/rlinf/rlark/apps/rlark/pkg/telemetry"
)

// RequestIDHeader carries the correlation identifier between clients, gateway,
// server and agent logs. A single exported constant lives here so every
// component that propagates request IDs reads and writes the same header.
const RequestIDHeader = "X-Request-Id"

// RequestIDGinContextKey is the gin context key holding the current request
// correlation id. Both log.RequestIDMiddleware and any gateway code that
// recovers the id from a gin.Context must read and write this same key so the
// value propagates through middleware and error handlers.
const RequestIDGinContextKey = "rlark.requestID"

// RequestIDMiddleware adopts an inbound X-Request-Id or generates one, then
// echoes it back so that callers can correlate an error with downstream logs.
// It also stamps the request_id onto the gin context and the Go request
// context in two complementary ways:
//
//  1. via the shared logger — every downstream log.FromContext(ctx) inherits
//     the correlation id automatically.
//  2. as a plain context value — any outbound HTTP client can recover the id
//     via log.RequestIDFromContext(ctx) and echo it in its own headers.
//
// Gateway and server both use this middleware so request ids propagate across
// component boundaries.
func RequestIDMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := strings.TrimSpace(c.GetHeader(RequestIDHeader))
		if id == "" {
			id = uuid.NewString()
		}
		c.Set(RequestIDGinContextKey, id)
		c.Writer.Header().Set(RequestIDHeader, id)

		ctx := c.Request.Context()
		ctx = WithRequestID(ctx, id)
		logger := FromContext(ctx).WithValues(FieldRequestID, id)
		ctx = WithLogger(ctx, logger)
		c.Request = c.Request.WithContext(ctx)

		c.Next()
	}
}

// TracingLogger is a gin middleware that must run AFTER RequestIDMiddleware
// AND AFTER telemetry.GinTracing. It has one job: now that both the request
// correlation id and the active span are on ctx, stamp trace_id / span_id
// onto the request's logger so every downstream log line carries the anchors
// needed to jump between logs and traces.
//
// When no span is present (tracing disabled) or no request id was injected,
// TracingLogger is effectively a no-op — the pre-existing logger stays in
// place.
func TracingLogger() gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		logger := FromContext(ctx)
		attrs := []any{}
		if tid := telemetry.TraceIDFromContext(ctx); tid != "" {
			attrs = append(attrs, FieldTraceID, tid)
			if sid := telemetry.SpanIDFromContext(ctx); sid != "" {
				attrs = append(attrs, FieldSpanID, sid)
			}
		}
		if rid := RequestIDFromContext(ctx); rid != "" {
			// RequestIDMiddleware already added FieldRequestID to the base
			// logger in isolation; we re-add it here only when trace attrs
			// are being appended so we don't accidentally create a duplicate
			// when tracing is disabled.
			if len(attrs) > 0 {
				attrs = append(attrs, FieldRequestID, rid)
				logger = logger.WithValues(attrs...)
				c.Request = c.Request.WithContext(WithLogger(ctx, logger))
			}
		}
		c.Next()
	}
}

// GinLogger is a gin middleware that logs each HTTP request as a structured
// JSON record through the shared logr.Logger. It replaces gin.Logger() so that
// access logs follow the same JSON format and redaction policy as every other
// RLark component.
//
// The middleware records method, matched route path, status, latency in
// milliseconds, client IP, user agent, and a request_id when one was injected
// by RequestIDMiddleware.
func GinLogger() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		duration := time.Since(start)

		logger := GetLogger()
		if id, ok := c.Get(RequestIDGinContextKey); ok {
			if s, isStr := id.(string); isStr && s != "" {
				logger = logger.WithValues(FieldRequestID, s)
			}
		}

		status := c.Writer.Status()
		fields := []any{
			"method", c.Request.Method,
			"path", c.FullPath(),
			"status", status,
			FieldDurationMS, duration.Milliseconds(),
			"client_ip", clientIP(c.Request),
			"user_agent", c.Request.UserAgent(),
		}
		if len(c.Errors) > 0 {
			fields = append(fields, "errors", c.Errors.ByType(gin.ErrorTypePrivate).String())
		}

		if status >= 500 {
			logger.Error(nil, "HTTP request", fields...)
		} else {
			logger.Info("HTTP request", fields...)
		}
	}
}

// GinRecovery is a gin middleware that recovers from panics and logs the panic
// details as a structured JSON error through the shared logr.Logger. It
// preserves gin.Recovery()'s default behaviour (write a 500 response) but
// routes the log line through RLark's JSON encoder and redaction layer.
func GinRecovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if err := recover(); err != nil {
				// gin.Recovery() flushes headers when a panic occurs before
				// WriteHeader, so we emulate that behaviour here while keeping
				// the log output in our JSON pipeline.
				if !c.Writer.Written() {
					c.Writer.WriteHeader(http.StatusInternalServerError)
				}
				logger := GetLogger()
				if id, ok := c.Get(RequestIDGinContextKey); ok {
					if s, isStr := id.(string); isStr && s != "" {
						logger = logger.WithValues(FieldRequestID, s)
					}
				}
				logger.Error(nil, "panic recovered",
					FieldError, err,
					"method", c.Request.Method,
					"path", c.FullPath(),
					"status", http.StatusInternalServerError,
				)
				c.AbortWithStatus(http.StatusInternalServerError)
			}
		}()
		c.Next()
	}
}

// clientIP extracts the client IP in the same order Gin uses internally:
// X-Forwarded-For (first entry), X-Real-IP, then the direct RemoteAddr.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if i := strings.IndexAny(xff, ","); i != -1 {
			return strings.TrimSpace(xff[:i])
		}
		return strings.TrimSpace(xff)
	}
	if xri := r.Header.Get("X-Real-IP"); xri != "" {
		return strings.TrimSpace(xri)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
