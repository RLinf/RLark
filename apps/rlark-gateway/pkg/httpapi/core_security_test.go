package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	v1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestAgentReadDuringRotation(t *testing.T) {
	g := enrollmentTestGateway(&v1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "lab", UID: "uid"}, Spec: v1.ClusterSpec{AgentNamespace: "rlark-lab"}})
	router := gin.New()
	router.GET("/:cluster_id", g.handleGetAgentCert)
	read := func(query string, code int, want string) {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/lab"+query, nil))
		var got signAgentCertResponse
		if w.Code != code || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.AgentCert != want {
			t.Fatalf("unexpected material response: status %d, expected %d", w.Code, code)
		}
	}
	q := security.AccessQuery{ClusterID: "lab"}
	store := func(value string) {
		if err := g.storeAgentCertSecret(t.Context(), q, []byte("ca"), []byte(value), []byte("fixture")); err != nil {
			t.Fatal(err)
		}
	}
	list := func(want int) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/", nil)
		g.handleListAgentCerts(c)
		var rows []agentCertListItem
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != want || (want > 0 && rows[0].ClusterID != "lab") {
			t.Fatalf("unexpected Agent list: %d rows, HTTP %d", len(rows), w.Code)
		}
	}
	q.AccessScope = security.AccessScope{ClusterUID: "previous", TenantID: "default"}
	store("previous")
	list(0)
	read("", 404, "")
	q.AccessScope = security.AccessScope{}
	store("old")
	list(1)
	read("", 200, "old")
	read("?cluster_uid=uid&tenant_id=default", 404, "")
	q.AccessScope = security.AccessScope{ClusterUID: "uid", TenantID: "default"}
	store("current")
	list(1)
	read("", 200, "current")
	read("?cluster_uid=uid&tenant_id=default", 200, "current")
}

func TestAgentPostSigningRevalidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{{"replaced", 409}, {"unavailable", 503}} {
		t.Run(tc.name, func(t *testing.T) {
			g := enrollmentTestGateway()
			cluster := &v1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "lab", UID: "uid"}, Spec: v1.ClusterSpec{AgentNamespace: "rlark-lab"}}
			client := clientset.NewSimpleClientset(cluster)
			g.kubeClient = client
			reads := 0
			client.PrependReactor("list", "clusters", func(ktesting.Action) (bool, runtime.Object, error) {
				reads++
				if reads == 1 {
					return false, nil, nil
				}
				if tc.status == 503 {
					return true, nil, apierrors.NewServiceUnavailable("offline")
				}
				replacement := cluster.DeepCopy()
				replacement.UID = "replacement"
				return true, &v1.ClusterList{Items: []v1.Cluster{*replacement}}, nil
			})
			calls := 0
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				_ = json.NewEncoder(w).Encode(security.CertificateResult{CertificatePEM: "test-cert", PrivateKeyPEM: "test-key"})
			}))
			defer upstream.Close()
			g.config.ServerAddress = upstream.URL
			g.serverTransport = upstream.Client().Transport.(*http.Transport)
			ns := g.managementNamespace()
			g.rawClient = fake.NewSimpleClientset(
				&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: common.AdminCertSecretName, Namespace: ns}, Data: map[string][]byte{"client.crt": []byte("fixture"), "client.key": []byte("fixture")}},
				&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: common.TLSCASecretName, Namespace: ns}, Data: map[string][]byte{"ca.crt": []byte("fixture")}},
			)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("POST", "/", strings.NewReader(`{"cluster_id":"lab","cluster_uid":"uid","tenant_id":"default"}`))
			c.Request.Header.Set("Content-Type", "application/json")
			g.handleSignAgentCert(c)
			if w.Code != tc.status || calls != 1 || reads != 2 || !strings.Contains(w.Body.String(), `"signingResult":"Unconfirmed"`) || strings.Contains(w.Body.String(), "test-key") {
				t.Fatalf("status=%d calls=%d reads=%d, expected unconfirmed signing", w.Code, calls, reads)
			}
		})
	}
}

