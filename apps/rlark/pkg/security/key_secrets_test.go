package security

import (
	"context"
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

func TestRegistrationSecretOwnership(t *testing.T) {
	const id = "te-0000000000000001"
	name, err := SSHKeySecretName(id)
	if err != nil || name != common.SSHUserKeySecretName+"-"+id {
		t.Fatalf("name=%s err=%v", name, err)
	}
	if _, err := SSHKeySecretName(""); !errors.Is(err, ErrInvalid) {
		t.Fatal("missing tenant accepted")
	}
	defaultSecret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: common.SSHUserKeySecretName}}
	if err := ValidateSSHKeySecret(defaultSecret, tenant.DefaultID); err != nil {
		t.Fatal(err)
	}
	defaultSecret.Labels = map[string]string{tenant.IDLabel: id}
	if err := ValidateSSHKeySecret(defaultSecret, tenant.DefaultID); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted foreign default Secret", err)
	}
	base := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{tenant.IDLabel: id, SSHKeyStoreLabel: "true"}}, Type: corev1.SecretTypeOpaque}
	if err := ValidateSSHKeySecret(base, id); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*corev1.Secret){
		func(s *corev1.Secret) { s.Name = "other" }, func(s *corev1.Secret) { s.Labels[tenant.IDLabel] = tenant.DefaultID },
		func(s *corev1.Secret) { delete(s.Labels, SSHKeyStoreLabel) }, func(s *corev1.Secret) { s.Type = corev1.SecretTypeTLS },
		func(s *corev1.Secret) { now := metav1.Now(); s.DeletionTimestamp = &now },
	} {
		s := base.DeepCopy()
		mutate(s)
		if err := ValidateSSHKeySecret(s, id); !errors.Is(err, ErrConflict) {
			t.Fatalf("unproven ownership accepted: %v", err)
		}
	}
}

func TestLoadScopedRegistrationSecrets(t *testing.T) {
	const id = "te-0000000000000001"
	const ns = "management"
	raw := testKey(t)
	d := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: common.SSHUserKeySecretName, Namespace: ns}, Data: map[string][]byte{"alice": []byte(raw)}}
	s := d.DeepCopy()
	s.Name += "-" + id
	s.Labels = map[string]string{tenant.IDLabel: id, SSHKeyStoreLabel: "true"}
	other := d.DeepCopy()
	other.Name = "unrelated"
	other.Data = map[string][]byte{"unrelated": []byte("opaque")}
	client := fake.NewSimpleClientset(d, s, other).CoreV1().Secrets(ns)
	for _, include := range []bool{true, false} {
		got, err := LoadSSHKeySecrets(context.Background(), client, include)
		_, hasDefault := got[tenant.DefaultID]
		if err != nil || hasDefault != include || len(got[id]) != 1 || got[id][0].PublicKey != raw {
			t.Fatalf("import include default=%t: %v %v", include, got, err)
		}
	}
	s.Labels[tenant.IDLabel] = "te-0000000000000002"
	if _, err := client.Update(context.Background(), s, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSSHKeySecrets(context.Background(), client, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("ownership conflict: %v", err)
	}
}
