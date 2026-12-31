package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/stretchr/testify/require"
)

type nodeSigningTransportFunc func(*http.Request) (*http.Response, error)

func (f nodeSigningTransportFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestHTTPNodeSignerUsesScopedServerProtocolAndNoRedirects(t *testing.T) {
	identity, err := enrollmentIdentity("lab", "default", "machine-a", v1alpha1.AgentTypeRaw)
	require.NoError(t, err)
	credential, _ := enrollmentTestCredential(t, identity, nil)
	calls := 0
	redirectTargetCalls := 0
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectTargetCalls++
	}))
	defer target.Close()
	redirect := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/api/core/v1/certificates/issue", r.URL.Path)
		require.Equal(t, "attempt", r.Header.Get("X-Request-Id"))
		var request security.CertificateIssue
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		require.Equal(t, security.CertificateIssue{Scope: &security.AccessScope{ClusterUID: "uid", TenantID: "default"}, Profile: apis.NodeServiceRole, Node: &security.NodeCertificate{ClusterID: "lab", TenantID: "default", NodeID: "machine-a", Runtime: "Raw"}}, request)
		if redirect {
			http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
			return
		}
		require.NoError(t, json.NewEncoder(w).Encode(security.CertificateResult{Type: "x509", CertificatePEM: credential.CertPEM, PrivateKeyPEM: credential.KeyPEM, SerialNumber: credential.SerialNumber}))
	}))
	defer srv.Close()
	signer := newHTTPNodeServiceSigner(srv.URL, srv.Client().Transport)
	got, err := signer.Sign(context.Background(), identity, "attempt", "uid")
	require.NoError(t, err)
	require.Equal(t, credential, got)
	redirect = true
	_, err = signer.Sign(context.Background(), identity, "attempt", "uid")
	require.Error(t, err)
	require.Equal(t, 2, calls)
	require.Zero(t, redirectTargetCalls)
}

func TestHTTPNodeSignerCancellationAndSizeLimits(t *testing.T) {
	identity, _ := enrollmentIdentity("lab", "default", "machine-a", v1alpha1.AgentTypeDocker)
	for _, mode := range []string{"cancel", "oversized", "malformed", "body-read-error", "rejected"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			signer := newHTTPNodeServiceSigner("https://server.example", nodeSigningTransportFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if mode == "cancel" {
					<-req.Context().Done()
					return nil, req.Context().Err()
				}
				status := http.StatusOK
				body := "broken JSON SECRET-DO-NOT-EXPOSE"
				if mode == "oversized" {
					body = strings.Repeat("x", (1<<20)+1)
				}
				if mode == "rejected" {
					status = http.StatusForbidden
				}
				reader := io.NopCloser(strings.NewReader(body))
				if mode == "body-read-error" {
					reader = io.NopCloser(nodeSigningErrorReader{})
				}
				return &http.Response{StatusCode: status, Body: reader, Header: make(http.Header)}, nil
			}))
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
			defer cancel()
			_, err := signer.Sign(ctx, identity, "attempt", "uid")
			require.Error(t, err)
			require.Equal(t, 1, calls, "must not retry")
			require.NotContains(t, err.Error(), "SECRET-DO-NOT-EXPOSE")
			if mode == "cancel" {
				require.ErrorIs(t, err, context.DeadlineExceeded)
			}
			if mode == "rejected" {
				require.ErrorIs(t, err, errNodeSigningRejected)
			}
		})
	}
}

type nodeSigningErrorReader struct{}

func (nodeSigningErrorReader) Read([]byte) (int, error) {
	return 0, io.ErrUnexpectedEOF
}

func TestHTTPNodeSignerRejectsUnsafeConfiguredOrigins(t *testing.T) {
	identity, _ := enrollmentIdentity("lab", "default", "machine-a", v1alpha1.AgentTypeDocker)
	for _, address := range []string{"", "http://server.example", "https://user:password@server.example", "https://server.example/path", "https://server.example?redirect=elsewhere", "https://server.example#fragment"} {
		signer := newHTTPNodeServiceSigner(address, nodeSigningTransportFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("unsafe origin must not make a request")
			return nil, errors.New("unexpected request")
		}))
		_, err := signer.Sign(context.Background(), identity, "attempt", "uid")
		require.Error(t, err)
	}
}
