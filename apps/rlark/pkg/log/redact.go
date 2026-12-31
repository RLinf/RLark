package log

import (
	"encoding/json"
	"strings"
	"time"

	"go.uber.org/zap/buffer"
	"go.uber.org/zap/zapcore"
)

// redactedEncoding is the encoder name registered for the shared logger. It
// resolves to redactingEncoder, which masks credential fields before they are
// written.
const redactedEncoding = "rlark-json"

// redactedValue replaces the value of every credential-bearing field. The
// marker keeps the field key visible for diagnostics without exposing the
// secret.
const redactedValue = "[REDACTED]"

// sensitiveKeySuffixes lists normalized field-key suffixes that identify a
// credential. Keys are lowercased and stripped of separators before matching,
// so "access_token", "AccessToken", and "access.token" all end in "token".
// Suffix matching covers prefixed variants such as "dbPassword" or
// "clientSecret" without redacting unrelated keys such as "tokenTTL" or
// "max_tokens".
var sensitiveKeySuffixes = []string{
	"password",
	"passwd",
	"passphrase",
	"pwd",
	"token",
	"secret",
	"apikey",
	"accesskey",
	"accesskeyid",
	"accesskeysecret",
	"privatekey",
	"credential",
	"credentials",
	"authorization",
	"secwebsocketprotocol",
	"cookie",
}

// redactingEncoder wraps a zapcore.Encoder and replaces sensitive field values
// with redactedValue. Redaction happens at the logger boundary rather than per
// call site so a password, token, or private key cannot leak because someone
// forgot to mask it.
type redactingEncoder struct {
	zapcore.Encoder
}

var _ zapcore.Encoder = redactingEncoder{}

// newRedactingJSONEncoder builds the encoder registered under redactedEncoding.
func newRedactingJSONEncoder(cfg zapcore.EncoderConfig) (zapcore.Encoder, error) {
	return redactingEncoder{Encoder: zapcore.NewJSONEncoder(cfg)}, nil
}

// Clone keeps the redaction wrapper active for derived loggers.
func (e redactingEncoder) Clone() zapcore.Encoder {
	return redactingEncoder{Encoder: e.Encoder.Clone()}
}

// EncodeEntry masks the fields attached to a single log call. Fields added
// through WithValues are already masked by the Add methods because the core
// encodes them into the cloned encoder when the derived logger is created.
func (e redactingEncoder) EncodeEntry(entry zapcore.Entry, fields []zapcore.Field) (*buffer.Buffer, error) {
	return e.Encoder.EncodeEntry(entry, redactFields(fields))
}

// The Add methods below mask context fields added through WithValues. They
// mirror zapcore.ObjectEncoder so a sensitive key is redacted regardless of the
// value type it carries.

func (e redactingEncoder) AddArray(key string, value zapcore.ArrayMarshaler) error {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return nil
	}
	return e.Encoder.AddArray(key, value)
}

func (e redactingEncoder) AddObject(key string, value zapcore.ObjectMarshaler) error {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return nil
	}
	return e.Encoder.AddObject(key, value)
}

func (e redactingEncoder) AddBinary(key string, value []byte) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddBinary(key, value)
}

func (e redactingEncoder) AddByteString(key string, value []byte) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddByteString(key, value)
}

func (e redactingEncoder) AddBool(key string, value bool) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddBool(key, value)
}

func (e redactingEncoder) AddComplex128(key string, value complex128) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddComplex128(key, value)
}

func (e redactingEncoder) AddComplex64(key string, value complex64) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddComplex64(key, value)
}

func (e redactingEncoder) AddDuration(key string, value time.Duration) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddDuration(key, value)
}

func (e redactingEncoder) AddFloat64(key string, value float64) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddFloat64(key, value)
}

func (e redactingEncoder) AddFloat32(key string, value float32) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddFloat32(key, value)
}

func (e redactingEncoder) AddInt(key string, value int) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddInt(key, value)
}

func (e redactingEncoder) AddInt64(key string, value int64) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddInt64(key, value)
}

func (e redactingEncoder) AddInt32(key string, value int32) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddInt32(key, value)
}

func (e redactingEncoder) AddInt16(key string, value int16) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddInt16(key, value)
}

func (e redactingEncoder) AddInt8(key string, value int8) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddInt8(key, value)
}

