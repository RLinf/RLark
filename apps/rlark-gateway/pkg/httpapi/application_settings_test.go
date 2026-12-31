package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/appdata"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestImportSystemConfigImportsKnownFieldsOnly(t *testing.T) {
	secret := &corev1.Secret{Data: map[string][]byte{
		common.SystemConfigKeySSHJumpHost: []byte("legacy.example.com"),
		common.SystemConfigKeySSHJumpPort: []byte("2222"),
		common.SystemConfigKeyDeployment:  []byte(`{"plane":"data","futureField":{"enabled":true}}`),
		common.SystemConfigKeyLog:         []byte(`{"backend":"none","futureField":true,"config":{"endpoint":"logs.example.com","futureField":true}}`),
	}}
	original := secret.DeepCopy()
	raw, err := importSystemConfig(secret)
	if err != nil {
		t.Fatal(err)
	}
	var cfg systemConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.SSH.JumpHost != "legacy.example.com" || cfg.SSH.JumpPort != "2222" || cfg.Deployment.Plane != "data" || cfg.Log.Config["endpoint"] != "logs.example.com" || strings.Contains(string(raw), "futureField") {
		t.Fatalf("legacy data lost: %s", raw)
	}
	if !reflect.DeepEqual(secret, original) {
		t.Fatal("legacy Secret mutated")
	}
	secret.Data[common.SystemConfigKeySSH] = []byte(`{"jumpHost":"canonical.example.com","futureField":{"unexpected.key":true}}`)
	raw, err = importSystemConfig(secret)
	if err != nil || strings.Contains(string(raw), "legacy.example.com") || strings.Contains(string(raw), "futureField") {
		t.Fatalf("canonical category lost precedence: %s %v", raw, err)
	}
	if raw, err := LoadLegacyApplicationSettings(context.Background(), fake.NewSimpleClientset(), "test"); err != nil || string(raw) != "{}" {
		t.Fatalf("absent settings not supported: %s %v", raw, err)
	}
}

func TestImportSystemConfigRejectsMalformedData(t *testing.T) {
	for _, raw := range []string{`{`, `null`, `[]`, `{"jumpHost":42}`} {
		if _, err := importSystemConfig(&corev1.Secret{Data: map[string][]byte{common.SystemConfigKeySSH: []byte(raw)}}); err == nil {
			t.Fatalf("malformed category accepted: %s", raw)
		}
	}
	if _, err := importSystemConfig(&corev1.Secret{Type: corev1.SecretTypeTLS}); err == nil {
		t.Fatal("unexpected Secret type accepted")
	}
	if _, err := importSystemConfig(&corev1.Secret{Data: map[string][]byte{common.SystemConfigKeyLog: []byte(`{"backend":"sls","config":{"endpoint":42}}`)}}); err == nil {
		t.Fatal("invalid known log field type accepted")
	}
}

type settingsFixture struct {
	raw        json.RawMessage
	revision   int64
	err        error
	conflicts  int
	saves      int
	onConflict func(*settingsFixture)
}

func (s *settingsFixture) LoadSettings(context.Context) (json.RawMessage, int64, error) {
	return s.raw, s.revision, s.err
}
func (s *settingsFixture) SaveSettings(_ context.Context, raw json.RawMessage, rev int64) error {
	s.saves++
	if s.err != nil {
		return s.err
	}
	if s.conflicts > 0 {
		s.conflicts--
		s.revision++
		if s.onConflict != nil {
			s.onConflict(s)
		}
		return appdata.ErrConflict
	}
	if rev != s.revision {
		return appdata.ErrConflict
	}
	s.raw = append(json.RawMessage(nil), raw...)
	s.revision++
	return nil
}

