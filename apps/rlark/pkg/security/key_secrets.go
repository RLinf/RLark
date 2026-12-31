package security

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// SSHKeyStoreLabel identifies per-tenant SSH registration Secrets in the management namespace.
const SSHKeyStoreLabel = "rlark.io/ssh-key-store"

// SSHKeySecretName returns the canonical registration Secret for an explicit tenant.
func SSHKeySecretName(tenantID string) (string, error) {
	if !tenant.ValidID(tenantID) {
		return "", ErrInvalid
	}
	if tenantID == tenant.DefaultID {
		return common.SSHUserKeySecretName, nil
	}
	return common.SSHUserKeySecretName + "-" + tenantID, nil
}

// ValidateSSHKeySecret checks the registration Secret before any read or write.
// The default name is reserved for historical Opaque Secrets without ownership labels.
func ValidateSSHKeySecret(secret *corev1.Secret, tenantID string) error {
	name, err := SSHKeySecretName(tenantID)
	if err != nil {
		return err
	}
	if secret == nil || secret.Name != name || secret.DeletionTimestamp != nil ||
		(secret.Type != corev1.SecretTypeOpaque && secret.Type != "") {
		return ErrConflict
	}
	scope, hasScope := secret.Labels[tenant.IDLabel]
	kind, hasKind := secret.Labels[SSHKeyStoreLabel]
	if tenantID == tenant.DefaultID {
		if (hasScope && scope != tenantID) || (hasKind && kind != "true") {
			return ErrConflict
		}
	} else if scope != tenantID || kind != "true" {
		return ErrConflict
	}
	return nil
}

// LoadSSHKeySecrets reads the default Secret only when requested, and discovers
// scoped Secrets through their dedicated label. It never lists unrelated Secret data.
func LoadSSHKeySecrets(ctx context.Context, secrets typedcorev1.SecretInterface, includeDefault bool) (map[string][]Key, error) {
	byTenant := map[string][]Key{}
	add := func(secret *corev1.Secret, id string) error {
		if err := ValidateSSHKeySecret(secret, id); err != nil {
			return fmt.Errorf("verify SSH key Secret %q: %w", secret.Name, err)
		}
		keys, err := secretKeys(secret, id)
		if err != nil {
			return err
		}
		byTenant[id] = keys
		return nil
	}
	if includeDefault {
		secret, err := secrets.Get(ctx, common.SSHUserKeySecretName, metav1.GetOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return nil, err
		}
		if err == nil {
			if err := add(secret, tenant.DefaultID); err != nil {
				return nil, err
			}
		}
	}
	opts := metav1.ListOptions{LabelSelector: SSHKeyStoreLabel + "=true", Limit: 100}
	for {
		list, err := secrets.List(ctx, opts)
		if err != nil {
			return nil, err
		}
		for i := range list.Items {
			secret := &list.Items[i]
			if secret.Name == common.SSHUserKeySecretName {
				continue
			}
			id := strings.TrimPrefix(secret.Name, common.SSHUserKeySecretName+"-")
			if err := add(secret, id); err != nil {
				return nil, err
			}
		}
		if list.Continue == "" {
			return byTenant, nil
		}
		opts.Continue = list.Continue
	}
}
