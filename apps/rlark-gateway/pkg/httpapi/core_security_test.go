package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestCoreSecurityForwardingNeverUsesLegacySecrets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, status := range []int{http.StatusOK, http.StatusConflict, http.StatusServiceUnavailable} {
		upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/core/v1/ssh-public-keys" || r.URL.Query().Get("subject") != "alice" {
				t.Error("wrong core route/scope")
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"items":[],"total":0,"limit":500,"offset":0,"hasMore":false}`))
		}))
		g := NewGateway(Config{CoreSecurity: true, ServerAddress: upstream.URL})
		g.serverTransport = upstream.Client().Transport.(*http.Transport)
		g.rawClient = fake.NewSimpleClientset()
		r := gin.New()
		r.GET("/keys", g.handleListSSHUserKeys)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/keys?user=alice", nil))
		upstream.Close()
		if w.Code != status {
			t.Fatalf("core error incorrectly mapped: %d %d", status, w.Code)
		}
		if len(g.rawClient.(*fake.Clientset).Actions()) != 0 {
			t.Fatal("core failure read Secret fallback")
		}
	}
}

func TestRevocationForwardsWithoutCoreDatabaseConnection(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/core/v1/certificates/revocations" || r.Method != http.MethodPost {
			t.Error("wrong revocation route")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()
	g := NewGateway(Config{ServerAddress: upstream.URL})
	g.serverTransport = upstream.Client().Transport.(*http.Transport)
	r := gin.New()
	r.POST("/revoke", g.handleRevokeCertificate)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/revoke", strings.NewReader(`{"cert_type":"ssh","serial_number":"12","subject_key_id":"key"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("revocation required Gateway DB: %d %s", w.Code, w.Body.String())
	}
}

func TestSignAgentCertificateRejectsInvalidIDBeforeDependencies(t *testing.T) {
	for _, id := range []string{"TEST", "a.b", "a_b", "-lab", "lab-", " lab", "lab ", strings.Repeat("a", 58)} {
		t.Run(id, func(t *testing.T) {
			g := NewGateway(Config{ServerAddress: "https://server.invalid"})
			client := fake.NewSimpleClientset()
			g.rawClient = client
			r := gin.New()
			r.POST("/sign", g.handleSignAgentCert)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/sign", strings.NewReader(`{"cluster_id":"`+id+`"}`))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "agent ID") {
				t.Fatalf("invalid ID response = %d %s", w.Code, w.Body.String())
			}
			if len(client.Actions()) != 0 {
				t.Fatal("invalid ID accessed certificate Secrets")
			}
		})
	}
}

func TestSignAgentCertificatePreservesValidID(t *testing.T) {
	for _, id := range []string{"shanghai-gb300", strings.Repeat("a", 57)} {
		t.Run(id, func(t *testing.T) {
			calls := 0
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var input security.CertificateIssue
				if r.URL.Path != "/api/core/v1/certificates/issue" || json.NewDecoder(r.Body).Decode(&input) != nil || input.Agent == nil || input.Agent.ClusterID != id {
					t.Error("incorrect issuance identity")
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(security.CertificateResult{CertificatePEM: "test-cert", PrivateKeyPEM: "test-key"})
			}))
			defer upstream.Close()
			g := NewGateway(Config{ServerAddress: upstream.URL})
			g.serverTransport = upstream.Client().Transport.(*http.Transport)
			namespace := g.managementNamespace()
			client := fake.NewSimpleClientset(
				&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: common.AdminCertSecretName, Namespace: namespace}, Data: map[string][]byte{"client.crt": []byte("test-admin-cert"), "client.key": []byte("test-admin-key")}},
				&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: common.TLSCASecretName, Namespace: namespace}, Data: map[string][]byte{"ca.crt": []byte("test-ca")}},
			)
			g.rawClient = client
			r := gin.New()
			r.POST("/sign", g.handleSignAgentCert)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/sign", strings.NewReader(`{"cluster_id":"`+id+`"}`))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			if w.Code != http.StatusOK || calls != 1 {
				t.Fatalf("valid ID response=%d, calls=%d", w.Code, calls)
			}
			var response signAgentCertResponse
			if json.Unmarshal(w.Body.Bytes(), &response) != nil || response.ClusterID != id {
				t.Fatal("response changed valid identity")
			}
			stored := false
			for _, action := range client.Actions() {
				if action.GetVerb() == "create" && action.GetResource().Resource == "secrets" {
					stored = true
				}
			}
			if !stored {
				t.Fatal("valid ID did not store certificate Secret")
			}
		})
	}
}
