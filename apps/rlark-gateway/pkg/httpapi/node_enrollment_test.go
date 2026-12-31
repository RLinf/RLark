package httpapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/configs"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

type nodeSignerFunc func(context.Context, apis.NodeServiceIdentity, string) (NodeServiceCredential, error)

func (f nodeSignerFunc) Sign(ctx context.Context, identity apis.NodeServiceIdentity, id, uid string) (NodeServiceCredential, error) {
	return f(ctx, identity, id)
}

func enrollmentTestScope() *v1alpha1.Cluster {
	return &v1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "scope-name", UID: "cluster-uid", ResourceVersion: "1", Labels: map[string]string{tenant.IDLabel: "default"}},
		Spec:       v1alpha1.ClusterSpec{AgentNamespace: "rlark-lab", ManagementMode: v1alpha1.ClusterManagementModeNodeOnly},
	}
}

func enrollmentTestGateway(objects ...runtime.Object) *Gateway {
	g := NewGateway(Config{ServerAddress: "https://server.example:8443", JWTTokenTTL: time.Hour,
		KubeClientConfig: configs.KubernetesClientConfig{Namespace: "management"}})
	g.kubeClient = clientset.NewSimpleClientset(objects...)
	g.rawClient = fake.NewSimpleClientset()
	g.jwtSigningKey = []byte("01234567890123456789012345678901")
	return g
}

