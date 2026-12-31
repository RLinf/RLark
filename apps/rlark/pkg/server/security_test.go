package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

type fakeSecurityKeys struct {
	security.KeyStore
	calls int
	err   error
}

func TestLegacySSHAuthenticationBindsUsername(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(DefaultConfig())
	s.kubeClient = fake.NewSimpleClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: common.SSHUserKeySecretName, Namespace: s.config.KubeClientConfig.DefaultNamespace()}, Data: map[string][]byte{"alice": ssh.MarshalAuthorizedKey(key)}})
	s.securityKeys = security.NewSecretKeys(s.kubeClient.CoreV1().Secrets(s.config.KubeClientConfig.DefaultNamespace()))
	if id, err := s.authenticateUserKey(context.Background(), "default", "alice", key); err != nil || id == "" {
		t.Fatalf("owner denied: %s %v", id, err)
	}
}

func (f *fakeSecurityKeys) List(context.Context, string, string) ([]security.Key, error) {
	f.calls++
	return []security.Key{}, f.err
}
func (f *fakeSecurityKeys) Create(context.Context, string, security.CreateKey) (*security.Key, error) {
	f.calls++
	return &security.Key{ID: "sk-1"}, f.err
}
func (f *fakeSecurityKeys) Delete(context.Context, string, string, string) error {
	f.calls++
	return f.err
}
func (f *fakeSecurityKeys) Authenticate(context.Context, string, string, ssh.PublicKey) (string, error) {
	return "", f.err
}
func (f *fakeSecurityKeys) ListPublicKeys(context.Context, string, string, int, int) (*security.PublicKeyPage, error) {
	f.calls++
	return &security.PublicKeyPage{Items: []security.Key{}}, f.err
}
func (f *fakeSecurityKeys) GetPublicKey(context.Context, string, string) (*security.Key, error) {
	f.calls++
	return &security.Key{ID: "sk-1"}, f.err
}
func (f *fakeSecurityKeys) DeletePublicKey(context.Context, string, string, string) error {
	f.calls++
	return f.err
}

func TestCoreSecurityRequiresAdminAtEveryEntry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, role := range []string{"admin", "agent", "domain", "ssh-guest", apis.NodeServiceRole, ""} {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
			store := &fakeSecurityKeys{}
			s := NewServer(DefaultConfig())
			s.securityKeys = store
			r := gin.New()
			r.Use(func(c *gin.Context) {
				meta := map[string]string{apis.MetaCertRole: role}
				if role == "admin" {
					meta[apis.MetaPermissionAdmin] = "true"
				}
				c.Set(ContextKeyCertMeta, meta)
			})
			r.GET("/keys", s.handlePublicKeys)
			r.POST("/keys", s.handlePublicKeyCreate)
			r.DELETE("/keys", s.handlePublicKeyDelete)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(method, "/keys", strings.NewReader(`{"user":"alice","public_key":"key"}`))
			req.Header.Set("If-Match", "test")
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			if role == "admin" {
				if method == http.MethodPost {
					if w.Code != http.StatusBadRequest || store.calls != 0 {
						t.Fatal("invalid create reached storage")
					}
					continue
				}
				want := http.StatusOK
				if method == http.MethodDelete {
					want = http.StatusNoContent
				}
				if w.Code != want || store.calls != 1 {
					t.Fatalf("admin %s denied: %d", method, w.Code)
				}
			} else if w.Code != http.StatusForbidden || store.calls != 0 {
				t.Fatalf("%s accessed %s", role, method)
			}
		}
	}
}

type fakeRevocations struct {
	revoked bool
	err     error
	adds    int
}

func (f *fakeRevocations) IsCertificateRevoked(context.Context, string, string, string) (bool, error) {
	return f.revoked, f.err
}
func (f *fakeRevocations) AddRevokedCertificate(context.Context, *db.RevokedCertificateModel) error {
	f.adds++
	return f.err
}

func TestRevocationOutageDeniesAndRecoversWithoutNegativeCache(t *testing.T) {
	s := NewServer(DefaultConfig())
	store := &fakeRevocations{err: errors.New("database unavailable")}
	s.rcStore = store
	if !s.checkCertRevoked(context.Background(), "ssh", "1", "key") {
		t.Fatal("outage allowed SSH certificate")
	}
	store.err = nil
	if s.checkCertRevoked(context.Background(), "ssh", "1", "key") {
		t.Fatal("outage cached as revocation")
	}
	store.revoked = true
	if !s.checkCertRevoked(context.Background(), "ssh", "1", "key") {
		t.Fatal("negative cache hid revocation")
	}
	store.err = errors.New("private database error")
	r := gin.New()
	r.GET("/check", s.handleCertCheck, func(c *gin.Context) { c.Status(http.StatusOK) })
	req := httptest.NewRequest(http.MethodGet, "/check", nil)
	req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{SerialNumber: big.NewInt(1)}}}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "private") {
		t.Fatalf("HTTP outage misclassified: %d %s", w.Code, w.Body.String())
	}
}

func TestRevokeRequiresDurableStoreAndReturnsSuccess(t *testing.T) {
	for _, withStore := range []bool{false, true} {
		s := NewServer(DefaultConfig())
		store := &fakeRevocations{}
		if withStore {
			s.rcStore = store
		}
		r := gin.New()
		r.POST("/revoke", func(c *gin.Context) {
			c.Set(ContextKeyCertMeta, map[string]string{apis.MetaCertRole: "admin", apis.MetaPermissionAdmin: "true"})
		}, s.handleCertificateRevocation)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/revoke", strings.NewReader(`{"certificate":{"type":"x509","serialNumber":"12"},"subjectMatch":{"mode":"any"}}`))
		req.Header.Set("If-Match", "test")
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if withStore {
			if w.Code != http.StatusOK || store.adds != 1 {
				t.Fatal("durable revocation did not succeed")
			}
		} else if w.Code != http.StatusServiceUnavailable {
			t.Fatal("memory-only revocation accepted")
		}
	}
}
