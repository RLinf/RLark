package domain

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/rlinf/rlark/apps/rlark/pkg/server"
	"github.com/stretchr/testify/require"
)

func TestSignerUsesCoreCertificateContracts(t *testing.T) {
	var paths []string
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/api/core/v1/certificates/domain-policy":
			var input security.DomainCertificate
			if json.NewDecoder(r.Body).Decode(&input) != nil || input.DomainID != "d" || input.ClusterID != "rlark-a" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(server.DomainCredentialPolicy{PublicKeys: []string{"trusted-key"}, DeniedKeys: []string{"denied-key"}})
		case "/api/core/v1/certificates/issue":
			var input security.CertificateIssue
			if json.NewDecoder(r.Body).Decode(&input) != nil || input.Validate() != nil || input.Profile != "domain" || input.Domain.DomainID != "d" || input.Domain.ClusterID != "rlark-a" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(security.CertificateResult{CertificatePEM: "leaf-cert", PrivateKeyPEM: "leaf-key"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer httpServer.Close()
	s := &signer{client: server.NewClient(httpServer.URL, nil, nil)}
	policy, err := s.Policy(t.Context(), "d", "rlark-a")
	require.NoError(t, err)
	require.Equal(t, []string{"trusted-key"}, policy.PublicKeys)
	require.Equal(t, []string{"denied-key"}, policy.DeniedKeys)
	cert, key, err := s.Sign(t.Context(), "d", "rlark-a")
	require.NoError(t, err)
	require.Equal(t, "leaf-cert", string(cert))
	require.Equal(t, "leaf-key", string(key))
	require.Equal(t, []string{"/api/core/v1/certificates/domain-policy", "/api/core/v1/certificates/issue"}, paths)
}

func TestSignerPolicyFailureCategories(t *testing.T) {
	for _, status := range []int{http.StatusUnprocessableEntity, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(security.DomainPolicyFailure{Reason: security.DomainPolicyCAConflict, Error: "internal details must not be used"})
			}))
			defer h.Close()
			s := &signer{client: server.NewClient(h.URL, nil, nil)}
			_, err := s.Policy(t.Context(), "d", "rlark-a")
			require.Error(t, err)
			require.Equal(t, status == http.StatusUnprocessableEntity, onlyPolicyConfigurationFailures(err))
			require.NotContains(t, err.Error(), "internal details")
		})
	}
}
