package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/appdata"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/logquery"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// LoadLegacyApplicationSettings reads and validates the legacy categories without
// mutating the Secret. Only fields recognized by this version are imported.
// Flat SSH keys fill only an absent
// canonical SSH category. Invalid data blocks startup instead of becoming empty.
func LoadLegacyApplicationSettings(ctx context.Context, client kubernetes.Interface, namespace string) (json.RawMessage, error) {
	secret, err := client.CoreV1().Secrets(namespace).Get(ctx, common.SystemConfigSecretName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return json.RawMessage(`{}`), nil
	}
	if err != nil {
		return nil, err
	}
	return importSystemConfig(secret)
}

func importSystemConfig(secret *corev1.Secret) (json.RawMessage, error) {
	if secret.Type != "" && secret.Type != corev1.SecretTypeOpaque {
		return nil, fmt.Errorf("legacy system config Secret has an unexpected type")
	}
	categories := map[string]json.RawMessage{}
	for _, key := range []string{common.SystemConfigKeySSH, common.SystemConfigKeyLog, common.SystemConfigKeyDeployment} {
		if raw, ok := secret.Data[key]; ok {
			var object map[string]json.RawMessage
			if err := json.Unmarshal(raw, &object); err != nil || object == nil {
				return nil, fmt.Errorf("legacy system config category %s must contain a JSON object", key)
			}
			categories[key] = append(json.RawMessage(nil), raw...)
		}
	}
	if _, ok := categories[common.SystemConfigKeySSH]; !ok {
		host, port := string(secret.Data[common.SystemConfigKeySSHJumpHost]), string(secret.Data[common.SystemConfigKeySSHJumpPort])
		if host != "" || port != "" {
			raw, err := json.Marshal(sshConfig{JumpHost: host, JumpPort: port})
			if err != nil {
				return nil, err
			}
			categories[common.SystemConfigKeySSH] = raw
		}
	}
	raw, err := json.Marshal(categories)
	if err != nil {
		return nil, err
	}
	var cfg systemConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("legacy system config contains invalid field types")
	}
	// Backend configuration is a map in the HTTP contract; limit imports to the
	// fields consumed by the currently implemented SLS backend as well.
	if cfg.Log != nil && cfg.Log.Config != nil {
		known := map[string]interface{}{}
		for _, key := range []string{"endpoint", "project", "logstore", "accessKeyId", "accessKeySecret"} {
			if value, ok := cfg.Log.Config[key]; ok {
				if _, ok := value.(string); !ok {
					return nil, fmt.Errorf("legacy system config contains invalid log field types")
				}
				known[key] = value
			}
		}
		cfg.Log.Config = known
	}
	return json.Marshal(cfg)
}

func (g *Gateway) loadSystemConfig(ctx context.Context) (*systemConfig, error) {
	if g.applicationSettings != nil {
		raw, _, err := g.applicationSettings.LoadSettings(ctx)
		if err != nil {
			return nil, err
		}
		var cfg systemConfig
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return nil, fmt.Errorf("decode application settings: %w", err)
		}
		return &cfg, nil
	}
	secret, err := g.getSystemConfigSecret(ctx)
	if apierrors.IsNotFound(err) {
		return &systemConfig{}, nil
	}
	if err != nil {
		return nil, err
	}
	return readSystemConfig(secret), nil
}

func (g *Gateway) updateApplicationSettings(c *gin.Context, req systemConfig) {
	ctx := c.Request.Context()
	// Preserve the original masked request through every retry. Reusing a mutated
	// request would overwrite a concurrent credential change with stale secrets.
	requestRaw, err := json.Marshal(req)
	if err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "invalid system config")
		return
	}
	for attempt := 0; attempt < systemConfigMaxRetries; attempt++ {
		raw, revision, err := g.applicationSettings.LoadSettings(ctx)
		if err != nil {
			respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "application storage is unavailable")
			return
		}
		var existing systemConfig
		var incoming systemConfig
		if err := json.Unmarshal(raw, &existing); err != nil {
			respondError(c, http.StatusInternalServerError, CodeInternalError, "invalid stored system config")
			return
		}
		if err := json.Unmarshal(requestRaw, &incoming); err != nil {
			respondError(c, http.StatusInternalServerError, CodeInternalError, "invalid system config")
			return
		}
		if incoming.Log != nil {
			preserveMaskedLogFields(incoming.Log, existing.Log)
			if err := logquery.ValidateConfig(incoming.Log); err != nil {
				respondError(c, http.StatusBadRequest, CodeInvalidRequest, "invalid log config")
				return
			}
		}
		// Merge only supplied categories; retain unknown stored categories as well.
		var merged map[string]json.RawMessage
		if err := json.Unmarshal(raw, &merged); err != nil || merged == nil {
			respondError(c, http.StatusInternalServerError, CodeInternalError, "invalid stored system config")
			return
		}
		incomingRaw, err := json.Marshal(incoming)
		if err != nil {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest, "invalid system config")
			return
		}
		var changes map[string]json.RawMessage
		if err := json.Unmarshal(incomingRaw, &changes); err != nil {
			respondError(c, http.StatusInternalServerError, CodeInternalError, "invalid system config")
			return
		}
		for key, value := range changes {
			merged[key] = value
		}
		updated, err := json.Marshal(merged)
		if err != nil {
			respondError(c, http.StatusInternalServerError, CodeInternalError, "invalid system config")
			return
		}
		if err := g.applicationSettings.SaveSettings(ctx, updated, revision); err != nil {
			if errors.Is(err, appdata.ErrConflict) {
				continue
			}
			respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "application storage is unavailable")
			return
		}
		var result systemConfig
		if err := json.Unmarshal(updated, &result); err != nil {
			respondError(c, http.StatusInternalServerError, CodeInternalError, "invalid system config")
			return
		}
		c.JSON(http.StatusOK, maskSystemConfig(&result))
		return
	}
	respondError(c, http.StatusConflict, CodeResourceConflict, "system config changed concurrently; retry the request")
}
