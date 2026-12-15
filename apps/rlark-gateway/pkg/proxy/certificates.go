package proxy

import (
	"context"
	"fmt"

	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// AdminCertificates loads the existing Server proxy certificate material.
// Secret reads retain the background context used by the certificate handlers.
func AdminCertificates(client kubernetes.Interface, namespace string) (certPEM, keyPEM, caPEM []byte, err error) {
	if client == nil {
		return nil, nil, nil, fmt.Errorf("raw kubernetes client not initialized")
	}
	ctx := context.Background()
	adminSecret, err := client.CoreV1().Secrets(namespace).Get(ctx, common.AdminCertSecretName, metav1.GetOptions{})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("get secret %s: %w", common.AdminCertSecretName, err)
	}
	caSecret, err := client.CoreV1().Secrets(namespace).Get(ctx, common.TLSCASecretName, metav1.GetOptions{})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("get secret %s: %w", common.TLSCASecretName, err)
	}
	certPEM = adminSecret.Data["client.crt"]
	keyPEM = adminSecret.Data["client.key"]
	caPEM = caSecret.Data["ca.crt"]
	if len(certPEM) == 0 || len(keyPEM) == 0 || len(caPEM) == 0 {
		return nil, nil, nil, fmt.Errorf("incomplete certificate data in secrets")
	}
	return certPEM, keyPEM, caPEM, nil
}
