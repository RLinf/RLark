package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestCoreRoutesDoNotReserveResourceNamesOrExposeOldEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	s := NewServer(DefaultConfig())
	r := gin.New()
	// Register below certificate middleware: route matching must not depend on TLS.
	s.registerSnapshotRoutes(r.Group("/api/core/v1"))
	for _, path := range []string{
		"/api/core/v1/snapshots/jobs", "/api/core/v1/snapshots/tasks", "/api/core/v1/snapshots/nodes",
		"/api/core/v1/snapshots/jobs/resources/restores/latest",
		"/api/core/v1/snapshots/jobs/resources/tag-values/instances",
		"/api/core/v1/snapshots/jobs/resources/resources/instances/uid",
		"/api/core/v1/snapshots/namespaces/agent-a/tasks/resources/snapshots/latest",
		"/api/core/v1/snapshots/namespaces/agent-a/nodes/resources/restores/instances/uid",
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusForbidden {
			t.Fatalf("route %s: %d", path, w.Code)
		}
	}
	for _, path := range []string{"/api/archive/v1/query", "/api/core/v1/snapshots/tasks/resources/worker/latest", "/api/core/v1/snapshots/jobs/restores/op"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("unexpected route %s: %d", path, w.Code)
		}
	}
}

func TestSynchronousCertificateIssueDoesNotNeedDatabase(t *testing.T) {
	s := NewServer(DefaultConfig())
	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	if err != nil {
		t.Fatal(err)
	}
	s.ca = []cert.Data{*ca}
	// Domain issuance reads live trust policy, but still needs no database.
	s.rlarkClient = fake.NewSimpleClientset(&rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "training"}})
	r := gin.New()
	r.POST("/api/core/v1/certificates/issue", func(c *gin.Context) { c.Set(ContextKeyCertMeta, map[string]string{apis.MetaPermissionAdmin: "true"}) }, s.handleIssueCertificate)
	for _, body := range []string{`{"profile":"agent","agent":{"clusterID":"lab"}}`, `{"profile":"agent","agent":{"clusterID":"` + strings.Repeat("a", 57) + `"}}`, `{"profile":"domain","domain":{"clusterID":"lab","domainID":"training"}}`} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/core/v1/certificates/issue", strings.NewReader(body)))
		var result security.CertificateResult
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.CertificatePEM == "" || result.PrivateKeyPEM == "" || result.SerialNumber == "" {
			t.Fatalf("issue failed: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestCertificateIssueRejectsInvalidAgentID(t *testing.T) {
	s := NewServer(DefaultConfig())
	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	if err != nil {
		t.Fatal(err)
	}
	s.ca = []cert.Data{*ca}
	r := gin.New()
	r.POST("/issue", func(c *gin.Context) { c.Set(ContextKeyCertMeta, map[string]string{apis.MetaPermissionAdmin: "true"}) }, s.handleIssueCertificate)
	for _, id := range []string{"TEST", "a.b", "a_b", "-lab", "lab-", " lab", "lab ", strings.Repeat("a", 58)} {
		t.Run(id, func(t *testing.T) {
			input := security.CertificateIssue{Profile: security.ProfileAgent, Agent: &security.AgentCertificate{ClusterID: id}}
			data, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/issue", strings.NewReader(string(data))))
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "agent ID") {
				t.Fatalf("invalid ID response status = %d", w.Code)
			}
			if strings.Contains(w.Body.String(), "certificatePEM") || strings.Contains(w.Body.String(), "privateKeyPEM") {
				t.Fatal("invalid ID produced credentials")
			}
		})
	}
}
