package log

import (
	"context"
	"os"
	"strings"

	"github.com/go-logr/logr"
	"github.com/go-logr/zapr"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// Canonical structured-log field names. Design Principles §17.1 defines this
// vocabulary; every component records a concept under the same name instead of
// inventing a local synonym.
const (
	FieldComponent  = "component"
	FieldController = "controller"
	FieldOperation  = "operation"
	FieldResource   = "resource"
	FieldNamespace  = "namespace"
	FieldName       = "name"
	FieldTenant     = "tenant"
	FieldCluster    = "cluster"
	// FieldAgentNamespace is the management namespace a Cluster claims. It is a
	// field of the Cluster's Spec, not the namespace of the Cluster object, so it
	// must never be logged as FieldNamespace.
	FieldAgentNamespace = "agent_namespace"
	FieldDomain         = "domain"
	FieldRequestID      = "request_id"
	FieldError          = "error"
	FieldDurationMS     = "duration_ms"
)

type loggerKey struct{}

// requestIDContextKey is the Go context.Context key type holding the request
// correlation id as a plain string value. Any package that imports log can
// recover the id without depending on the httpapi package where it was first
// injected. It is distinct from the gin-scoped string constant in gin.go.
type requestIDContextType struct{}

var globalLogger logr.Logger

// WithRequestID stamps the request correlation id onto the context alongside
// the logr.Logger. Handlers use logger injection; outbound HTTP clients use
// RequestIDFromContext to echo the id in sub-request headers.
func WithRequestID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, requestIDContextType{}, id)
}

// RequestIDFromContext recovers the request correlation id stamped by
// RequestIDMiddleware (or any caller that previously called WithRequestID).
// It returns an empty string when the context did not flow through such a
// middleware.
func RequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(requestIDContextType{}).(string)
	return id
}

func init() {
	if err := zap.RegisterEncoder(redactedEncoding, newRedactingJSONEncoder); err != nil {
		panic(err)
	}
	globalLogger = newLogger(os.Getenv("LOG_LEVEL"))
}

func newLogger(levelStr string) logr.Logger {
	level := zapcore.InfoLevel
	switch strings.ToLower(levelStr) {
	case "debug":
		level = zapcore.DebugLevel
	case "info":
		level = zapcore.InfoLevel
	case "warn":
		level = zapcore.WarnLevel
	case "error":
		level = zapcore.ErrorLevel
	}

	config := zap.NewProductionConfig()
	config.Level = zap.NewAtomicLevelAt(level)
	// The registered encoder wraps the JSON encoder and masks credential-bearing
	// fields, so every component inherits redaction without touching call sites.
	config.Encoding = redactedEncoding
	config.EncoderConfig.TimeKey = "time"
	config.EncoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder
	// Production config emits a verbose stacktrace on every Error-level log by
	// default. RLark records errors through the logr.Logger.Error(err, ...) API
	// which already carries the error value; the stacktrace is redundant noise
	// for operators and bloats centralized log storage.
	config.DisableStacktrace = true

	zapLogger := zap.Must(config.Build())
	return zapr.NewLogger(zapLogger)
}

// GetLogger returns the logger.
func GetLogger() logr.Logger {
	return globalLogger
}

// FromContext extracts a value from the context.
func FromContext(ctx context.Context) logr.Logger {
	if l, ok := ctx.Value(loggerKey{}).(logr.Logger); ok {
		return l
	}
	return globalLogger
}

// WithLogger returns a modified value with the given logger.
func WithLogger(ctx context.Context, l logr.Logger) context.Context {
	return context.WithValue(ctx, loggerKey{}, l)
}

// InitLogger initializes the process-wide logger level and component identity.
// An empty level keeps the level selected from LOG_LEVEL at startup; an empty
// component leaves the logger unchanged. The component is stamped once here and
// inherited by loggers derived through FromContext.
func InitLogger(level, component string) {
	if level != "" {
		globalLogger = newLogger(level)
	}
	if component != "" {
		globalLogger = globalLogger.WithValues(FieldComponent, component)
	}
}
