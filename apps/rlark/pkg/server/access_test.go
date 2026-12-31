package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	v1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func (f *fakeRevocations) RevokedSubjects(_ context.Context, _ string, serials []string) (map[[2]string]bool, error) {
	result := make(map[[2]string]bool)
	if f.revoked {
		result[[2]string{serials[0], ""}] = true
	}
	return result, f.err
}

func TestAccessCredentialLifecycle(t *testing.T) {
	ctx := context.Background()
	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	for _, mode := range []v1.ClusterManagementMode{"", v1.ClusterManagementModeNodeOnly} {
		t.Run(string(mode), func(t *testing.T) {
			s := NewServer(DefaultConfig())
			s.ca = []cert.Data{*ca}
			kube := fake.NewSimpleClientset()
			s.kubeClient = kube
			scope := &v1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "scope", UID: "uid"}, Spec: v1.ClusterSpec{AgentNamespace: "rlark-lab", ManagementMode: mode}}
			s.rlarkClient = clientset.NewSimpleClientset(scope)
			q := security.AccessQuery{ClusterID: "lab", AccessScope: security.AccessScope{TenantID: "default", ClusterUID: "uid"}}
			in := security.CertificateIssue{Scope: &q.AccessScope, Profile: "agent", Agent: &security.AgentCertificate{ClusterID: "lab"}}
			ns := s.config.KubeClientConfig.DefaultNamespace()
			if mode == "" {
				identity, err := s.issuanceIdentity(in)
				require.NoError(t, err)
				old, err := cert.SignIdentity(ca, identity)
				require.NoError(t, err)
				_, err = s.kubeClient.CoreV1().Secrets(ns).Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "rlark-agent-cert-lab", Labels: map[string]string{common.AgentCertLabelKey: common.AgentCertLabelValue}, Annotations: map[string]string{"rlark.io/cluster-id": "lab"}}, Data: map[string][]byte{"tls.crt": old.CertPEM, "tls.key": old.KeyPEM, "ca.crt": ca.CertPEM}}, metav1.CreateOptions{})
				require.NoError(t, err)
			} else {
				in = security.CertificateIssue{Scope: &q.AccessScope, Profile: "node-service", Node: &security.NodeCertificate{ClusterID: "lab", NodeID: "node-a", Runtime: "Raw"}}
			}
			call := func(body any, id string, sign bool) *httptest.ResponseRecorder {
				data, err := json.Marshal(body)
				require.NoError(t, err)
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest("POST", "/", bytes.NewReader(data))
				c.Request.Header.Set("Content-Type", "application/json")
				c.Set(ContextKeyCertMeta, map[string]string{apis.MetaCertRole: "admin", apis.MetaPermissionAdmin: "true"})
				if id != "" {
					c.Params = gin.Params{{Key: "id", Value: id}}
				}
				if sign {
					s.handleIssueCertificate(c)
				} else {
					s.handleAccessCredentials(c)
				}
				return w
			}
			if in.Node != nil {
				in.Node.TenantID = "other"
				require.Equal(t, 409, call(in, "", true).Code)
				in.Node.TenantID = ""
			}
			for i := 0; i < 2; i++ {
				if i == 1 && in.Node != nil {
					in.Node.TenantID = "default"
				}
				w := call(in, "", true)
				require.Equal(t, 200, w.Code)
			}
			maps, err := s.kubeClient.CoreV1().ConfigMaps(ns).List(ctx, metav1.ListOptions{})
			require.NoError(t, err)
			require.Len(t, maps.Items, 2)
			for _, cm := range maps.Items {
				require.NotContains(t, cm.Data["record"], "PRIVATE KEY")
			}
			w := call(q, "", false)
			require.Equal(t, 200, w.Code, w.Body.String())
			require.NotContains(t, w.Body.String(), "PEM")
			require.NotContains(t, w.Body.String(), "PRIVATE KEY")
			var page struct {
				Items []security.AccessCredential `json:"items"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
			if mode == "" {
				require.Len(t, page.Items, 3)
				require.True(t, page.Items[0].Legacy)
				require.Empty(t, page.Items[0].ClusterUID)
				require.True(t, page.Items[0].IssuedAt.IsZero())
				require.False(t, page.Items[1].Material)
				fail := true
				kube.PrependReactor("get", "secrets", func(action ktesting.Action) (bool, runtime.Object, error) {
					if action.(ktesting.GetAction).GetName() != q.AgentMaterialName() {
						return false, nil, nil
					}
					if fail {
						return true, nil, errors.New("storage unavailable")
					}
					return true, &corev1.Secret{}, nil
				})
				require.Equal(t, 503, call(q, "", false).Code)
				fail = false
				require.Equal(t, 409, call(q, "", false).Code)
			} else {
				require.Len(t, page.Items, 2)
				require.Equal(t, "node-a", page.Items[0].NodeID)
			}
			r := page.Items[1]
			require.Equal(t, "unknown", r.Status)
			require.Equal(t, 503, call(q, r.ID, false).Code)
			store := &fakeRevocations{}
			s.rcStore = store
			for _, item := range page.Items {
				require.Equal(t, 200, call(q, item.ID, false).Code)
			}
			require.Equal(t, len(page.Items), store.adds)
			status := func() string {
				items := []security.AccessCredential{r}
				s.accessStatuses(ctx, items)
				return items[0].Status
			}
			require.Equal(t, "valid", status())
			store.revoked = true
			require.Equal(t, "revoked", status())
			store.err = errors.New("offline")
			if in.Node != nil {
				w := call(q, "", false)
				require.Equal(t, 200, w.Code)
				require.Contains(t, w.Body.String(), `"can_revoke":true`)
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
				require.Equal(t, "unknown", page.Items[0].Status)
			}
			require.Equal(t, "unknown", status())
			r.ExpiresAt = time.Now().Add(-time.Hour)
			require.Equal(t, "expired", status())
			q.ClusterUID = "replacement"
			require.Equal(t, 409, call(q, r.ID, false).Code)
			require.Equal(t, 409, call(in, "", true).Code)
			require.Equal(t, len(page.Items), store.adds)
		})
	}
}
