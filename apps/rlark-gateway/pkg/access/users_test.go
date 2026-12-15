package access

import (
	"bytes"
	"context"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestSigningKeyLoadFailureAndRecovery(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	if _, err := LoadSigningKey(ctx, client, "test"); err == nil {
		t.Fatal("missing Secret accepted")
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: common.UIAuthSecretName, Namespace: "test"},
		Data:       map[string][]byte{common.UIAuthJWTSigningKey: []byte("short")},
	}
	if _, err := client.CoreV1().Secrets("test").Create(ctx, secret, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSigningKey(ctx, client, "test"); err == nil {
		t.Fatal("short key accepted")
	}
	secret.Data[common.UIAuthJWTSigningKey] = bytes.Repeat([]byte("k"), 32)
	if _, err := client.CoreV1().Secrets("test").Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	key, err := LoadSigningKey(ctx, client, "test")
	if err != nil || !bytes.Equal(key, secret.Data[common.UIAuthJWTSigningKey]) {
		t.Fatalf("recovered key: %v", err)
	}
	key[0] = 'x'
	loaded, err := LoadSigningKey(ctx, client, "test")
	if err != nil || loaded[0] != 'k' {
		t.Fatal("caller mutated stored signing key")
	}
}
