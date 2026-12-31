package log

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	"github.com/go-logr/zapr"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func newTestLogger(t *testing.T) (logr.Logger, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	encoder, err := newRedactingJSONEncoder(zap.NewProductionEncoderConfig())
	if err != nil {
		t.Fatalf("newRedactingJSONEncoder: %v", err)
	}
	core := zapcore.NewCore(encoder, zapcore.AddSync(&out), zapcore.DebugLevel)
	return zapr.NewLogger(zap.New(core)), &out
}

func decodeEntry(t *testing.T, line string) map[string]interface{} {
	t.Helper()
	var entry map[string]interface{}
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &entry); err != nil {
		t.Fatalf("decode log line %q: %v", line, err)
	}
	return entry
}

func TestRedactingEncoderMasksSensitiveFields(t *testing.T) {
	logger, out := newTestLogger(t)
	logger.Info("login",
		"password", "hunter2",
		"userToken", "tok-123",
		"api_key", "key-456",
		"Authorization", "Bearer secret",
		"username", "alice",
	)

	entry := decodeEntry(t, out.String())
	for _, key := range []string{"password", "userToken", "api_key", "Authorization"} {
		if got := entry[key]; got != redactedValue {
			t.Errorf("field %q = %v, want %q", key, got, redactedValue)
		}
	}
	if got := entry["username"]; got != "alice" {
		t.Errorf("username = %v, want alice", got)
	}
	for _, secret := range []string{"hunter2", "tok-123", "key-456", "Bearer secret"} {
		if strings.Contains(out.String(), secret) {
			t.Errorf("log output contains secret %q: %s", secret, out.String())
		}
	}
}

func TestRedactingEncoderMasksWithValuesFields(t *testing.T) {
	logger, out := newTestLogger(t)
	logger.WithValues("db_password", "pw-1", FieldComponent, "server").Info("connected")

	entry := decodeEntry(t, out.String())
	if got := entry["db_password"]; got != redactedValue {
		t.Errorf("db_password = %v, want %q", got, redactedValue)
	}
	if got := entry[FieldComponent]; got != "server" {
		t.Errorf("component = %v, want server", got)
	}
}

func TestRedactingEncoderMasksWithValuesNestedCredentials(t *testing.T) {
	logger, out := newTestLogger(t)
	logger.WithValues("config", map[string]interface{}{
		"password": "hunter2",
		"region":   "cn-north",
	}).Info("connected")

	raw := out.String()
	if strings.Contains(raw, "hunter2") {
		t.Errorf("log output contains secret: %s", raw)
	}
	if !strings.Contains(raw, "cn-north") {
		t.Errorf("log output lost non-sensitive values: %s", raw)
	}
}

func TestRedactingEncoderMasksNestedCredentials(t *testing.T) {
	cfg := map[string]interface{}{
		"username": "alice",
		"password": "hunter2",
		"nested": map[string]interface{}{
			"apiKey": "key-1",
			"url":    "https://example.com",
		},
		"headers": []interface{}{
			map[string]interface{}{"authorization": "Bearer token-1"},
		},
	}

	logger, out := newTestLogger(t)
	logger.Info("config", "config", cfg)

	raw := out.String()
	for _, secret := range []string{"hunter2", "key-1", "token-1"} {
		if strings.Contains(raw, secret) {
			t.Errorf("log output contains secret %q: %s", secret, raw)
		}
	}
	if !strings.Contains(raw, "alice") || !strings.Contains(raw, "example.com") {
		t.Errorf("log output lost non-sensitive values: %s", raw)
	}

	if cfg["password"] != "hunter2" {
		t.Errorf("original map was mutated: %v", cfg["password"])
	}
	nested := cfg["nested"].(map[string]interface{})
	if nested["apiKey"] != "key-1" {
		t.Errorf("original nested map was mutated: %v", nested["apiKey"])
	}
}

func TestRedactingEncoderMasksStructCredentials(t *testing.T) {
	type credentialConfig struct {
		Username     string `json:"username"`
		Password     string `json:"password"`
		RefreshToken string `json:"refresh_token"`
		Endpoint     string `json:"endpoint"`
	}
	logger, out := newTestLogger(t)
	logger.Info("config", "config", credentialConfig{
		Username:     "alice",
		Password:     "hunter2",
		RefreshToken: "tok-1",
		Endpoint:     "https://example.com",
	})

	raw := out.String()
	for _, secret := range []string{"hunter2", "tok-1"} {
		if strings.Contains(raw, secret) {
			t.Errorf("log output contains secret %q: %s", secret, raw)
		}
	}
	entry := decodeEntry(t, raw)
	cfg, ok := entry["config"].(map[string]interface{})
	if !ok {
		t.Fatalf("config field = %v, want object", entry["config"])
	}
	if cfg["password"] != redactedValue || cfg["refresh_token"] != redactedValue {
		t.Errorf("credentials not masked: %v", cfg)
	}
	if cfg["username"] != "alice" || cfg["endpoint"] != "https://example.com" {
		t.Errorf("non-sensitive fields changed: %v", cfg)
	}
}

func TestRedactingEncoderLeavesOrdinaryFields(t *testing.T) {
	logger, out := newTestLogger(t)
	logger.Info("resource",
		"namespace", "default",
		"name", "task-a",
		"secretName", "tls-cert",
		"tokenTTL", "1h",
		"max_tokens", "512",
	)

	entry := decodeEntry(t, out.String())
	want := map[string]string{
		"namespace":  "default",
		"name":       "task-a",
		"secretName": "tls-cert",
		"tokenTTL":   "1h",
		"max_tokens": "512",
	}
	for key, value := range want {
		if got := entry[key]; got != value {
			t.Errorf("field %q = %v, want %q", key, got, value)
		}
	}
}

func TestIsSensitiveKey(t *testing.T) {
	sensitive := []string{
		"password", "Password", "db_password", "passwd", "pwd", "passphrase",
		"access_token", "refreshToken", "client-secret", "apiKey", "API_KEY",
		"private_key", "Authorization", "proxy-authorization", "credentials",
		"sessionCookie", "Sec-WebSocket-Protocol", "accessKeyId", "accessKeySecret",
	}
	for _, key := range sensitive {
		if !isSensitiveKey(key) {
			t.Errorf("isSensitiveKey(%q) = false, want true", key)
		}
	}

	ordinary := []string{
		"", "name", "namespace", "username", "secretName", "tokenTTL",
		"max_tokens", "tokenizer", "component", "hashed",
	}
	for _, key := range ordinary {
		if isSensitiveKey(key) {
			t.Errorf("isSensitiveKey(%q) = true, want false", key)
		}
	}
}

func TestRedactFieldMasksAnyValueType(t *testing.T) {
	field, changed := redactField(zapcore.Field{Key: "password", Type: zapcore.Int64Type, Integer: 42})
	if !changed {
		t.Fatal("redactField reported no change")
	}
	if field.Type != zapcore.StringType || field.String != redactedValue {
		t.Errorf("field = %+v, want string %q", field, redactedValue)
	}
}

func TestRedactFieldLeavesUnmarshalableValue(t *testing.T) {
	value := map[string]interface{}{"callback": make(chan int)}
	field, changed := redactField(zapcore.Field{Key: "config", Type: zapcore.ReflectType, Interface: value})
	if changed {
		t.Fatal("redactField changed an unmarshalable value")
	}
	if field.Interface == nil {
		t.Error("redactField dropped the original value")
	}
}
