package access

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"

	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// EnsureAuthSecret creates fresh-install credentials only when no legacy auth Secret exists.
// Existing or malformed Secrets are left untouched; callers validate them before serving.
func EnsureAuthSecret(ctx context.Context, client kubernetes.Interface, namespace string) error {
	_, err := client.CoreV1().Secrets(namespace).Get(ctx, common.UIAuthSecretName, metav1.GetOptions{})
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return err
	}
	data := make(map[string][]byte)
	for _, key := range []string{common.UIAuthAdminPasswordKey, common.UIAuthUserPasswordKey, common.UIAuthJWTSigningKey} {
		value := make([]byte, 32)
		if _, err := rand.Read(value); err != nil {
			return fmt.Errorf("generate initial credentials: %w", err)
		}
		if key != common.UIAuthJWTSigningKey {
			value = []byte(base64.RawURLEncoding.EncodeToString(value))
		}
		data[key] = value
	}
	_, err = client.CoreV1().Secrets(namespace).Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: common.UIAuthSecretName, Namespace: namespace}, Data: data}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return nil
	}
	return err
}