func enrollmentPOST(t *testing.T, g *Gateway, path, body, role string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	g.RegisterRoutes(router)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-Id", "attempt-correlation")
	if role != "" {
		token, _, err := g.issueJWT("u-"+role, role, role)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

const enrollmentSignBody = `{"cluster_id":"lab","cluster_uid":"cluster-uid","tenant_id":"default","node_id":"machine-a","runtime":"Docker"}`

func TestNodeEnrollmentRoutesRequireAdministrator(t *testing.T) {
	for _, path := range []string{"/api/v1/clusters", "/api/v1/clusters/node-service", "/api/v1/certificates/node-service"} {
		for role, want := range map[string]int{"": http.StatusUnauthorized, "user": http.StatusForbidden} {
			g := enrollmentTestGateway()
			w := enrollmentPOST(t, g, path, `{}`, role)
			require.Equal(t, want, w.Code, w.Body.String())
			require.Empty(t, g.kubeClient.(*clientset.Clientset).Actions())
		}
	}
}

func TestCreateClusterModesWithoutCredentialEffects(t *testing.T) {
	for _, mode := range []string{"ClusterAgent", "NodeOnly"} {
		t.Run(mode, func(t *testing.T) {
			g := enrollmentTestGateway()
			client := g.kubeClient.(*clientset.Clientset)
			client.PrependReactor("create", "clusters", func(a k8stesting.Action) (bool, runtime.Object, error) {
				obj := a.(k8stesting.CreateAction).GetObject().(*v1alpha1.Cluster).DeepCopy()
				obj.UID = "new-cluster"
				require.NoError(t, client.Tracker().Create(v1alpha1.SchemeGroupVersion.WithResource("clusters"), obj, ""))
				return true, obj, nil
			})
			body := fmt.Sprintf(`{"cluster_id":"lab","tenant_id":"default","management_mode":%q}`, mode)
			w := enrollmentPOST(t, g, "/api/v1/clusters", body, "admin")
			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			obj, err := client.RlinfV1alpha1().Clusters().Get(context.Background(), "rlark-lab", metav1.GetOptions{})
			require.NoError(t, err)
			require.Equal(t, mode, string(obj.Spec.ManagementMode))
			require.Equal(t, "default", tenant.IDOf(obj))
			require.Equal(t, "u-admin", obj.Annotations[tenant.CreatedByAnnotation])
			require.Equal(t, "admin", obj.Annotations[tenant.CreatedByUsernameAnnotation])
			for _, a := range client.Actions() {
				require.Equal(t, "clusters", a.GetResource().Resource)
			}
			require.Empty(t, g.rawClient.(*fake.Clientset).Actions())
			require.Equal(t, http.StatusConflict, enrollmentPOST(t, g, "/api/v1/clusters", body, "admin").Code)
		})
	}
}

func TestCreateClusterValidationAndUncertainRecovery(t *testing.T) {
	for _, body := range []string{`{}`, `{"cluster_id":"lab","tenant_id":"default","management_mode":"Docker"}`, `{"cluster_id":"lab","tenant_id":"default","management_mode":""}`, `{"cluster_id":"lab","tenant_id":"default","management_mode":"ClusterAgent","sign":true}`, `{"cluster_id":"BAD","tenant_id":"default","management_mode":"ClusterAgent"}`} {
		g := enrollmentTestGateway()
		require.Equal(t, http.StatusBadRequest, enrollmentPOST(t, g, "/api/v1/clusters", body, "admin").Code)
		require.Empty(t, g.kubeClient.(*clientset.Clientset).Actions())
	}
	g := enrollmentTestGateway()
	client := g.kubeClient.(*clientset.Clientset)
	client.PrependReactor("create", "clusters", func(a k8stesting.Action) (bool, runtime.Object, error) {
		obj := a.(k8stesting.CreateAction).GetObject().(*v1alpha1.Cluster).DeepCopy()
		obj.UID = "created-before-response-loss"
		require.NoError(t, client.Tracker().Create(v1alpha1.SchemeGroupVersion.WithResource("clusters"), obj, ""))
		return true, nil, apierrors.NewTimeoutError("response lost", 1)
	})
	body := `{"cluster_id":"lab","tenant_id":"default","management_mode":"ClusterAgent"}`
	require.NotEqual(t, http.StatusCreated, enrollmentPOST(t, g, "/api/v1/clusters", body, "admin").Code)
	require.Equal(t, http.StatusConflict, enrollmentPOST(t, g, "/api/v1/clusters", body, "admin").Code)
	for _, a := range client.Actions() {
		require.NotEqual(t, "delete", a.GetVerb())
	}
	require.Empty(t, g.rawClient.(*fake.Clientset).Actions())
}

func TestCreateNodeOnlyScopeDoesNotPrecreateNodeOrNamespace(t *testing.T) {
	g := enrollmentTestGateway()
	client := g.kubeClient.(*clientset.Clientset)
	client.PrependReactor("create", "clusters", func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj := action.(k8stesting.CreateAction).GetObject().(*v1alpha1.Cluster).DeepCopy()
		obj.UID, obj.ResourceVersion = "created-uid", "1"
		require.NoError(t, client.Tracker().Create(v1alpha1.SchemeGroupVersion.WithResource("clusters"), obj, ""))
		return true, obj, nil
	})
	w := enrollmentPOST(t, g, "/api/v1/clusters/node-service", `{"cluster_id":"lab","tenant_id":"default"}`, "admin")
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var body struct {
		Data ClusterInfo `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, types.UID("created-uid"), body.Data.UID)
	require.Equal(t, "rlark-lab", body.Data.AgentNamespace)
	require.Equal(t, "default", body.Data.TenantID)
	require.True(t, body.Data.NodeServiceOnly)
	created, err := client.RlinfV1alpha1().Clusters().Get(context.Background(), "rlark-lab", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, "u-admin", created.Annotations[tenant.CreatedByAnnotation])
	require.Equal(t, "admin", created.Annotations[tenant.CreatedByUsernameAnnotation])
	for _, action := range client.Actions() {
		require.Equal(t, "clusters", action.GetResource().Resource)
	}
	require.Empty(t, g.rawClient.(*fake.Clientset).Actions())
	w = enrollmentPOST(t, g, "/api/v1/clusters/node-service", `{"cluster_id":"lab","tenant_id":"default"}`, "admin")
	require.Equal(t, http.StatusConflict, w.Code)
}

func TestScopeCreationRejectsInvalidAndExistingObjects(t *testing.T) {
	for _, body := range []string{`{}`, `null`, `{"cluster_id":"lab","tenant_id":""}`,
		`{"cluster_id":"BAD","tenant_id":"default"}`, `{"cluster_id":"lab","tenant_id":"bad tenant"}`,
		`{"cluster_id":"lab","tenant_id":"default","managementMode":"ClusterAgent"}`, `{} {}`, strings.Repeat("x", 8193)} {
		g := enrollmentTestGateway()
		w := enrollmentPOST(t, g, "/api/v1/clusters/node-service", body, "admin")
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Empty(t, g.kubeClient.(*clientset.Clientset).Actions())
	}
	for _, modify := range []func(*v1alpha1.Cluster){
		func(c *v1alpha1.Cluster) { c.Spec.ManagementMode = v1alpha1.ClusterManagementModeClusterAgent },
		func(c *v1alpha1.Cluster) { c.Labels[tenant.IDLabel] = "foreign" },
		func(c *v1alpha1.Cluster) { c.Name = "rlark-lab"; c.Spec.AgentNamespace = "another-scope" },
	} {
		scope := enrollmentTestScope()
		modify(scope)
		g := enrollmentTestGateway(scope)
		w := enrollmentPOST(t, g, "/api/v1/clusters/node-service", `{"cluster_id":"lab","tenant_id":"default"}`, "admin")
		require.Equal(t, http.StatusConflict, w.Code)
		for _, a := range g.kubeClient.(*clientset.Clientset).Actions() {
			require.Equal(t, "list", a.GetVerb())
		}
	}
}

func TestScopeCreationRechecksConcurrentClaimsWithoutRollback(t *testing.T) {
	g := enrollmentTestGateway()
	client := g.kubeClient.(*clientset.Clientset)
	client.PrependReactor("create", "clusters", func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj := action.(k8stesting.CreateAction).GetObject().(*v1alpha1.Cluster).DeepCopy()
		obj.UID = "new"
		other := obj.DeepCopy()
		other.Name, other.UID = "concurrent", "other"
		for _, c := range []*v1alpha1.Cluster{obj, other} {
			require.NoError(t, client.Tracker().Create(v1alpha1.SchemeGroupVersion.WithResource("clusters"), c, ""))
		}
		return true, obj, nil
	})
	w := enrollmentPOST(t, g, "/api/v1/clusters/node-service", `{"cluster_id":"lab","tenant_id":"default"}`, "admin")
	require.Equal(t, http.StatusConflict, w.Code)
	for _, a := range client.Actions() {
		require.NotEqual(t, "delete", a.GetVerb())
	}
}

func enrollmentTestCredential(t *testing.T, identity apis.NodeServiceIdentity, extra map[string]string) (NodeServiceCredential, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	root := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign}
	rootDER, err := x509.CreateCertificate(rand.Reader, root, root, &key.PublicKey, key)
	require.NoError(t, err)
	root, err = x509.ParseCertificate(rootDER)
	require.NoError(t, err)
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}
	meta := map[string]string{apis.MetaCertRole: apis.NodeServiceRole, apis.MetaAgentID: identity.ClusterID,
		apis.MetaNodeID: identity.NodeID, apis.MetaNodeRuntime: string(identity.Runtime), apis.MetaNodeTenantID: identity.TenantID}
	for k, v := range extra {
		meta[k] = v
	}
	cert.SetX509CertMeta(leaf, meta)
	der, err := x509.CreateCertificate(rand.Reader, leaf, root, &leafKey.PublicKey, key)
	require.NoError(t, err)
	privateDER, err := x509.MarshalPKCS8PrivateKey(leafKey)
	require.NoError(t, err)
	return NodeServiceCredential{CertPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		KeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER})), SerialNumber: "2"}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER})
}

func prepareEnrollmentSigning(t *testing.T, g *Gateway, identity apis.NodeServiceIdentity) NodeServiceCredential {
	t.Helper()
	credential, ca := enrollmentTestCredential(t, identity, nil)
	_, tlsCA := enrollmentTestCredential(t, identity, nil)
	for name, pem := range map[string][]byte{common.TLSCASecretName: tlsCA, common.ClientCASecretName: ca} {
		_, err := g.rawClient.CoreV1().Secrets("management").Create(context.Background(), &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "management"}, Data: map[string][]byte{"ca.crt": pem},
		}, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	g.rawClient.(*fake.Clientset).ClearActions()
	return credential
}

func TestScopedSigningDeliversOnlyCurrentResponse(t *testing.T) {
	for _, kind := range []v1alpha1.AgentType{v1alpha1.AgentTypeDocker, v1alpha1.AgentTypeRaw} {
		t.Run(string(kind), func(t *testing.T) {
			g := enrollmentTestGateway(enrollmentTestScope())
			identity, err := enrollmentIdentity("lab", "default", "machine-a", kind)
			require.NoError(t, err)
			credential := prepareEnrollmentSigning(t, g, identity)
			calls := 0
			g.SetNodeServiceSigner(nodeSignerFunc(func(ctx context.Context, got apis.NodeServiceIdentity, id string) (NodeServiceCredential, error) {
				calls++
				require.Equal(t, identity, got)
				require.Equal(t, "attempt-correlation", id)
				_, ok := ctx.Deadline()
				require.True(t, ok)
				return credential, nil
			}))
			body := strings.ReplaceAll(enrollmentSignBody, "Docker", string(kind))
			w := enrollmentPOST(t, g, "/api/v1/certificates/node-service", body, "admin")
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, 1, calls)
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			var response signNodeServiceCertResponse
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
			require.Equal(t, credential.KeyPEM, response.NodeKey)
			tlsCA, err := g.rawClient.CoreV1().Secrets("management").Get(context.Background(), common.TLSCASecretName, metav1.GetOptions{})
			require.NoError(t, err)
			require.Equal(t, string(tlsCA.Data["ca.crt"]), response.CACert)
			require.Equal(t, "https://server.example:8443", response.ServerAddr)
			for _, a := range g.rawClient.(*fake.Clientset).Actions() {
				require.Equal(t, "get", a.GetVerb())
			}
			for _, a := range g.kubeClient.(*clientset.Clientset).Actions() {
				require.Contains(t, []string{"get", "list"}, a.GetVerb())
			}
			w = enrollmentPOST(t, g, "/api/v1/certificates/node-service", body, "admin")
			require.Equal(t, http.StatusOK, w.Code)
			require.Equal(t, 2, calls, "correlation ID must not imply deduplication")
		})
	}
}

func TestSigningRejectsScopeChangesBeforeCallingSigner(t *testing.T) {
	for name, change := range map[string]func(*v1alpha1.Cluster){
		"uid":      func(c *v1alpha1.Cluster) { c.UID = "replacement" },
		"tenant":   func(c *v1alpha1.Cluster) { c.Labels[tenant.IDLabel] = "other" },
		"mode":     func(c *v1alpha1.Cluster) { c.Spec.ManagementMode = "" },
		"delisted": func(c *v1alpha1.Cluster) { c.Spec.Delisted = true },
		"deleting": func(c *v1alpha1.Cluster) { now := metav1.Now(); c.DeletionTimestamp = &now },
	} {
		t.Run(name, func(t *testing.T) {
			scope := enrollmentTestScope()
			change(scope)
			g := enrollmentTestGateway(scope)
			g.SetNodeServiceSigner(nodeSignerFunc(func(context.Context, apis.NodeServiceIdentity, string) (NodeServiceCredential, error) {
				t.Fatal("must not sign")
				return NodeServiceCredential{}, nil
			}))
			w := enrollmentPOST(t, g, "/api/v1/certificates/node-service", enrollmentSignBody, "admin")
			require.Equal(t, http.StatusConflict, w.Code)
		})
	}
	for _, objects := range [][]runtime.Object{nil, {enrollmentTestScope(), &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "duplicate"}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "rlark-lab"}}}} {
		g := enrollmentTestGateway(objects...)
		g.SetNodeServiceSigner(nodeSignerFunc(func(context.Context, apis.NodeServiceIdentity, string) (NodeServiceCredential, error) {
			t.Fatal("must not sign")
			return NodeServiceCredential{}, nil
		}))
		require.Equal(t, http.StatusConflict, enrollmentPOST(t, g, "/api/v1/certificates/node-service", enrollmentSignBody, "admin").Code)
	}
}

func TestSigningPostCheckAndFailureNeverExposeCredentials(t *testing.T) {
	for _, mode := range []string{"scope-replaced", "delisted", "unavailable", "timeout", "invalid-key", "signer-rejected"} {
		t.Run(mode, func(t *testing.T) {
			g := enrollmentTestGateway(enrollmentTestScope())
			identity, _ := enrollmentIdentity("lab", "default", "machine-a", v1alpha1.AgentTypeDocker)
			credential := prepareEnrollmentSigning(t, g, identity)
			calls := 0
			g.SetNodeServiceSigner(nodeSignerFunc(func(context.Context, apis.NodeServiceIdentity, string) (NodeServiceCredential, error) {
				calls++
				switch mode {
				case "scope-replaced", "delisted":
					s := enrollmentTestScope()
					if mode == "scope-replaced" {
						s.UID = "new"
					} else {
						s.Spec.Delisted = true
					}
					_, err := g.kubeClient.RlinfV1alpha1().Clusters().Update(context.Background(), s, metav1.UpdateOptions{})
					require.NoError(t, err)
				case "unavailable":
					g.kubeClient.(*clientset.Clientset).PrependReactor("list", "clusters", func(k8stesting.Action) (bool, runtime.Object, error) {
						return true, nil, apierrors.NewServiceUnavailable("private upstream detail")
					})
				case "timeout":
					return NodeServiceCredential{}, context.DeadlineExceeded
				case "invalid-key":
					credential.KeyPEM = "SECRET-KEY-IN-ERROR"
				case "signer-rejected":
					return NodeServiceCredential{}, errNodeSigningRejected
				}
				return credential, nil
			}))
			w := enrollmentPOST(t, g, "/api/v1/certificates/node-service", enrollmentSignBody, "admin")
			require.GreaterOrEqual(t, w.Code, 400)
			require.Equal(t, 1, calls)
			require.NotContains(t, w.Body.String(), credential.CertPEM)
			require.NotContains(t, w.Body.String(), "PRIVATE KEY")
			require.NotContains(t, w.Body.String(), "SECRET-KEY")
			require.NotContains(t, w.Body.String(), "private upstream detail")
			want := "Unconfirmed"
			if mode == "signer-rejected" {
				want = "Rejected"
			}
			require.Contains(t, w.Body.String(), want)
		})
	}
}

func TestSigningInvalidPayloadDoesNotReadOrSign(t *testing.T) {
	for _, body := range []string{`{}`, `null`, strings.Replace(enrollmentSignBody, `"cluster-uid"`, `""`, 1),
		strings.Replace(enrollmentSignBody, `"Docker"`, `"Kubernetes"`, 1), strings.Replace(enrollmentSignBody, `"machine-a"`, `" machine-a "`, 1),
		strings.TrimSuffix(enrollmentSignBody, "}") + `,"role":"agent"}`, enrollmentSignBody + ` {}`} {
		g := enrollmentTestGateway(enrollmentTestScope())
		g.SetNodeServiceSigner(nodeSignerFunc(func(context.Context, apis.NodeServiceIdentity, string) (NodeServiceCredential, error) {
			t.Fatal("must not sign")
			return NodeServiceCredential{}, nil
		}))
		w := enrollmentPOST(t, g, "/api/v1/certificates/node-service", body, "admin")
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Empty(t, g.kubeClient.(*clientset.Clientset).Actions())
	}
}

func TestNodeServiceCredentialRejectsExtraPrivilegesAndWrongIdentity(t *testing.T) {
	identity, _ := enrollmentIdentity("lab", "default", "machine-a", v1alpha1.AgentTypeDocker)
	for _, extra := range []map[string]string{{apis.MetaCertRole: "agent"}, {apis.MetaNodeTenantID: "other"}, {apis.MetaNodeID: "another"}, {apis.MetaNamespace: "rlark-lab"}} {
		credential, ca := enrollmentTestCredential(t, identity, extra)
		require.Error(t, validateNodeServiceCredential(&credential, ca, identity))
	}
	credential, ca := enrollmentTestCredential(t, identity, nil)
	credential.SerialNumber = "different"
	require.Error(t, validateNodeServiceCredential(&credential, ca, identity))
	credential, _ = enrollmentTestCredential(t, identity, nil)
	require.Error(t, validateNodeServiceCredential(&credential, []byte("bad CA"), identity))
}

func enrollmentTestNode(scope *v1alpha1.Cluster) *v1alpha1.Node {
	digest := sha256.Sum256([]byte("machine-a"))
	node := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{
		Name: "node-" + hex.EncodeToString(digest[:]), Namespace: scope.Spec.AgentNamespace, UID: "node-uid",
		Labels:          map[string]string{tenant.IDLabel: "default"},
		OwnerReferences: []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Cluster", Name: scope.Name, UID: scope.UID}},
	}}
	node.Spec.Identity.ID = "machine-a"
	node.Spec.Runtime.Type = v1alpha1.AgentTypeDocker
	return node
}

func TestSigningExistingNodeRequiresExactOwnership(t *testing.T) {
	for name, change := range map[string]func(*v1alpha1.Node){
		"valid":           func(*v1alpha1.Node) {},
		"missing-uid":     func(n *v1alpha1.Node) { n.UID = "" },
		"identity":        func(n *v1alpha1.Node) { n.Spec.Identity.ID = "other" },
		"runtime":         func(n *v1alpha1.Node) { n.Spec.Runtime.Type = v1alpha1.AgentTypeRaw },
		"tenant":          func(n *v1alpha1.Node) { n.Labels[tenant.IDLabel] = "other" },
		"ownerless":       func(n *v1alpha1.Node) { n.OwnerReferences = nil },
		"owner-uid":       func(n *v1alpha1.Node) { n.OwnerReferences[0].UID = "old-cluster" },
		"owner-name":      func(n *v1alpha1.Node) { n.OwnerReferences[0].Name = "other" },
		"owner-kind":      func(n *v1alpha1.Node) { n.OwnerReferences[0].Kind = "Domain" },
		"owner-version":   func(n *v1alpha1.Node) { n.OwnerReferences[0].APIVersion = "unknown/v1" },
		"multiple-owners": func(n *v1alpha1.Node) { n.OwnerReferences = append(n.OwnerReferences, n.OwnerReferences[0]) },
		"deleting":        func(n *v1alpha1.Node) { now := metav1.Now(); n.DeletionTimestamp = &now },
	} {
		t.Run(name, func(t *testing.T) {
			scope := enrollmentTestScope()
			node := enrollmentTestNode(scope)
			change(node)
			g := enrollmentTestGateway(scope, node)
			identity, _ := enrollmentIdentity("lab", "default", "machine-a", v1alpha1.AgentTypeDocker)
			credential := prepareEnrollmentSigning(t, g, identity)
			calls := 0
			g.SetNodeServiceSigner(nodeSignerFunc(func(context.Context, apis.NodeServiceIdentity, string) (NodeServiceCredential, error) {
				calls++
				return credential, nil
			}))
			w := enrollmentPOST(t, g, "/api/v1/certificates/node-service", enrollmentSignBody, "admin")
			if name == "valid" {
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				require.Equal(t, 1, calls)
			} else {
				require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
				require.Zero(t, calls)
			}
			for _, a := range g.kubeClient.(*clientset.Clientset).Actions() {
				require.Contains(t, []string{"get", "list"}, a.GetVerb())
			}
		})
	}
}

func TestSigningRejectsNodeInstanceChangesDuringCall(t *testing.T) {
	for _, mode := range []string{"appeared", "disappeared", "replaced"} {
		t.Run(mode, func(t *testing.T) {
			scope := enrollmentTestScope()
			node := enrollmentTestNode(scope)
			objects := []runtime.Object{scope}
			if mode != "appeared" {
				objects = append(objects, node)
			}
			g := enrollmentTestGateway(objects...)
			identity, _ := enrollmentIdentity("lab", "default", "machine-a", v1alpha1.AgentTypeDocker)
			credential := prepareEnrollmentSigning(t, g, identity)
			calls := 0
			g.SetNodeServiceSigner(nodeSignerFunc(func(context.Context, apis.NodeServiceIdentity, string) (NodeServiceCredential, error) {
				calls++
				nodes := g.kubeClient.RlinfV1alpha1().Nodes(node.Namespace)
				switch mode {
				case "appeared":
					_, err := nodes.Create(context.Background(), node, metav1.CreateOptions{})
					require.NoError(t, err)
				case "disappeared":
					require.NoError(t, nodes.Delete(context.Background(), node.Name, metav1.DeleteOptions{}))
				case "replaced":
					node.UID = "replacement-node"
					_, err := nodes.Update(context.Background(), node, metav1.UpdateOptions{})
					require.NoError(t, err)
				}
				return credential, nil
			}))
			w := enrollmentPOST(t, g, "/api/v1/certificates/node-service", enrollmentSignBody, "admin")
			require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
			require.Equal(t, 1, calls)
			require.Contains(t, w.Body.String(), "Unconfirmed")
			require.NotContains(t, w.Body.String(), "PRIVATE KEY")
		})
	}
}

func TestScopeCreationUncertainResponseCanBeObservedAfterRestart(t *testing.T) {
	g := enrollmentTestGateway()
	client := g.kubeClient.(*clientset.Clientset)
	client.PrependReactor("create", "clusters", func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj := action.(k8stesting.CreateAction).GetObject().(*v1alpha1.Cluster).DeepCopy()
		obj.UID = "persisted"
		require.NoError(t, client.Tracker().Create(v1alpha1.SchemeGroupVersion.WithResource("clusters"), obj, ""))
		return true, nil, apierrors.NewServiceUnavailable("response lost")
	})
	w := enrollmentPOST(t, g, "/api/v1/clusters/node-service", `{"cluster_id":"lab","tenant_id":"default"}`, "admin")
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	// A fresh Gateway has no local receipt or recovery action; current API state
	// prevents a second create and can be selected for the explicit next step.
	fresh := enrollmentTestGateway()
	fresh.kubeClient = client
	client.ClearActions()
	w = enrollmentPOST(t, fresh, "/api/v1/clusters/node-service", `{"cluster_id":"lab","tenant_id":"default"}`, "admin")
	require.Equal(t, http.StatusConflict, w.Code)
	for _, a := range client.Actions() {
		require.Equal(t, "list", a.GetVerb())
	}
	identity, _ := enrollmentIdentity("lab", "default", "machine-a", v1alpha1.AgentTypeDocker)
	scope, err := fresh.enrollmentScope(context.Background(), identity, "persisted")
	require.NoError(t, err)
	require.Equal(t, "rlark-lab", scope.Name)
}

func TestConcurrentExplicitSigningRequestsAreNotDeduplicated(t *testing.T) {
	g := enrollmentTestGateway(enrollmentTestScope())
	identity, _ := enrollmentIdentity("lab", "default", "machine-a", v1alpha1.AgentTypeDocker)
	credential := prepareEnrollmentSigning(t, g, identity)
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	g.SetNodeServiceSigner(nodeSignerFunc(func(ctx context.Context, _ apis.NodeServiceIdentity, _ string) (NodeServiceCredential, error) {
		entered <- struct{}{}
		select {
		case <-release:
			return credential, nil
		case <-ctx.Done():
			return NodeServiceCredential{}, ctx.Err()
		}
	}))
	gin.SetMode(gin.TestMode)
	router := gin.New()
	g.RegisterRoutes(router)
	token, _, err := g.issueJWT("u-admin", "admin", "admin")
	require.NoError(t, err)
	var wg sync.WaitGroup
	responses := make([]*httptest.ResponseRecorder, 2)
	for i := range responses {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/certificates/node-service", strings.NewReader(enrollmentSignBody))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("X-Request-Id", "same-correlation")
			responses[i] = httptest.NewRecorder()
			router.ServeHTTP(responses[i], req)
		}(i)
	}
	for range 2 {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			close(release)
			wg.Wait()
			t.Fatal("both explicit attempts must reach the signer")
		}
	}
	close(release)
	wg.Wait()
	for _, w := range responses {
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}
}

func TestSigningMissingDependenciesNeverCallsSigner(t *testing.T) {
	for _, mode := range []string{"management", "raw-client", "signer", "origin", "missing-ca", "invalid-ca", "missing-client-ca", "invalid-client-ca", "api-denied"} {
		t.Run(mode, func(t *testing.T) {
			g := enrollmentTestGateway(enrollmentTestScope())
			g.SetNodeServiceSigner(nodeSignerFunc(func(context.Context, apis.NodeServiceIdentity, string) (NodeServiceCredential, error) {
				t.Fatal("must not sign")
				return NodeServiceCredential{}, nil
			}))
			switch mode {
			case "management":
				g.kubeClient = nil
			case "raw-client":
				g.rawClient = nil
			case "signer":
				g.SetNodeServiceSigner(nil)
			case "origin":
				g.config.ServerAddress = "http://server.example"
			case "invalid-ca":
				_, err := g.rawClient.CoreV1().Secrets("management").Create(context.Background(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: common.TLSCASecretName, Namespace: "management"}, Data: map[string][]byte{"ca.crt": []byte("invalid")}}, metav1.CreateOptions{})
				require.NoError(t, err)
			case "missing-client-ca", "invalid-client-ca":
				identity, err := enrollmentIdentity("lab", "default", "machine-a", v1alpha1.AgentTypeDocker)
				require.NoError(t, err)
				prepareEnrollmentSigning(t, g, identity)
				if mode == "missing-client-ca" {
					require.NoError(t, g.rawClient.CoreV1().Secrets("management").Delete(context.Background(), common.ClientCASecretName, metav1.DeleteOptions{}))
				} else {
					secret, err := g.rawClient.CoreV1().Secrets("management").Get(context.Background(), common.ClientCASecretName, metav1.GetOptions{})
					require.NoError(t, err)
					secret.Data["ca.crt"] = []byte("invalid")
					_, err = g.rawClient.CoreV1().Secrets("management").Update(context.Background(), secret, metav1.UpdateOptions{})
					require.NoError(t, err)
				}
			case "api-denied":
				g.kubeClient.(*clientset.Clientset).PrependReactor("list", "clusters", func(k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, apierrors.NewForbidden(v1alpha1.Resource("clusters"), "", nil)
				})
			}
			want := http.StatusServiceUnavailable
			if mode == "missing-ca" || mode == "missing-client-ca" {
				want = http.StatusNotFound
			}
			if mode == "api-denied" {
				want = http.StatusForbidden
			}
			w := enrollmentPOST(t, g, "/api/v1/certificates/node-service", enrollmentSignBody, "admin")
			require.Equal(t, want, w.Code, w.Body.String())
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		})
	}
}