func TestCoreSecurityForwardingNeverUsesLegacySecrets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, status := range []int{http.StatusOK, http.StatusConflict, http.StatusServiceUnavailable} {
		upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/core/v1/tenants/default/ssh-public-keys" || r.URL.Query().Has("subject") {
				t.Error("wrong core route/scope")
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"items":[],"total":0,"limit":500,"offset":0,"hasMore":false}`))
		}))
		g := NewGateway(Config{CoreSecurity: true, ServerAddress: upstream.URL})
		g.serverTransport = upstream.Client().Transport.(*http.Transport)
		g.rawClient = fake.NewSimpleClientset()
		r := gin.New()
		r.GET("/keys", func(c *gin.Context) {
			c.Set(authRoleKey, roleAdmin)
			g.handleListSSHUserKeys(c)
		})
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
			g.kubeClient = enrollmentTestGateway().kubeClient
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

func TestPersonalKeyDeleteChecksUpstreamOwnership(t *testing.T) {
	for _, tc := range []struct {
		owner          string
		status, writes int
	}{{"", 404, 0}, {"other", 404, 0}, {"u-user", 200, 1}} {
		t.Run("owner-"+tc.owner, func(t *testing.T) {
			var deletes int
			up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodGet:
					k := security.Key{TenantID: "default", ID: "sk-4", Version: "opaque-4"}
					if tc.owner != "" {
						k.ManagedBy = gatewayManager
						k.LoginName = "account:" + tc.owner
						k.ManagerRef = "laptop"
						k.ManagerConfig, _ = json.Marshal(sshManagerConfig{APIVersion: sshManagerConfigVersion, OwnerID: tc.owner, Name: "laptop", Access: sshAccess{Login: "authorizedKeys", Forward: "none"}})
					}
					_ = json.NewEncoder(w).Encode(k)
				case http.MethodDelete:
					if r.Header.Get("If-Match") != "opaque-4" {
						t.Error("configuration precondition lost")
					}
					deletes++
					w.WriteHeader(204)
				}
			}))
			defer up.Close()
			g := NewGateway(Config{CoreSecurity: true, ServerAddress: up.URL})
			g.serverTransport = up.Client().Transport.(*http.Transport)
			g.users = stubUserProvider{caller: &user{ID: "u-user", Role: "user", Username: "user"}}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodDelete, "/keys/sk-4", nil)
			c.Set(authSubjectKey, "u-user")
			c.Set(authRoleKey, "user")
			c.Params = gin.Params{{Key: "id", Value: "sk-4"}}
			g.handleDeleteSSHUserKey(c)
			if w.Code != tc.status || deletes != tc.writes {
				t.Fatalf("status %d, deletes %d", w.Code, deletes)
			}
		})
	}
}

func TestPersonalSSHKeyPagesUseAuthenticatedLogin(t *testing.T) {
	const owner = "u-personal"
	input := testPersonalInput(t, owner, "laptop")
	key := security.Key{ID: "sk-1", TenantID: "default", Version: "1", LoginName: input.LoginName, ManagedBy: input.ManagedBy, ManagerConfig: input.ManagerConfig, ManagerRef: input.ManagerRef, PublicKey: input.PublicKey}
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("subject") != "account:"+owner {
			t.Error("missing authenticated login filter")
		}
		switch query.Get("offset") {
		case "0":
			first := key
			first.ID = "sk-future"
			first.ManagerConfig = json.RawMessage(`{"apiVersion":"future"}`)
			_ = json.NewEncoder(w).Encode(security.PublicKeyPage{Items: []security.Key{first}, HasMore: true})
		case "1":
			_ = json.NewEncoder(w).Encode(security.PublicKeyPage{Items: []security.Key{key}})
		default:
			t.Error("unexpected offset")
			w.WriteHeader(400)
		}
	}))
	defer upstream.Close()
	g := NewGateway(Config{CoreSecurity: true, ServerAddress: upstream.URL})
	g.serverTransport = upstream.Client().Transport.(*http.Transport)
	g.users = stubUserProvider{caller: &user{ID: owner, Role: "user", Username: "alice", TenantIDs: []string{"default"}}}
	r := tenantWriteTestRouter(t, g, owner, "user", func(r *gin.Engine) {
		r.GET("/keys", g.handleListSSHUserKeys)
		r.GET("/keys/directory", g.handleSSHDirectory)
	})
	for _, path := range []string{"/keys?user=laptop", "/keys/directory"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		var items []sshUserKeyItem
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &items) != nil || len(items) != 1 || items[0].ID != key.ID {
			t.Fatalf("unexpected personal catalog at %s: status %d, items %d", path, w.Code, len(items))
		}
	}
}