func settingsRequest(g *Gateway, method, body string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/config", g.handleGetSystemConfig)
	r.PUT("/config", g.handleUpdateSystemConfig)
	req := httptest.NewRequest(method, "/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestApplicationSettingsMergeMasksAndRetriesFreshState(t *testing.T) {
	store := &settingsFixture{raw: json.RawMessage(`{"ssh":{"jumpHost":"jump.example.com"},"future":{"value":true},"log":{"backend":"sls","config":{"endpoint":"cn-hangzhou.log.aliyuncs.com","project":"project","logstore":"logs","accessKeyId":"original-id","accessKeySecret":"original-secret"}}}`), revision: 1, conflicts: 1}
	store.onConflict = func(s *settingsFixture) {
		s.raw = json.RawMessage(strings.ReplaceAll(string(s.raw), "original-secret", "concurrent-secret"))
	}
	g := &Gateway{applicationSettings: store, rawClient: fake.NewSimpleClientset()}
	w := settingsRequest(g, http.MethodPut, `{"log":{"backend":"sls","config":{"endpoint":"cn-hangzhou.log.aliyuncs.com","project":"project","logstore":"updated-logs","accessKeyId":"****","accessKeySecret":"****"}}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("update failed: %d %s", w.Code, w.Body.String())
	}
	if store.saves != 2 || !strings.Contains(string(store.raw), "concurrent-secret") || !strings.Contains(string(store.raw), "future") || !strings.Contains(string(store.raw), "jump.example.com") {
		t.Fatalf("retry lost concurrent or untouched data: %s", store.raw)
	}
	if strings.Contains(w.Body.String(), "concurrent-secret") || strings.Contains(w.Body.String(), "original-id") {
		t.Fatal("response leaked credentials")
	}
	w = settingsRequest(g, http.MethodGet, "")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "concurrent-secret") {
		t.Fatalf("get did not mask stored credentials: %s", w.Body.String())
	}
	if len(g.rawClient.(*fake.Clientset).Actions()) != 0 {
		t.Fatal("database-backed requests accessed legacy Secrets")
	}
}

func TestApplicationSettingsUnavailableConflictAndValidation(t *testing.T) {
	store := &settingsFixture{raw: json.RawMessage(`{}`), revision: 1, err: errors.New("private database error")}
	g := &Gateway{applicationSettings: store, rawClient: fake.NewSimpleClientset()}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		w := settingsRequest(g, method, `{"ssh":{"jumpHost":"jump.example.com"}}`)
		if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("storage error misclassified or leaked: %d %s", w.Code, w.Body.String())
		}
	}
	if _, err := g.getLogQuerier(context.Background()); err == nil {
		t.Fatal("log configuration outage silently fell back")
	}
	store.err = nil
	store.conflicts = systemConfigMaxRetries
	w := settingsRequest(g, http.MethodPut, `{"ssh":{"jumpHost":"jump.example.com"}}`)
	if w.Code != http.StatusConflict || string(store.raw) != "{}" {
		t.Fatal("exhausted conflicts not reported")
	}
	store.saves = 0
	w = settingsRequest(g, http.MethodPut, `{"ssh":{"jumpPort":"0"}}`)
	if w.Code != http.StatusBadRequest || store.saves != 0 {
		t.Fatal("invalid settings written")
	}
	if len(g.rawClient.(*fake.Clientset).Actions()) != 0 {
		t.Fatal("storage failure fell back to Secrets")
	}
}

type unavailableUserProvider struct{}

func (unavailableUserProvider) ListUsers(context.Context) ([]access.User, error) {
	return nil, errors.New("private database error")
}
func (unavailableUserProvider) GetUser(context.Context, string) (*access.User, error) {
	return nil, errors.New("private database error")
}
func (unavailableUserProvider) ResolveIdentity(context.Context, access.AuthCredential) (*access.User, error) {
	return nil, errors.New("private database error")
}

func TestLoginDatabaseOutageIsUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g := &Gateway{users: unavailableUserProvider{}}
	r := gin.New()
	r.POST("/login", g.handleLogin)
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(`{"username":"user","password":"secret"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "private") {
		t.Fatalf("identity outage misclassified: %d %s", w.Code, w.Body.String())
	}
}
