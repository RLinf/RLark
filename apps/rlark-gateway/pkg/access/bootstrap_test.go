package access

import (
	"context"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestAuthBootstrapIsRepeatable(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	if err := EnsureAuthSecret(ctx, client, "test"); err != nil {
		t.Fatal(err)
	}
	before, err := client.CoreV1().Secrets("test").Get(ctx, common.UIAuthSecretName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(before.Data[common.UIAuthAdminPasswordKey]) < 32 {
		t.Fatal("missing random initial password")
	}
	if err := EnsureAuthSecret(ctx, client, "test"); err != nil {
		t.Fatal(err)
	}
	after, err := client.CoreV1().Secrets("test").Get(ctx, common.UIAuthSecretName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if string(before.Data[common.UIAuthAdminPasswordKey]) != string(after.Data[common.UIAuthAdminPasswordKey]) {
		t.Fatal("restart replaced credentials")
	}
}