func (e redactingEncoder) AddString(key, value string) {
	if isSensitiveKey(key) {
		value = redactedValue
	}
	e.Encoder.AddString(key, value)
}

func (e redactingEncoder) AddTime(key string, value time.Time) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddTime(key, value)
}

func (e redactingEncoder) AddUint(key string, value uint) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddUint(key, value)
}

func (e redactingEncoder) AddUint64(key string, value uint64) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddUint64(key, value)
}

func (e redactingEncoder) AddUint32(key string, value uint32) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddUint32(key, value)
}

func (e redactingEncoder) AddUint16(key string, value uint16) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddUint16(key, value)
}

func (e redactingEncoder) AddUint8(key string, value uint8) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddUint8(key, value)
}

func (e redactingEncoder) AddUintptr(key string, value uintptr) {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return
	}
	e.Encoder.AddUintptr(key, value)
}

func (e redactingEncoder) AddReflected(key string, value interface{}) error {
	if isSensitiveKey(key) {
		e.Encoder.AddString(key, redactedValue)
		return nil
	}
	if sanitized, ok := redactReflectedValue(value); ok {
		value = sanitized
	}
	return e.Encoder.AddReflected(key, value)
}

// redactFields returns a copy of fields with credential values masked. The
// input slice is left untouched so callers that reuse it are not affected.
func redactFields(fields []zapcore.Field) []zapcore.Field {
	changed := false
	out := make([]zapcore.Field, len(fields))
	for i, field := range fields {
		redacted, fieldChanged := redactField(field)
		out[i] = redacted
		changed = changed || fieldChanged
	}
	if !changed {
		return fields
	}
	return out
}

// redactField masks one field and reports whether it changed. Namespace and
// skip fields carry structure rather than values and are preserved. ErrorType
// fields wrapping a Kubernetes StatusError are also rewritten so their
// structured contents land in JSON instead of a single opaque string.
func redactField(field zapcore.Field) (zapcore.Field, bool) {
	if field.Type == zapcore.SkipType || field.Type == zapcore.NamespaceType {
		return field, false
	}
	if field.Type == zapcore.ErrorType {
		rewritten := addStructuredError(field)
		if rewritten.Type != field.Type {
			return rewritten, true
		}
		// Still run sensitive-key masking on plain errors — an error whose
		// key names a credential should be redacted regardless.
		if isSensitiveKey(field.Key) {
			return zapcore.Field{Key: field.Key, Type: zapcore.StringType, String: redactedValue}, true
		}
		return field, false
	}
	if isSensitiveKey(field.Key) {
		return zapcore.Field{Key: field.Key, Type: zapcore.StringType, String: redactedValue}, true
	}
	if field.Type != zapcore.ReflectType {
		return field, false
	}
	sanitized, ok := redactReflectedValue(field.Interface)
	if !ok {
		return field, false
	}
	field.Interface = sanitized
	return field, true
}

// redactReflectedValue masks nested credentials inside arbitrary values such as
// maps and structs. It round-trips through JSON because that is what the JSON
// encoder does anyway; values that cannot be marshaled are returned unchanged
// and left to the encoder's own error handling.
func redactReflectedValue(value interface{}) (interface{}, bool) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return value, false
	}
	var decoded interface{}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		return value, false
	}
	return redactDecoded(decoded), true
}

func redactDecoded(value interface{}) interface{} {
	switch typed := value.(type) {
	case map[string]interface{}:
		for key, nested := range typed {
			if isSensitiveKey(key) {
				typed[key] = redactedValue
				continue
			}
			typed[key] = redactDecoded(nested)
		}
		return typed
	case []interface{}:
		for i, nested := range typed {
			typed[i] = redactDecoded(nested)
		}
		return typed
	default:
		return value
	}
}

// isSensitiveKey reports whether a field key names a credential.
func isSensitiveKey(key string) bool {
	normalized := normalizeKey(key)
	if normalized == "" {
		return false
	}
	for _, suffix := range sensitiveKeySuffixes {
		if strings.HasSuffix(normalized, suffix) {
			return true
		}
	}
	return false
}

// normalizeKey lowercases a field key and drops separators so that "access
// token", "access-token", "access_token", and "AccessToken" compare equal.
func normalizeKey(key string) string {
	var b strings.Builder
	b.Grow(len(key))
	for _, r := range strings.ToLower(key) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}
