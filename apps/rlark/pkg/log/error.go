package log

import (
	"errors"

	"go.uber.org/zap/zapcore"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// statusStatusCode reports the HTTP code embedded in a StatusError, or 0 when
// the error is not recognized as one.
func statusStatusCode(err error) int32 {
	var statusErr *apierrors.StatusError
	if errors.As(err, &statusErr) {
		return statusErr.ErrStatus.Code
	}
	return 0
}

// structuredStatus wraps a k8s StatusError so that zap serialises it as a
// nested JSON object (code, reason, status, message) rather than flattening
// everything into one opaque error string. Non-StatusError values fall back
// to the plain Error() string.
type structuredStatus struct {
	err error
}

var _ zapcore.ObjectMarshaler = structuredStatus{}

// MarshalLogObject writes the Kubernetes Status fields.
func (s structuredStatus) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	var statusErr *apierrors.StatusError
	if !errors.As(s.err, &statusErr) {
		// Shouldn't happen — we only construct this type for StatusError —
		// but handle gracefully by just writing the string.
		enc.AddString("message", s.err.Error())
		return nil
	}
	enc.AddInt32("code", statusErr.ErrStatus.Code)
	if statusErr.ErrStatus.Reason != "" {
		enc.AddString("reason", string(statusErr.ErrStatus.Reason))
	}
	if statusErr.ErrStatus.Status != "" {
		enc.AddString("status", string(statusErr.ErrStatus.Status))
	}
	enc.AddString("message", statusErr.ErrStatus.Message)
	return nil
}

// addStructuredError replaces an ErrorType zap field with an ObjectMarshaler
// when the underlying error is a Kubernetes StatusError, otherwise returns
// the field untouched.
func addStructuredError(field zapcore.Field) zapcore.Field {
	underlying, ok := field.Interface.(error)
	if !ok {
		return field
	}
	if statusStatusCode(underlying) == 0 {
		return field
	}
	return zapcore.Field{
		Key:       field.Key,
		Type:      zapcore.ObjectMarshalerType,
		Interface: structuredStatus{err: underlying},
	}
}
